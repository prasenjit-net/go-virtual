package admin

import (
	"context"
	"regexp"
	"time"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// Pipeline steps: script bindings, validation rules, collection mappings
// and state machine bindings. Each is created on a scope (spec, operation
// or response config) and then changed by ID.

const (
	bindingsNoun      = "script bindings"
	mappingsNoun      = "collection mappings"
	stateBindingsNoun = "state machine bindings"
)

// ── Script bindings ─────────────────────────────────────────────────────

// CreateBinding attaches script in.ScriptID to scope under in.OutputKey.
func (s *Service) CreateBinding(ctx context.Context, scope models.Scope, in models.ScriptBindingInput) (*models.ScriptBinding, error) {
	if err := CheckTarget(s.cat.View(), scope, bindingsNoun); err != nil {
		return nil, err
	}
	if in.ScriptID == "" {
		return nil, Invalid("scriptId is required")
	}
	if in.OutputKey == "" {
		return nil, Invalid("outputKey is required")
	}
	b := &models.ScriptBinding{
		ID:               NewID(),
		SpecID:           scope.SpecID,
		OperationID:      scope.OperationID,
		ResponseConfigID: scope.ResponseConfigID,
		ScriptID:         in.ScriptID,
		OutputKey:        in.OutputKey,
		Order:            in.Order,
		Enabled:          in.Enabled,
	}
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		if err := CheckTarget(tx, scope, bindingsNoun); err != nil {
			return err
		}
		script, ok := tx.Script(in.ScriptID)
		if !ok {
			return Invalid("script not found: " + in.ScriptID)
		}
		b.ScriptName = script.Name
		return tx.Insert(b)
	})
	if err != nil {
		return nil, err
	}
	return b, nil
}

// BindingChange is what an update of a script binding sets; nil fields
// are kept.
type BindingChange struct {
	OutputKey *string
	Order     *int
	Enabled   *bool
}

// UpdateBinding applies ch to binding id. With scope set, the binding must
// belong to it.
func (s *Service) UpdateBinding(ctx context.Context, scope *models.Scope, id string, rev int64, ch BindingChange) (*models.ScriptBinding, error) {
	var stored *models.ScriptBinding
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		b, found := tx.Binding(id)
		if !found || (scope != nil && b.Scope() != *scope) {
			return NotFound("script binding not found")
		}
		if ch.OutputKey != nil && *ch.OutputKey != "" {
			b.OutputKey = *ch.OutputKey
		}
		if ch.Order != nil {
			b.Order = *ch.Order
		}
		if ch.Enabled != nil {
			b.Enabled = *ch.Enabled
		}
		b.Rev = rev
		if err := tx.Put(b); err != nil {
			return err
		}
		stored = b
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stored, nil
}

// ── Validation rules ────────────────────────────────────────────────────

var validationNameRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func checkValidationName(name string) error {
	if name == "" {
		return Invalid("name is required")
	}
	if !validationNameRe.MatchString(name) {
		return Invalid("name must match ^[a-zA-Z_][a-zA-Z0-9_]*$")
	}
	return nil
}

func applyValidationInput(rule *models.ValidationRule, in models.ValidationInput) {
	rule.Name = in.Name
	rule.Description = in.Description
	rule.Order = in.Order
	rule.Enabled = in.Enabled
	rule.ConditionTree = in.ConditionTree
	rule.OnSuccess = in.OnSuccess
	rule.OnFailure = in.OnFailure
	rule.UpdatedAt = time.Now()
}

// CreateValidation adds a validation rule to a spec or operation scope.
func (s *Service) CreateValidation(ctx context.Context, scope models.Scope, in models.ValidationInput) (*models.ValidationRule, error) {
	if !HasValidations(scope) {
		return nil, Invalid("validation rules run at spec or operation scope, not on a response")
	}
	if err := CheckTarget(s.cat.View(), scope, ""); err != nil {
		return nil, err
	}
	if err := checkValidationName(in.Name); err != nil {
		return nil, err
	}
	rule := &models.ValidationRule{ID: NewID(), SpecID: scope.SpecID, OperationID: scope.OperationID}
	applyValidationInput(rule, in)
	rule.CreatedAt = rule.UpdatedAt
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		if err := CheckTarget(tx, scope, ""); err != nil {
			return err
		}
		return tx.Insert(rule)
	})
	if err != nil {
		return nil, err
	}
	return rule, nil
}

// UpdateValidation replaces validation rule id's definition with in.
func (s *Service) UpdateValidation(ctx context.Context, id string, rev int64, in models.ValidationInput) (*models.ValidationRule, error) {
	if err := checkValidationName(in.Name); err != nil {
		return nil, err
	}
	var stored *models.ValidationRule
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		rule, found := tx.Validation(id)
		if !found {
			return NotFound("validation rule not found")
		}
		applyValidationInput(rule, in)
		rule.Rev = rev
		if err := tx.Put(rule); err != nil {
			return err
		}
		stored = rule
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stored, nil
}

// ── Collection mappings ─────────────────────────────────────────────────

func applyMappingInput(cm *models.CollectionMapping, in models.CollectionMappingInput) {
	cm.CollectionName = in.CollectionName
	cm.Name = in.Name
	cm.Operation = in.Operation
	cm.FilterRules = in.FilterRules
	cm.DataRules = in.DataRules
	cm.OutputKey = in.OutputKey
	cm.Order = in.Order
	cm.Enabled = in.Enabled
	if cm.FilterRules == nil {
		cm.FilterRules = []models.FieldMappingRule{}
	}
	if cm.DataRules == nil {
		cm.DataRules = []models.FieldMappingRule{}
	}
}

// CreateMapping adds a collection mapping to scope.
func (s *Service) CreateMapping(ctx context.Context, scope models.Scope, in models.CollectionMappingInput) (*models.CollectionMapping, error) {
	if err := CheckTarget(s.cat.View(), scope, mappingsNoun); err != nil {
		return nil, err
	}
	switch {
	case in.CollectionName == "":
		return nil, Invalid("collectionName is required")
	case in.OutputKey == "":
		return nil, Invalid("outputKey is required")
	case in.Operation == "":
		return nil, Invalid("operation is required")
	}
	cm := &models.CollectionMapping{
		ID:               NewID(),
		SpecID:           scope.SpecID,
		OperationID:      scope.OperationID,
		ResponseConfigID: scope.ResponseConfigID,
	}
	applyMappingInput(cm, in)
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		if err := CheckTarget(tx, scope, mappingsNoun); err != nil {
			return err
		}
		return tx.Insert(cm)
	})
	if err != nil {
		return nil, err
	}
	return cm, nil
}

// UpdateMapping replaces collection mapping id's definition with in.
func (s *Service) UpdateMapping(ctx context.Context, id string, rev int64, in models.CollectionMappingInput) (*models.CollectionMapping, error) {
	var stored *models.CollectionMapping
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		cm, found := tx.Mapping(id)
		if !found {
			return NotFound("collection mapping not found")
		}
		applyMappingInput(cm, in)
		cm.Rev = rev
		if err := tx.Put(cm); err != nil {
			return err
		}
		stored = cm
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stored, nil
}

// ── State machine bindings ──────────────────────────────────────────────

// StateBindingInput is the editable part of a state machine binding.
type StateBindingInput struct {
	Name           string                    `json:"name"`
	MachineID      string                    `json:"machineId"`
	OutputKey      string                    `json:"outputKey"`
	Mode           string                    `json:"mode"`
	Event          *models.FieldMappingRule  `json:"event"`
	InstanceKey    models.FieldMappingRule   `json:"instanceKey"`
	IdempotencyKey *models.FieldMappingRule  `json:"idempotencyKey"`
	Attributes     []models.FieldMappingRule `json:"attributes"`
	When           *models.ConditionNode     `json:"when"`
	Order          int                       `json:"order"`
	Enabled        *bool                     `json:"enabled"`
	Rev            int64                     `json:"rev"`
}

func (in StateBindingInput) apply(b *models.StateMachineBinding) {
	b.Name, b.MachineID, b.OutputKey, b.Mode = in.Name, in.MachineID, in.OutputKey, in.Mode
	b.Event, b.InstanceKey, b.IdempotencyKey = in.Event, in.InstanceKey, in.IdempotencyKey
	b.Attributes, b.When, b.Order = in.Attributes, in.When, in.Order
	if in.Enabled != nil {
		b.Enabled = *in.Enabled
	}
}

// CreateStateBinding attaches a state machine to scope. It is enabled
// unless in says otherwise. The catalog checks the machine, mode and keys.
func (s *Service) CreateStateBinding(ctx context.Context, scope models.Scope, in StateBindingInput) (*models.StateMachineBinding, error) {
	if err := CheckTarget(s.cat.View(), scope, stateBindingsNoun); err != nil {
		return nil, err
	}
	b := &models.StateMachineBinding{
		ID: NewID(), SpecID: scope.SpecID, OperationID: scope.OperationID,
		ResponseConfigID: scope.ResponseConfigID, Enabled: true,
	}
	in.apply(b)
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		if err := CheckTarget(tx, scope, stateBindingsNoun); err != nil {
			return err
		}
		return tx.Insert(b)
	})
	if err != nil {
		return nil, err
	}
	return b, nil
}

// UpdateStateBinding replaces state machine binding id's definition with
// in; Enabled is kept when in leaves it out.
func (s *Service) UpdateStateBinding(ctx context.Context, id string, rev int64, in StateBindingInput) (*models.StateMachineBinding, error) {
	var stored *models.StateMachineBinding
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		b, found := tx.StateMachineBinding(id)
		if !found {
			return NotFound("state machine binding not found")
		}
		in.apply(b)
		b.Rev = rev
		if err := tx.Put(b); err != nil {
			return err
		}
		stored = b
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stored, nil
}

// ── Order ───────────────────────────────────────────────────────────────

// ReorderPipeline gives the listed steps of scope Order = index * 10, in
// one transaction: if any item is not a step of scope, nothing changes.
func (s *Service) ReorderPipeline(ctx context.Context, scope models.Scope, items []models.PipelineReorderItem) error {
	return s.cat.Update(ctx, func(tx *catalog.Tx) error {
		if err := CheckTarget(tx, scope, ""); err != nil {
			return err
		}
		for i, item := range items {
			order := i * 10
			switch item.Type {
			case models.PipelineStepScript:
				b, ok := tx.Binding(item.ID)
				if !ok || b.Scope() != scope {
					return NotFound("script binding not found: " + item.ID)
				}
				b.Order = order
				if err := tx.Put(b); err != nil {
					return err
				}
			case models.PipelineStepValidation:
				v, ok := tx.Validation(item.ID)
				if !HasValidations(scope) || !ok || v.Scope() != scope {
					return NotFound("validation rule not found: " + item.ID)
				}
				v.Order = order
				if err := tx.Put(v); err != nil {
					return err
				}
			case models.PipelineStepCollection:
				m, ok := tx.Mapping(item.ID)
				if !ok || m.Scope() != scope {
					return NotFound("collection mapping not found: " + item.ID)
				}
				m.Order = order
				if err := tx.Put(m); err != nil {
					return err
				}
			case models.PipelineStepState:
				b, ok := tx.StateMachineBinding(item.ID)
				if !ok || b.Scope() != scope {
					return NotFound("state machine binding not found: " + item.ID)
				}
				b.Order = order
				if err := tx.Put(b); err != nil {
					return err
				}
			default:
				return Invalid("unknown step type: " + string(item.Type))
			}
		}
		return nil
	})
}

// NextOrder is an Order that puts a new step after every step of scope.
func NextOrder(r catalog.Reader, scope models.Scope) int {
	steps := PipelineSteps(r, scope)
	if len(steps) == 0 {
		return 0
	}
	return steps[len(steps)-1].Order + 10
}
