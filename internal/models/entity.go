package models

// Kind names a type of stored config entity. It is used as the record kind by
// storage backends and as the key for the catalog's per-kind state.
type Kind string

const (
	KindSpec              Kind = "spec"
	KindOperationSettings Kind = "operation_settings"
	KindResponse          Kind = "response"
	KindScript            Kind = "script"
	KindScriptBinding     Kind = "script_binding"
	KindCollectionMapping Kind = "collection_mapping"
	KindValidationRule    Kind = "validation_rule"
	KindTag               Kind = "tag"
	KindAIScenario        Kind = "ai_scenario"
	KindStateMachine      Kind = "state_machine"
	// KindStateMachineBinding attaches a state machine to a spec, operation
	// or response.
	KindStateMachineBinding Kind = "state_machine_binding"
)

// AllKinds lists every stored entity kind in dependency order: a kind only
// references kinds that appear before it. Loading and restoring in this order
// lets reference checks see their targets first.
var AllKinds = []Kind{
	KindTag,
	KindAIScenario,
	KindScript,
	KindSpec,
	KindStateMachine,
	KindOperationSettings,
	KindResponse,
	KindScriptBinding,
	KindCollectionMapping,
	KindValidationRule,
	KindStateMachineBinding,
}

// Valid reports whether k is one of the known kinds.
func (k Kind) Valid() bool {
	for _, known := range AllKinds {
		if k == known {
			return true
		}
	}
	return false
}

// Entity is implemented by every stored config model.
//
// Rev is the entity's revision. Storage assigns it: 0 means the entity has
// never been stored, and every successful write increments it by one. Clients
// may send the revision they last read so that a write based on stale data is
// rejected with a conflict instead of silently overwriting newer changes.
type Entity interface {
	EntityKind() Kind
	EntityID() string
	Revision() int64
	SetRevision(rev int64)
}

// ScopeKind identifies what a scoped entity is attached to.
type ScopeKind string

const (
	ScopeSpec      ScopeKind = "spec"
	ScopeOperation ScopeKind = "operation"
	ScopeResponse  ScopeKind = "response"
	// ScopeNone is returned for a Scope with no target set.
	ScopeNone ScopeKind = ""
)

// Scope is the attachment point shared by script bindings, collection
// mappings and validation rules. Exactly one field is set on a valid scope.
type Scope struct {
	SpecID           string `json:"specId,omitempty"`
	OperationID      string `json:"operationId,omitempty"`
	ResponseConfigID string `json:"responseConfigId,omitempty"`
}

// SpecScope returns a scope attached to a spec.
func SpecScope(specID string) Scope { return Scope{SpecID: specID} }

// OperationScope returns a scope attached to an operation.
func OperationScope(operationID string) Scope { return Scope{OperationID: operationID} }

// ResponseScope returns a scope attached to a response config.
func ResponseScope(responseConfigID string) Scope { return Scope{ResponseConfigID: responseConfigID} }

// Kind reports which target is set. It returns ScopeNone when none is set,
// and the first set field in spec, operation, response order when several are.
// Use Valid to reject scopes with more than one target.
func (s Scope) Kind() ScopeKind {
	switch {
	case s.SpecID != "":
		return ScopeSpec
	case s.OperationID != "":
		return ScopeOperation
	case s.ResponseConfigID != "":
		return ScopeResponse
	default:
		return ScopeNone
	}
}

// TargetID returns the ID of the scope's target.
func (s Scope) TargetID() string {
	switch s.Kind() {
	case ScopeSpec:
		return s.SpecID
	case ScopeOperation:
		return s.OperationID
	case ScopeResponse:
		return s.ResponseConfigID
	default:
		return ""
	}
}

// Valid reports whether exactly one target is set.
func (s Scope) Valid() bool {
	n := 0
	for _, id := range []string{s.SpecID, s.OperationID, s.ResponseConfigID} {
		if id != "" {
			n++
		}
	}
	return n == 1
}

// OperationSettings holds the user-editable settings of an operation.
//
// Operations themselves are derived from the spec's OpenAPI content and never
// stored; this record is the only persisted per-operation data. ID equals the
// derived operation ID.
type OperationSettings struct {
	ID              string           `json:"id"`
	SpecID          string           `json:"specId"`
	SignatureConfig *SignatureConfig `json:"signatureConfig,omitempty"`
	Rev             int64            `json:"rev"`
}

// ---- Entity implementations ----

func (s *Spec) EntityKind() Kind      { return KindSpec }
func (s *Spec) EntityID() string      { return s.ID }
func (s *Spec) Revision() int64       { return s.Rev }
func (s *Spec) SetRevision(rev int64) { s.Rev = rev }

func (o *OperationSettings) EntityKind() Kind      { return KindOperationSettings }
func (o *OperationSettings) EntityID() string      { return o.ID }
func (o *OperationSettings) Revision() int64       { return o.Rev }
func (o *OperationSettings) SetRevision(rev int64) { o.Rev = rev }

func (r *ResponseConfig) EntityKind() Kind      { return KindResponse }
func (r *ResponseConfig) EntityID() string      { return r.ID }
func (r *ResponseConfig) Revision() int64       { return r.Rev }
func (r *ResponseConfig) SetRevision(rev int64) { r.Rev = rev }

func (s *Script) EntityKind() Kind      { return KindScript }
func (s *Script) EntityID() string      { return s.ID }
func (s *Script) Revision() int64       { return s.Rev }
func (s *Script) SetRevision(rev int64) { s.Rev = rev }

func (b *ScriptBinding) EntityKind() Kind      { return KindScriptBinding }
func (b *ScriptBinding) EntityID() string      { return b.ID }
func (b *ScriptBinding) Revision() int64       { return b.Rev }
func (b *ScriptBinding) SetRevision(rev int64) { b.Rev = rev }

func (m *CollectionMapping) EntityKind() Kind      { return KindCollectionMapping }
func (m *CollectionMapping) EntityID() string      { return m.ID }
func (m *CollectionMapping) Revision() int64       { return m.Rev }
func (m *CollectionMapping) SetRevision(rev int64) { m.Rev = rev }

func (v *ValidationRule) EntityKind() Kind      { return KindValidationRule }
func (v *ValidationRule) EntityID() string      { return v.ID }
func (v *ValidationRule) Revision() int64       { return v.Rev }
func (v *ValidationRule) SetRevision(rev int64) { v.Rev = rev }

func (t *Tag) EntityKind() Kind      { return KindTag }
func (t *Tag) EntityID() string      { return t.Name }
func (t *Tag) Revision() int64       { return t.Rev }
func (t *Tag) SetRevision(rev int64) { t.Rev = rev }

func (a *AIScenario) EntityKind() Kind      { return KindAIScenario }
func (a *AIScenario) EntityID() string      { return a.ID }
func (a *AIScenario) Revision() int64       { return a.Rev }
func (a *AIScenario) SetRevision(rev int64) { a.Rev = rev }

// Compile-time checks.
var (
	_ Entity = (*Spec)(nil)
	_ Entity = (*OperationSettings)(nil)
	_ Entity = (*ResponseConfig)(nil)
	_ Entity = (*Script)(nil)
	_ Entity = (*ScriptBinding)(nil)
	_ Entity = (*CollectionMapping)(nil)
	_ Entity = (*ValidationRule)(nil)
	_ Entity = (*Tag)(nil)
	_ Entity = (*AIScenario)(nil)
)
