package models

import "time"

// Instance scopes: where an instance lives.
const (
	// StateScopeGlobal is the scope of every instance of a global machine.
	StateScopeGlobal = "global"
	// StateScopeSessionPrefix starts the scope of a session machine's
	// instance: "session:<session id>".
	StateScopeSessionPrefix = "session:"
)

// SessionStateScope returns the instance scope of a session.
func SessionStateScope(sessionID string) string { return StateScopeSessionPrefix + sessionID }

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
	return &c
}
