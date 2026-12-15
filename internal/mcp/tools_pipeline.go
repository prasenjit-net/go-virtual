package mcp

import (
	"context"

	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/models"
)

// Pipeline step tools: one upsert per step type, plus reorder. A step is
// created on a scope (scope + targetId) and updated by its ID; on update
// only the fields given change.

var fieldSources = []any{"path", "query", "header", "body", "session", "store", "literal"}

// fieldRuleEnums gives every FieldMappingRule under path an enum for its
// sourceType.
func fieldRuleEnums(enums map[string][]any, paths ...string) map[string][]any {
	for _, p := range paths {
		enums[p+".sourceType"] = fieldSources
	}
	return enums
}

type upsertScriptBindingInput struct {
	BindingID string  `json:"bindingId,omitempty" jsonschema:"update this binding; leave out to create one"`
	Scope     string  `json:"scope,omitempty" jsonschema:"create: spec, operation or response"`
	TargetID  string  `json:"targetId,omitempty" jsonschema:"create: the spec, operation or response config ID the step belongs to"`
	Rev       int64   `json:"rev,omitempty" jsonschema:"update: the rev you read; 0 checks against the rev current when the update is read"`
	ScriptID  string  `json:"scriptId,omitempty" jsonschema:"create: the script to run (upsert_script makes one)"`
	OutputKey *string `json:"outputKey,omitempty" jsonschema:"name the script's result is read under: {{.Script.<outputKey>.field}} in templates, source script with key <outputKey>.field in conditions"`
	Order     *int    `json:"order,omitempty" jsonschema:"position in the scope's pipeline, lower runs first; default on create: after the existing steps"`
	Enabled   *bool   `json:"enabled,omitempty" jsonschema:"default true on create"`
}

type upsertValidationInput struct {
	RuleID        string                `json:"ruleId,omitempty" jsonschema:"update this rule; leave out to create one"`
	Scope         string                `json:"scope,omitempty" jsonschema:"create: spec or operation (rules do not run at response scope)"`
	TargetID      string                `json:"targetId,omitempty" jsonschema:"create: the spec or operation ID"`
	Rev           int64                 `json:"rev,omitempty" jsonschema:"update: the rev you read; 0 checks against the rev current when the update is read"`
	Name          *string               `json:"name,omitempty" jsonschema:"identifier the result is read under: source validation with key <name>._status (pass or fail) or <name>.<property>; {{.Validation.<name>._status}} in templates"`
	Description   *string               `json:"description,omitempty"`
	ConditionTree *models.ConditionNode `json:"conditionTree,omitempty" jsonschema:"the rule passes when this tree matches the request"`
	OnSuccess     *map[string]string    `json:"onSuccess,omitempty" jsonschema:"properties the result carries when the rule passes, e.g. {\"message\":\"ok\"}"`
	OnFailure     *map[string]string    `json:"onFailure,omitempty" jsonschema:"properties the result carries when the rule fails, e.g. {\"error\":\"email is required\"}"`
	Order         *int                  `json:"order,omitempty" jsonschema:"position in the scope's pipeline, lower runs first; default on create: after the existing steps"`
	Enabled       *bool                 `json:"enabled,omitempty" jsonschema:"default true on create"`
}

type upsertMappingInput struct {
	MappingID      string                     `json:"mappingId,omitempty" jsonschema:"update this mapping; leave out to create one"`
	Scope          string                     `json:"scope,omitempty" jsonschema:"create: spec, operation or response"`
	TargetID       string                     `json:"targetId,omitempty" jsonschema:"create: the spec, operation or response config ID the step belongs to"`
	Rev            int64                      `json:"rev,omitempty" jsonschema:"update: the rev you read; 0 checks against the rev current when the update is read"`
	Name           *string                    `json:"name,omitempty"`
	CollectionName *string                    `json:"collectionName,omitempty" jsonschema:"the session collection to work on, e.g. pets; created on first insert"`
	Operation      *string                    `json:"operation,omitempty" jsonschema:"insert, find-one, find-many, update, upsert or delete"`
	FilterRules    *[]models.FieldMappingRule `json:"filterRules,omitempty" jsonschema:"which documents: each rule matches targetField to a value read from the request (find, update, upsert, delete)"`
	DataRules      *[]models.FieldMappingRule `json:"dataRules,omitempty" jsonschema:"what to write: each rule sets targetField from the request (insert, update, upsert); sourceType body takes sourceKey as a gjson path, e.g. user.email"`
	OutputKey      *string                    `json:"outputKey,omitempty" jsonschema:"name the result is read under: .Collection.<outputKey> is the document (find-one, insert, update, upsert) with _status success, not_found or error, or a list of documents (find-many: {{range .Collection.<outputKey>}})"`
	Order          *int                       `json:"order,omitempty" jsonschema:"position in the scope's pipeline, lower runs first; default on create: after the existing steps"`
	Enabled        *bool                      `json:"enabled,omitempty" jsonschema:"default true on create"`
}

type upsertStateBindingInput struct {
	BindingID      string                     `json:"bindingId,omitempty" jsonschema:"update this binding; leave out to create one"`
	Scope          string                     `json:"scope,omitempty" jsonschema:"create: spec, operation or response"`
	TargetID       string                     `json:"targetId,omitempty" jsonschema:"create: the spec, operation or response config ID the step belongs to"`
	Rev            int64                      `json:"rev,omitempty" jsonschema:"update: the rev you read; 0 checks against the rev current when the update is read"`
	Name           *string                    `json:"name,omitempty"`
	MachineID      *string                    `json:"machineId,omitempty" jsonschema:"the state machine, of the same spec (upsert_state_machine makes one)"`
	OutputKey      *string                    `json:"outputKey,omitempty" jsonschema:"name the result is read under: {{.State.<outputKey>.state}} in templates, source state with key <outputKey>.state (or ._status, .reason, .attributes.<name>) in conditions"`
	Mode           *string                    `json:"mode,omitempty" jsonschema:"event sends an event to the instance; query only reads it"`
	Event          *models.FieldMappingRule   `json:"event,omitempty" jsonschema:"event mode: the event name, usually {\"sourceType\":\"literal\",\"sourceKey\":\"pay\"}"`
	InstanceKey    *models.FieldMappingRule   `json:"instanceKey,omitempty" jsonschema:"which instance, e.g. {\"sourceType\":\"path\",\"sourceKey\":\"orderId\"}"`
	IdempotencyKey *models.FieldMappingRule   `json:"idempotencyKey,omitempty" jsonschema:"event mode: lets a retried request get the first result, e.g. an Idempotency-Key header"`
	Attributes     *[]models.FieldMappingRule `json:"attributes,omitempty" jsonschema:"event mode: the event's attributes; targetField is the attribute name"`
	When           *models.ConditionNode      `json:"when,omitempty" jsonschema:"run the step only for requests that match this tree"`
	Order          *int                       `json:"order,omitempty" jsonschema:"position in the scope's pipeline, lower runs first; default on create: after the existing steps"`
	Enabled        *bool                      `json:"enabled,omitempty" jsonschema:"default true on create"`
}

type reorderInput struct {
	Scope    string                       `json:"scope" jsonschema:"spec, operation or response"`
	TargetID string                       `json:"targetId" jsonschema:"the spec, operation or response config ID"`
	Steps    []models.PipelineReorderItem `json:"steps" jsonschema:"the scope's steps in the order they should run, each {type, id} as get_pipeline lists them"`
}

func (s *server) addPipelineTools() {
	addTool(s, toolSpec{
		name:  "upsert_script_binding",
		title: "Attach a script",
		description: "Run a stored script in a pipeline: at spec scope (every request to the spec), operation scope, or response scope (only when that response is chosen). " +
			"Create with scope, targetId, scriptId and outputKey; update with bindingId. Its result is available to response conditions and templates under outputKey.",
		schema: inputSchema[upsertScriptBindingInput](map[string][]any{"scope": scopes}),
	}, func(ctx context.Context, in upsertScriptBindingInput) (any, error) {
		var b *models.ScriptBinding
		var err error
		if in.BindingID == "" {
			scope, serr := s.createScope(in.Scope, in.TargetID)
			if serr != nil {
				return nil, serr
			}
			b, err = s.admin.CreateBinding(ctx, scope, models.ScriptBindingInput{
				ScriptID: in.ScriptID, OutputKey: deref(in.OutputKey),
				Order: s.orderOr(in.Order, scope), Enabled: in.Enabled == nil || *in.Enabled,
			})
		} else {
			cur, ok := s.admin.View().Binding(in.BindingID)
			if !ok {
				return nil, admin.NotFound("script binding not found")
			}
			if in.ScriptID != "" && in.ScriptID != cur.ScriptID {
				return nil, admin.Invalid("a binding's script cannot change; delete the binding and attach the other script")
			}
			b, err = s.admin.UpdateBinding(ctx, nil, in.BindingID, revOr(in.Rev, cur.Rev),
				admin.BindingChange{OutputKey: in.OutputKey, Order: in.Order, Enabled: in.Enabled})
		}
		if err != nil {
			return nil, err
		}
		return s.stepResult(b, b.Scope(), b.ID), nil
	})

	addTool(s, toolSpec{
		name:  "upsert_validation_rule",
		title: "Create or update validation rule",
		description: "A named AND/OR/NOT condition tree checked before response matching, at spec or operation scope. " +
			"Its result (_status pass or fail, plus the onSuccess or onFailure properties) is available to response conditions (source validation, key <name>._status) and templates. " +
			"A failing rule skips the rest of its scope's pipeline. Typical use: a 400 response with condition validation <name>._status eq fail.",
		schema: inputSchema[upsertValidationInput](map[string][]any{"scope": {"spec", "operation"}}),
	}, func(ctx context.Context, in upsertValidationInput) (any, error) {
		var rule *models.ValidationRule
		var err error
		if in.RuleID == "" {
			scope, serr := s.createScope(in.Scope, in.TargetID)
			if serr != nil {
				return nil, serr
			}
			rule, err = s.admin.CreateValidation(ctx, scope, models.ValidationInput{
				Name: deref(in.Name), Description: deref(in.Description), ConditionTree: in.ConditionTree,
				OnSuccess: deref(in.OnSuccess), OnFailure: deref(in.OnFailure),
				Order: s.orderOr(in.Order, scope), Enabled: in.Enabled == nil || *in.Enabled,
			})
		} else {
			cur, ok := s.admin.View().Validation(in.RuleID)
			if !ok {
				return nil, admin.NotFound("validation rule not found")
			}
			v := models.ValidationInput{
				Name: cur.Name, Description: cur.Description, Order: cur.Order, Enabled: cur.Enabled,
				ConditionTree: cur.ConditionTree, OnSuccess: cur.OnSuccess, OnFailure: cur.OnFailure,
			}
			set(&v.Name, in.Name)
			set(&v.Description, in.Description)
			set(&v.Order, in.Order)
			set(&v.Enabled, in.Enabled)
			set(&v.OnSuccess, in.OnSuccess)
			set(&v.OnFailure, in.OnFailure)
			if in.ConditionTree != nil {
				v.ConditionTree = in.ConditionTree
			}
			rule, err = s.admin.UpdateValidation(ctx, in.RuleID, revOr(in.Rev, cur.Rev), v)
		}
		if err != nil {
			return nil, err
		}
		return s.stepResult(rule, rule.Scope(), rule.ID), nil
	})

	addTool(s, toolSpec{
		name:  "upsert_collection_mapping",
		title: "Create or update collection mapping",
		description: "No-code CRUD on a session-backed document collection, run in a pipeline: insert, find-one, find-many, update, upsert or delete, with filter and data rules that read the request. " +
			"Its result is .Collection.<outputKey>: the document's fields plus _status (success, not_found, error), or a list for find-many; conditions read source collection, key <outputKey>._status or <outputKey>.<field>. Create with scope, targetId, collectionName, operation and outputKey; update with mappingId. See get_guide collection-mappings.",
		schema: inputSchema[upsertMappingInput](fieldRuleEnums(map[string][]any{
			"scope":     scopes,
			"operation": {"insert", "find-one", "find-many", "update", "upsert", "delete"},
		}, "filterRules.items", "dataRules.items")),
	}, func(ctx context.Context, in upsertMappingInput) (any, error) {
		var cm *models.CollectionMapping
		var err error
		if in.MappingID == "" {
			scope, serr := s.createScope(in.Scope, in.TargetID)
			if serr != nil {
				return nil, serr
			}
			cm, err = s.admin.CreateMapping(ctx, scope, models.CollectionMappingInput{
				Name: deref(in.Name), CollectionName: deref(in.CollectionName),
				Operation: models.CollectionOpType(deref(in.Operation)), FilterRules: deref(in.FilterRules),
				DataRules: deref(in.DataRules), OutputKey: deref(in.OutputKey),
				Order: s.orderOr(in.Order, scope), Enabled: in.Enabled == nil || *in.Enabled,
			})
		} else {
			cur, ok := s.admin.View().Mapping(in.MappingID)
			if !ok {
				return nil, admin.NotFound("collection mapping not found")
			}
			m := models.CollectionMappingInput{
				Name: cur.Name, CollectionName: cur.CollectionName, Operation: cur.Operation,
				FilterRules: cur.FilterRules, DataRules: cur.DataRules, OutputKey: cur.OutputKey,
				Order: cur.Order, Enabled: cur.Enabled,
			}
			set(&m.Name, in.Name)
			set(&m.CollectionName, in.CollectionName)
			if in.Operation != nil {
				m.Operation = models.CollectionOpType(*in.Operation)
			}
			set(&m.FilterRules, in.FilterRules)
			set(&m.DataRules, in.DataRules)
			set(&m.OutputKey, in.OutputKey)
			set(&m.Order, in.Order)
			set(&m.Enabled, in.Enabled)
			cm, err = s.admin.UpdateMapping(ctx, in.MappingID, revOr(in.Rev, cur.Rev), m)
		}
		if err != nil {
			return nil, err
		}
		return s.stepResult(cm, cm.Scope(), cm.ID), nil
	})

	addTool(s, toolSpec{
		name:  "upsert_state_binding",
		title: "Create or update state machine binding",
		description: "Connect a request to a state machine instance in a pipeline: event mode sends an event (and moves the instance if a transition allows it), query mode only reads it. " +
			"The result (.State.<outputKey>: state, previousState, _status applied, rejected, duplicate, skipped, found, not_found or error, reason, attributes) is available to response conditions and templates. " +
			"Create with scope, targetId, machineId, outputKey, mode and instanceKey; update with bindingId. See get_guide state-machines.",
		schema: inputSchema[upsertStateBindingInput](fieldRuleEnums(map[string][]any{
			"scope": scopes,
			"mode":  {models.BindingModeEvent, models.BindingModeQuery},
		}, "event", "instanceKey", "idempotencyKey", "attributes.items")),
	}, func(ctx context.Context, in upsertStateBindingInput) (any, error) {
		var b *models.StateMachineBinding
		var err error
		if in.BindingID == "" {
			scope, serr := s.createScope(in.Scope, in.TargetID)
			if serr != nil {
				return nil, serr
			}
			order := s.orderOr(in.Order, scope)
			b, err = s.admin.CreateStateBinding(ctx, scope, admin.StateBindingInput{
				Name: deref(in.Name), MachineID: deref(in.MachineID), OutputKey: deref(in.OutputKey),
				Mode: deref(in.Mode), Event: in.Event, InstanceKey: deref(in.InstanceKey),
				IdempotencyKey: in.IdempotencyKey, Attributes: deref(in.Attributes), When: in.When,
				Order: order, Enabled: in.Enabled,
			})
		} else {
			cur, ok := s.admin.View().StateMachineBinding(in.BindingID)
			if !ok {
				return nil, admin.NotFound("state machine binding not found")
			}
			u := admin.StateBindingInput{
				Name: cur.Name, MachineID: cur.MachineID, OutputKey: cur.OutputKey, Mode: cur.Mode,
				Event: cur.Event, InstanceKey: cur.InstanceKey, IdempotencyKey: cur.IdempotencyKey,
				Attributes: cur.Attributes, When: cur.When, Order: cur.Order, Enabled: in.Enabled,
			}
			set(&u.Name, in.Name)
			set(&u.MachineID, in.MachineID)
			set(&u.OutputKey, in.OutputKey)
			set(&u.Mode, in.Mode)
			set(&u.InstanceKey, in.InstanceKey)
			set(&u.Attributes, in.Attributes)
			set(&u.Order, in.Order)
			if in.Event != nil {
				u.Event = in.Event
			}
			if in.IdempotencyKey != nil {
				u.IdempotencyKey = in.IdempotencyKey
			}
			if in.When != nil {
				u.When = in.When
			}
			b, err = s.admin.UpdateStateBinding(ctx, in.BindingID, revOr(in.Rev, cur.Rev), u)
		}
		if err != nil {
			return nil, err
		}
		return s.stepResult(b, b.Scope(), b.ID), nil
	})

	addTool(s, toolSpec{
		name:  "reorder_pipeline",
		title: "Reorder pipeline",
		description: "Set the order a scope's steps run in. List the steps (type and id, as get_pipeline gives them) in the new order; they get orders 0, 10, 20, ... in one change. " +
			"Steps you leave out keep their order. Returns the scope's pipeline.",
		idempotent: true,
		schema: inputSchema[reorderInput](map[string][]any{
			"scope":            scopes,
			"steps.items.type": {"script", "validation", "collection", "state"},
		}),
	}, func(ctx context.Context, in reorderInput) (any, error) {
		scope, err := parseScope(in.Scope, in.TargetID)
		if err != nil {
			return nil, err
		}
		if err := s.admin.ReorderPipeline(ctx, scope, in.Steps); err != nil {
			return nil, err
		}
		return pipelineView(s.admin.View(), scope), nil
	})
}

// createScope parses a create call's scope and targetId.
func (s *server) createScope(scope, target string) (models.Scope, error) {
	if scope == "" && target == "" {
		return models.Scope{}, admin.Invalid("give scope and targetId to create, or the step's ID to update it")
	}
	return parseScope(scope, target)
}

// orderOr returns *order, or an order after scope's last step.
func (s *server) orderOr(order *int, scope models.Scope) int {
	if order != nil {
		return *order
	}
	return admin.NextOrder(s.admin.View(), scope)
}

// stepResult is a step tool's result: the step as stored and the warnings
// about it.
func (s *server) stepResult(record any, scope models.Scope, id string) withWarnings {
	return withWarnings{Record: record, Warnings: admin.StepWarnings(s.admin.View(), scope, id)}
}

// revOr returns rev, or current when rev is 0: an update made of fields
// overlaid on what was read must not overwrite a change made since.
func revOr(rev, current int64) int64 {
	if rev != 0 {
		return rev
	}
	return current
}

// set copies *from to *to when from is set.
func set[T any](to *T, from *T) {
	if from != nil {
		*to = *from
	}
}
