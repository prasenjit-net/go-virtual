package catalog

import (
	"strings"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/statemachine"
)

// prepareStateMachine normalises a machine and refuses it when Lint finds
// errors. Lint warnings do not block a write.
func prepareStateMachine(s *state, m *models.StateMachine) error {
	if s.spec(m.SpecID) == nil {
		return invalidf("state machine %s: spec %q does not exist", m.ID, m.SpecID)
	}
	if old := s.machine(m.ID); old != nil && old.SpecID != m.SpecID {
		return invalidf("state machine %s: a machine cannot move to another spec", m.ID)
	}
	statemachine.Normalize(m)
	if err := statemachine.Err(statemachine.Lint(m)); err != nil {
		return invalidf("state machine %s: %v", m.ID, err)
	}
	for _, e := range s.entities[models.KindStateMachine] {
		other := e.(*models.StateMachine)
		if other.ID != m.ID && other.SpecID == m.SpecID && strings.EqualFold(other.Name, m.Name) {
			return invalidf("state machine name %q is already used in spec %s", m.Name, m.SpecID)
		}
	}
	return nil
}

// bindingSources are the value sources of a state machine binding's rules.
var bindingSources = map[string]bool{
	"path": true, "query": true, "header": true, "body": true, "session": true, "store": true,
	"literal": true, "script": true, "collection": true, "validation": true,
}

func prepareMachineBinding(s *state, b *models.StateMachineBinding) error {
	scope := b.Scope()
	if err := checkScope(s, scope, true); err != nil {
		return err
	}
	m := s.machine(b.MachineID)
	if m == nil {
		return invalidf("state machine binding %s: state machine %q does not exist", b.ID, b.MachineID)
	}
	if specID, _ := s.scopeSpec(scope); specID != m.SpecID {
		return invalidf("state machine binding %s: machine %q belongs to another spec", b.ID, m.Name)
	}

	b.Name = strings.TrimSpace(b.Name)
	b.OutputKey = strings.TrimSpace(b.OutputKey)
	if !statemachine.ValidIdent(b.OutputKey) {
		return invalidf("state machine binding %s: output key %q must start with a letter or '_' and use only letters, digits and '_'", b.ID, b.OutputKey)
	}
	b.Mode = strings.ToLower(strings.TrimSpace(b.Mode))
	if b.Mode == "" {
		b.Mode = models.BindingModeEvent
	}

	if err := checkBindingRule("instance key", b.InstanceKey, true); err != nil {
		return invalidf("state machine binding %s: %v", b.ID, err)
	}
	switch b.Mode {
	case models.BindingModeQuery:
		// A query changes nothing: drop what only events use.
		b.Event, b.IdempotencyKey, b.Attributes = nil, nil, nil
	case models.BindingModeEvent:
		if b.Event == nil {
			return invalidf("state machine binding %s: an event binding needs an event", b.ID)
		}
		if err := checkBindingRule("event", *b.Event, true); err != nil {
			return invalidf("state machine binding %s: %v", b.ID, err)
		}
		if b.Event.SourceType == "literal" && !statemachine.ValidName(b.Event.SourceKey) {
			return invalidf("state machine binding %s: event name %q must start with a letter and use only letters, digits, '_', '.' and '-'", b.ID, b.Event.SourceKey)
		}
		if b.IdempotencyKey != nil {
			if err := checkBindingRule("idempotency key", *b.IdempotencyKey, true); err != nil {
				return invalidf("state machine binding %s: %v", b.ID, err)
			}
		}
		seen := map[string]bool{}
		for i := range b.Attributes {
			r := &b.Attributes[i]
			r.TargetField = strings.TrimSpace(r.TargetField)
			if !statemachine.ValidIdent(r.TargetField) {
				return invalidf("state machine binding %s: attribute name %q must start with a letter or '_' and use only letters, digits and '_'", b.ID, r.TargetField)
			}
			if seen[r.TargetField] {
				return invalidf("state machine binding %s: attribute %q is mapped twice", b.ID, r.TargetField)
			}
			seen[r.TargetField] = true
			if err := checkBindingRule("attribute "+r.TargetField, *r, false); err != nil {
				return invalidf("state machine binding %s: %v", b.ID, err)
			}
		}
	default:
		return invalidf("state machine binding %s: mode %q must be event or query", b.ID, b.Mode)
	}
	if err := statemachine.CheckTree(b.When, nil); err != nil {
		return invalidf("state machine binding %s: when: %v", b.ID, err)
	}

	// Two bindings that run in the same request cannot share an output key.
	for _, e := range s.entities[models.KindStateMachineBinding] {
		other := e.(*models.StateMachineBinding)
		if other.ID != b.ID && other.OutputKey == b.OutputKey && s.runTogether(scope, other.Scope()) {
			return invalidf("state machine binding %s: output key %q is already used by binding %s, which runs in the same requests", b.ID, b.OutputKey, other.ID)
		}
	}
	return nil
}

// checkBindingRule checks one value rule of a binding. A literal attribute
// may be empty; every other rule needs a key.
func checkBindingRule(what string, r models.FieldMappingRule, needKey bool) error {
	if !bindingSources[r.SourceType] {
		return invalidf("%s: source %q must be one of path, query, header, body, session, store, literal, script, collection, validation", what, r.SourceType)
	}
	if strings.TrimSpace(r.SourceKey) == "" && (needKey || r.SourceType != "literal") {
		return invalidf("%s: the %s source needs a key", what, r.SourceType)
	}
	return nil
}

// scopeSpec returns the spec a valid scope belongs to.
func (s *state) scopeSpec(scope models.Scope) (string, bool) {
	switch scope.Kind() {
	case models.ScopeSpec:
		return scope.SpecID, s.spec(scope.SpecID) != nil
	case models.ScopeOperation:
		return s.attachableSpec(scope.OperationID)
	case models.ScopeResponse:
		if r := s.response(scope.ResponseConfigID); r != nil {
			return r.SpecID, true
		}
	}
	return "", false
}

// runTogether reports whether bindings in scopes a and b can run in the same
// request: the same spec, and one is spec-wide, or they share the operation
// or response, or one is on an operation and the other on its response.
func (s *state) runTogether(a, b models.Scope) bool {
	specA, okA := s.scopeSpec(a)
	specB, okB := s.scopeSpec(b)
	if !okA || !okB || specA != specB {
		return false
	}
	if a.Kind() == models.ScopeSpec || b.Kind() == models.ScopeSpec {
		return true
	}
	opOf := func(sc models.Scope) string {
		if sc.Kind() == models.ScopeOperation {
			return sc.OperationID
		}
		if r := s.response(sc.ResponseConfigID); r != nil {
			return r.OperationID
		}
		return ""
	}
	if a.Kind() == models.ScopeResponse && b.Kind() == models.ScopeResponse {
		return a.ResponseConfigID == b.ResponseConfigID
	}
	return opOf(a) == opOf(b)
}

func (s *state) machine(id string) *models.StateMachine {
	e, _ := s.get(models.KindStateMachine, id).(*models.StateMachine)
	return e
}
