package models

// A StateMachine is a blueprint: the states an instance can be in, the events
// that move it between them, and the attributes it keeps. It belongs to one
// spec. What gets persisted is an instance of it (see internal/store), never
// the machine itself. See docs/state-machines.html.

// State machine visibility: who sees an instance.
const (
	// StateMachineSession gives each session its own instances.
	StateMachineSession = "session"
	// StateMachineGlobal shares every instance between all clients.
	StateMachineGlobal = "global"
)

// What an event for an unknown instance key does.
const (
	// OnMissingCreate starts a new instance in the initial state.
	OnMissingCreate = "create"
	// OnMissingReject rejects the event with reason "not_found".
	OnMissingReject = "reject"
)

// Attribute types. Values of every type may also be null.
const (
	AttrString  = "string"
	AttrNumber  = "number"
	AttrBoolean = "boolean"
)

// Store rule operations.
const (
	StoreSet       = "set"
	StoreUnset     = "unset"
	StoreIncrement = "increment"
)

// Store rule value sources.
const (
	StoreFromEvent     = "event"     // Key names an attribute of the event
	StoreFromAttribute = "attribute" // Key names a stored attribute (copy)
	StoreFromLiteral   = "literal"   // Value holds the value
	StoreFromMeta      = "meta"      // Key is one of the StoreMeta* names
)

// Meta values a store rule can write.
const (
	StoreMetaNow            = "now"            // RFC 3339 time of the event
	StoreMetaEvent          = "event"          // the event name
	StoreMetaPreviousState  = "previousState"  // the state before the transition
	StoreMetaKey            = "key"            // the instance key
	StoreMetaIdempotencyKey = "idempotencyKey" // the event's idempotency key, or null
)

// Guard condition sources. A guard reads only the event and the instance,
// never the HTTP request, so a machine behaves the same from every binding,
// from the admin API and in the simulator.
const (
	GuardSourceEvent     = "event"     // Key: an attribute of the incoming event
	GuardSourceAttribute = "attribute" // Key: a stored attribute, before the transition
	GuardSourceInstance  = "instance"  // Key: one of the GuardInstance* names
)

// Instance facts a guard can read with source "instance".
const (
	GuardInstanceState      = "state"
	GuardInstanceKey        = "key"
	GuardInstanceEventCount = "eventCount"
)

// AnyState in a transition's From means every state that is not final; as an
// event name it matches every event.
const AnyState = "*"

// StateMachine is a state machine definition.
type StateMachine struct {
	ID          string `json:"id"`
	SpecID      string `json:"specId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Enabled     bool   `json:"enabled"`
	// Visibility is StateMachineSession or StateMachineGlobal.
	Visibility string `json:"visibility"`
	// OnMissingInstance is OnMissingCreate or OnMissingReject.
	OnMissingInstance string              `json:"onMissingInstance"`
	InitialState      string              `json:"initialState"`
	States            []MachineState      `json:"states"`
	Attributes        []MachineAttribute  `json:"attributes"`
	Transitions       []MachineTransition `json:"transitions"`
	Rev               int64               `json:"rev"`
}

// MachineState is one state of a machine.
type MachineState struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Final       bool   `json:"final,omitempty"`
	// Layout is where the designer draws the state. The engine ignores it.
	Layout *NodeLayout `json:"layout,omitempty"`
}

// NodeLayout is a position on the designer's canvas.
type NodeLayout struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// MachineAttribute declares an attribute an instance can store. Store rules
// may only write declared attributes, and stored values always have the
// declared type (or are null).
type MachineAttribute struct {
	Name string `json:"name"`
	// Type is AttrString, AttrNumber or AttrBoolean.
	Type string `json:"type"`
	// Default is read when the attribute has no stored value. nil means none.
	Default any `json:"default,omitempty"`
}

// MachineTransition moves an instance from one of From to To when Event
// arrives and Guard holds, applying Store on the way. Transitions are tried in
// the order listed; the first that matches wins.
type MachineTransition struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
	// Event is the event name, or AnyState for every event. A timed
	// transition has none.
	Event string `json:"event"`
	// After makes the transition timed: it is taken on its own once the
	// instance has been in a source state this long, a Go duration such as
	// "30s" or "5m". It is applied when the instance is next read or sent an
	// event, at the time it fell due.
	After string `json:"after,omitempty"`
	// From lists source states, or is [AnyState] for every non-final state.
	From []string `json:"from"`
	To   string   `json:"to"`
	// Guard must hold for the transition to be taken; nil always holds. Its
	// conditions use the GuardSource* sources.
	Guard *ConditionNode `json:"guard,omitempty"`
	Store []StoreRule    `json:"store,omitempty"`
}

// StoreRule writes one attribute as part of a transition.
type StoreRule struct {
	// Op is StoreSet, StoreUnset or StoreIncrement.
	Op        string `json:"op"`
	Attribute string `json:"attribute"`
	// From is a StoreFrom* source; unused by StoreUnset.
	From string `json:"from,omitempty"`
	// Key names the event attribute, stored attribute or meta value to read.
	Key string `json:"key,omitempty"`
	// Value is the literal value, for From == StoreFromLiteral.
	Value any `json:"value,omitempty"`
	// Required rejects the event when the event attribute it reads is
	// missing, instead of skipping the rule.
	Required bool `json:"required,omitempty"`
}

// State returns the named state, or nil.
func (m *StateMachine) State(name string) *MachineState {
	for i := range m.States {
		if m.States[i].Name == name {
			return &m.States[i]
		}
	}
	return nil
}

// Attribute returns the named attribute declaration, or nil.
func (m *StateMachine) Attribute(name string) *MachineAttribute {
	for i := range m.Attributes {
		if m.Attributes[i].Name == name {
			return &m.Attributes[i]
		}
	}
	return nil
}

// Binding modes.
const (
	// BindingModeEvent sends an event built from the request.
	BindingModeEvent = "event"
	// BindingModeQuery reads an instance and changes nothing.
	BindingModeQuery = "query"
)

// StateMachineBinding attaches a machine to a spec, an operation or a response
// config. Exactly one of SpecID, OperationID and ResponseConfigID is set, and
// the machine belongs to the same spec. The result is exposed to conditions
// (source "state") and templates ({{.State.<OutputKey>}}).
type StateMachineBinding struct {
	ID               string `json:"id"`
	SpecID           string `json:"specId,omitempty"`
	OperationID      string `json:"operationId,omitempty"`
	ResponseConfigID string `json:"responseConfigId,omitempty"`

	MachineID string `json:"machineId"`
	Name      string `json:"name"`
	OutputKey string `json:"outputKey"`
	// Mode is BindingModeEvent or BindingModeQuery.
	Mode string `json:"mode"`

	// Event gives the event name; usually a literal. Event mode only.
	Event *FieldMappingRule `json:"event,omitempty"`
	// InstanceKey gives the instance key, for example the path parameter
	// orderId. TargetField is unused.
	InstanceKey FieldMappingRule `json:"instanceKey"`
	// IdempotencyKey, when set and present, lets a retried request return
	// the earlier result instead of applying the event again.
	IdempotencyKey *FieldMappingRule `json:"idempotencyKey,omitempty"`
	// Attributes build the event's attributes: TargetField is the attribute
	// name. Event mode only.
	Attributes []FieldMappingRule `json:"attributes,omitempty"`
	// When, if set, must hold for the binding to run; otherwise its result is
	// "skipped". It uses the same sources as response conditions.
	When *ConditionNode `json:"when,omitempty"`

	Order   int   `json:"order"`
	Enabled bool  `json:"enabled"`
	Rev     int64 `json:"rev"`
}

// Scope returns what this binding is attached to.
func (b *StateMachineBinding) Scope() Scope {
	return Scope{SpecID: b.SpecID, OperationID: b.OperationID, ResponseConfigID: b.ResponseConfigID}
}

func (m *StateMachine) EntityKind() Kind      { return KindStateMachine }
func (m *StateMachine) EntityID() string      { return m.ID }
func (m *StateMachine) Revision() int64       { return m.Rev }
func (m *StateMachine) SetRevision(rev int64) { m.Rev = rev }

func (b *StateMachineBinding) EntityKind() Kind      { return KindStateMachineBinding }
func (b *StateMachineBinding) EntityID() string      { return b.ID }
func (b *StateMachineBinding) Revision() int64       { return b.Rev }
func (b *StateMachineBinding) SetRevision(rev int64) { b.Rev = rev }

var (
	_ Entity = (*StateMachine)(nil)
	_ Entity = (*StateMachineBinding)(nil)
)
