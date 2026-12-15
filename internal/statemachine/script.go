package statemachine

import (
	"github.com/prasenjit/go-virtual/internal/logging"
	"github.com/prasenjit/go-virtual/internal/models"
)

// ScriptMachines is what a script reaches through the state_machine module:
// the machines of one spec, by name, in one request's scope. It runs events
// the way bindings do, with the same engine and store, and returns the same
// results (always with _status).
type ScriptMachines struct {
	Service *Service
	// Lookup finds a machine of the spec by name.
	Lookup func(name string) (*models.StateMachine, bool)
	// Session returns the request's session ID, "" when it has none. It is
	// called on every use: a script may create the session as it runs.
	Session func() string
	// Observe, when set, is told about every call: label is the event name,
	// "other" for an event no transition names, or "query".
	Observe func(m *models.StateMachine, label string, res Result)
}

// Send sends event to the instance key of machine name.
func (s *ScriptMachines) Send(name, key, event string, attributes map[string]any, idempotencyKey string) map[string]any {
	if attributes == nil {
		attributes = map[string]any{}
	}
	ev := Event{Name: event, Attributes: attributes, IdempotencyKey: idempotencyKey}
	m, scope, res, ok := s.resolve(name, key)
	if !ok {
		res.Event = event
		return res.Output()
	}
	res, _, err := s.Service.Send(m, scope, key, ev)
	s.done(m, eventLabel(m, event), res, err)
	return res.Output()
}

// Get reads the instance key of machine name without changing it.
func (s *ScriptMachines) Get(name, key string) map[string]any {
	m, scope, res, ok := s.resolve(name, key)
	if !ok {
		return res.Output()
	}
	res, _, err := s.Service.Query(m, scope, key)
	s.done(m, "query", res, err)
	return res.Output()
}

func (s *ScriptMachines) resolve(name, key string) (*models.StateMachine, string, Result, bool) {
	var m *models.StateMachine
	if s.Lookup != nil {
		m, _ = s.Lookup(name)
	}
	if m == nil {
		return nil, "", Result{Status: StatusError, Reason: ReasonNotFound, Detail: "machine", Key: key}, false
	}
	if !m.Enabled {
		return nil, "", Result{Status: StatusSkipped, Reason: ReasonDisabled, Key: key}, false
	}
	sessionID := ""
	if s.Session != nil {
		sessionID = s.Session()
	}
	scope, ok := Scope(m, sessionID)
	if !ok {
		return nil, "", Result{Status: StatusError, Reason: ReasonNoSession, Key: key}, false
	}
	return m, scope, Result{}, true
}

func (s *ScriptMachines) done(m *models.StateMachine, label string, res Result, err error) {
	if err != nil {
		logging.Logger("statemachine.script").Error("State machine store failed",
			"event", "state_machine_store_failed", "machine_id", m.ID, "error", err)
	}
	if s.Observe != nil {
		s.Observe(m, label, res)
	}
}

// eventLabel is event if some transition of m names it, else "other", so
// that metric labels stay within the names a machine knows.
func eventLabel(m *models.StateMachine, event string) string {
	if event != "" {
		for _, t := range m.Transitions {
			if t.Event == event {
				return event
			}
		}
	}
	return "other"
}
