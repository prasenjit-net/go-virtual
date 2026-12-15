package models

import "time"

// Instance scopes: where an instance lives.
const (
	// StateScopeGlobal is the scope of every instance of a global machine.
	StateScopeGlobal = "global"
	// StateScopeSessionPrefix starts the scope of a session machine's
	// instance: "session:<session id>".
	StateScopeSessionPrefix = "session:"
	// StateScopeSeed holds the seeds of a session machine: instances every
	// session sees until its first event on the key copies the seed into
	// the session.
	StateScopeSeed = "seed"
)

// SessionStateScope returns the instance scope of a session.
func SessionStateScope(sessionID string) string { return StateScopeSessionPrefix + sessionID }

// IsSessionStateScope reports whether scope belongs to a session.
func IsSessionStateScope(scope string) bool {
	return len(scope) > len(StateScopeSessionPrefix) && scope[:len(StateScopeSessionPrefix)] == StateScopeSessionPrefix
}

// A StateInstance is one persisted run of a state machine, identified by
// machine, scope and key. It is runtime data, like the global store, and is
// not part of the catalog.
type StateInstance struct {
	MachineID string `json:"machineId"`
	Scope     string `json:"scope"`
	Key       string `json:"key"`
	State     string `json:"state"`
	// Attributes holds stored values only: string, float64, bool or nil. A
	// declared attribute that is not stored reads as its default.
	Attributes map[string]any `json:"attributes"`
	// Version is the compare-and-set token: 1 after the first event, and one
	// more after each applied event.
	Version    int64 `json:"version"`
	EventCount int64 `json:"eventCount"`
	// MachineRev is the machine's revision at the last event, for diagnostics.
	MachineRev  int64               `json:"machineRev"`
	History     []StateHistoryEntry `json:"history,omitempty"`
	Idempotency []IdempotencyRecord `json:"idempotency,omitempty"`
	CreatedAt   time.Time           `json:"createdAt"`
	UpdatedAt   time.Time           `json:"updatedAt"`
	// ExpiresAt is set on session-scoped instances only.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// StateSince is when the instance entered its state, for timed
	// transitions. Instances stored before it existed have none: see
	// EnteredAt.
	StateSince *time.Time `json:"stateSince,omitempty"`
}

// EnteredAt is when the instance entered its current state: StateSince,
// else the last history entry into the state, else when it was created.
func (i *StateInstance) EnteredAt() time.Time {
	if i.StateSince != nil {
		return *i.StateSince
	}
	if n := len(i.History); n > 0 && i.History[n-1].To == i.State {
		return i.History[n-1].At
	}
	return i.CreatedAt
}

// A StateHistoryEntry records one applied event.
type StateHistoryEntry struct {
	At         time.Time `json:"at"`
	Event      string    `json:"event"`
	Transition string    `json:"transition"`
	From       string    `json:"from"`
	To         string    `json:"to"`
}

// An IdempotencyRecord remembers an applied event's idempotency key, a hash
// of the event, and what it did, so a retry can return the same result.
type IdempotencyRecord struct {
	Key           string    `json:"key"`
	Hash          string    `json:"hash"`
	Event         string    `json:"event"`
	Transition    string    `json:"transition"`
	PreviousState string    `json:"previousState"`
	State         string    `json:"state"`
	At            time.Time `json:"at"`
}

// Clone returns a deep copy of the instance. Attribute values are scalars,
// so copying the map is enough.
func (i *StateInstance) Clone() *StateInstance {
	if i == nil {
		return nil
	}
	c := *i
	if i.Attributes != nil {
		c.Attributes = make(map[string]any, len(i.Attributes))
		for k, v := range i.Attributes {
			c.Attributes[k] = v
		}
	}
	c.History = append([]StateHistoryEntry(nil), i.History...)
	c.Idempotency = append([]IdempotencyRecord(nil), i.Idempotency...)
	if i.ExpiresAt != nil {
		t := *i.ExpiresAt
		c.ExpiresAt = &t
	}
	if i.StateSince != nil {
		t := *i.StateSince
		c.StateSince = &t
	}
	return &c
}

// StateMachineTrace records what one state machine binding did in a request.
type StateMachineTrace struct {
	BindingID   string `json:"bindingId"`
	BindingName string `json:"bindingName,omitempty"`
	MachineID   string `json:"machineId"`
	MachineName string `json:"machineName,omitempty"`
	OutputKey   string `json:"outputKey"`
	// Scope is where the binding is attached: "spec", "operation" or
	// "response".
	Scope string `json:"scope"`
	// Mode is BindingModeEvent or BindingModeQuery.
	Mode string `json:"mode"`
	// InstanceScope is "global" or "session:<id>".
	InstanceScope string `json:"instanceScope,omitempty"`
	InstanceKey   string `json:"instanceKey,omitempty"`
	Event         string `json:"event,omitempty"`
	// EventAttributes are the attribute names the event carried. Values are
	// in the request the trace already holds.
	EventAttributes []string `json:"eventAttributes,omitempty"`
	Status          string   `json:"status"`
	Reason          string   `json:"reason,omitempty"`
	Detail          string   `json:"detail,omitempty"`
	PreviousState   string   `json:"previousState,omitempty"`
	State           string   `json:"state,omitempty"`
	Transition      string   `json:"transition,omitempty"`
	Created         bool     `json:"created,omitempty"`
	Version         int64    `json:"version,omitempty"`
	// Candidates are the transitions tried, in order, and whether each
	// guard held.
	Candidates []StateTraceCandidate `json:"candidates,omitempty"`
	// Missing names the request sources that were empty, such as the
	// instance key's, when the binding could not run.
	Missing    string  `json:"missing,omitempty"`
	DurationMs float64 `json:"durationMs"`
}

// StateTraceCandidate is one transition tried for an event.
type StateTraceCandidate struct {
	Transition string `json:"transition"`
	To         string `json:"to"`
	GuardHeld  bool   `json:"guardHeld"`
}
