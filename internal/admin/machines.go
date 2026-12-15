package admin

import (
	"context"
	"fmt"
	"time"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/statemachine"
)

// State machines belong to a spec. Definitions are normalised and linted
// before they are stored; a definition with lint errors is refused with an
// *InvalidError whose Problems lists every problem.

func lintMachine(m *models.StateMachine) error {
	statemachine.Normalize(m)
	problems := statemachine.Lint(m)
	if err := statemachine.Err(problems); err != nil {
		return &InvalidError{Msg: err.Error(), Problems: problems}
	}
	return nil
}

// CreateStateMachine stores m in spec specID. It is enabled unless enabled
// says otherwise.
func (s *Service) CreateStateMachine(ctx context.Context, specID string, m models.StateMachine, enabled *bool) (*models.StateMachine, error) {
	if _, ok := s.cat.View().Spec(specID); !ok {
		return nil, NotFound("spec not found")
	}
	m.ID, m.SpecID, m.Rev = NewID(), specID, 0
	m.Enabled = enabled == nil || *enabled
	if err := lintMachine(&m); err != nil {
		return nil, err
	}
	if err := s.cat.Update(ctx, func(tx *catalog.Tx) error { return tx.Insert(&m) }); err != nil {
		return nil, err
	}
	return &m, nil
}

// UpdateStateMachine replaces machine id's definition with m. It stays in
// its spec, and keeps its enabled flag when enabled is nil. Instances keep
// their state and attributes.
func (s *Service) UpdateStateMachine(ctx context.Context, id string, rev int64, m models.StateMachine, enabled *bool) (*models.StateMachine, error) {
	old, ok := s.cat.View().StateMachine(id)
	if !ok {
		return nil, NotFound("state machine not found")
	}
	m.ID, m.SpecID, m.Enabled = id, old.SpecID, old.Enabled
	if enabled != nil {
		m.Enabled = *enabled
	}
	if err := lintMachine(&m); err != nil {
		return nil, err
	}
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		cur, found := tx.StateMachine(id)
		if !found {
			return NotFound("state machine not found")
		}
		m.SpecID, m.Rev = cur.SpecID, rev
		return tx.Put(&m)
	})
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// MaxSimulatedEvents bounds one simulation.
const MaxSimulatedEvents = 200

// maxSimulatedWait bounds one wait in a simulation.
const maxSimulatedWait = 10 * 366 * 24 * time.Hour

// SimulateStart is the instance a simulation starts from.
type SimulateStart struct {
	State      string         `json:"state"`
	Attributes map[string]any `json:"attributes"`
	EventCount int64          `json:"eventCount"`
}

// SimulateEvent is one entry of a simulation: an event, or with Wait (a
// duration such as "30s") that much time passing, which takes the timed
// transitions that fall due.
type SimulateEvent struct {
	Event          string         `json:"event"`
	Attributes     map[string]any `json:"attributes"`
	IdempotencyKey string         `json:"idempotencyKey"`
	Wait           string         `json:"wait"`
}

// SimulateInput is a simulation request.
type SimulateInput struct {
	// MachineID simulates a stored machine; Machine a draft. One is needed.
	MachineID string               `json:"machineId,omitempty"`
	Machine   *models.StateMachine `json:"machine,omitempty"`
	// Start is the instance to start from; none means a new instance.
	Start  *SimulateStart  `json:"start,omitempty"`
	Key    string          `json:"key,omitempty"`
	Events []SimulateEvent `json:"events"`
}

// SimulateStep is what one entry did.
type SimulateStep struct {
	Event    string                   `json:"event"`
	Wait     string                   `json:"wait,omitempty"`
	Result   map[string]any           `json:"result"`
	Instance *InstanceView            `json:"instance"`
	Timed    []statemachine.TimedStep `json:"timed,omitempty"`
}

// Simulation is a simulation's result. Problems holds lint warnings.
type Simulation struct {
	Steps    []SimulateStep         `json:"steps"`
	Problems []statemachine.Problem `json:"problems"`
}

// Simulate sends in.Events to an instance that exists only for the call,
// with the same engine as real requests. Nothing is stored.
func (s *Service) Simulate(in SimulateInput) (*Simulation, error) {
	var m *models.StateMachine
	switch {
	case in.Machine != nil:
		m = in.Machine
	case in.MachineID != "":
		stored, ok := s.cat.View().StateMachine(in.MachineID)
		if !ok {
			return nil, NotFound("state machine not found")
		}
		m = stored
	default:
		return nil, Invalid("give machine (a draft) or machineId")
	}
	if err := lintMachine(m); err != nil {
		return nil, err
	}
	if len(in.Events) > MaxSimulatedEvents {
		return nil, Invalid(fmt.Sprintf("at most %d events can be simulated at once", MaxSimulatedEvents))
	}
	key := in.Key
	if key == "" {
		key = "simulated"
	}
	now := time.Now().UTC()
	var start *models.StateInstance
	if in.Start != nil {
		if m.State(in.Start.State) == nil {
			return nil, Invalid("start.state is not a state of the machine")
		}
		attrs := map[string]any{}
		for name, v := range in.Start.Attributes {
			a := m.Attribute(name)
			if a == nil {
				return nil, Invalid("start.attributes: the machine has no attribute " + name)
			}
			cv, err := statemachine.Convert(a.Type, v)
			if err != nil {
				return nil, Invalid("start.attributes: " + name + " must be a " + a.Type)
			}
			attrs[name] = cv
		}
		start = &models.StateInstance{
			MachineID: m.ID, Key: key, State: in.Start.State, Attributes: attrs,
			Version: 1, EventCount: in.Start.EventCount, CreatedAt: now, UpdatedAt: now,
		}
	}
	inputs := make([]statemachine.SimInput, len(in.Events))
	for i, e := range in.Events {
		if e.Wait != "" {
			d, err := time.ParseDuration(e.Wait)
			if err != nil || d <= 0 || d > maxSimulatedWait {
				return nil, Invalid(fmt.Sprintf("events[%d].wait %q must be a duration such as 30s or 5m, up to %v", i, e.Wait, maxSimulatedWait))
			}
			inputs[i] = statemachine.SimInput{Wait: d}
			continue
		}
		inputs[i] = statemachine.SimInput{Event: statemachine.Event{Name: e.Event, Attributes: e.Attributes, IdempotencyKey: e.IdempotencyKey}}
	}

	steps := []SimulateStep{}
	for _, st := range statemachine.SimulateSteps(m, start, key, inputs, now) {
		step := SimulateStep{Event: st.Event.Name, Result: ResultBody(st.Result), Instance: NewInstanceView(m, st.Instance), Timed: st.Timed}
		if st.Wait > 0 {
			step.Wait = st.Wait.String()
		}
		steps = append(steps, step)
	}
	return &Simulation{Steps: steps, Problems: statemachine.Lint(m)}, nil
}

// ResultBody is a state machine result as the API returns it: the fields
// templates see, plus the transitions that were tried.
func ResultBody(r statemachine.Result) map[string]any {
	out := r.Output()
	if r.Candidates != nil {
		out["candidates"] = r.Candidates
	} else {
		out["candidates"] = []statemachine.Candidate{}
	}
	return out
}

// InstanceView is an instance as the API returns it: attributes as they
// read (converted, with defaults), without the idempotency records.
type InstanceView struct {
	Key        string                     `json:"key"`
	Scope      string                     `json:"scope,omitempty"`
	State      string                     `json:"state"`
	Attributes map[string]any             `json:"attributes"`
	Version    int64                      `json:"version"`
	EventCount int64                      `json:"eventCount"`
	History    []models.StateHistoryEntry `json:"history"`
	// UnknownState is set when the machine no longer has the state.
	UnknownState bool       `json:"unknownState,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
	ExpiresAt    *time.Time `json:"expiresAt,omitempty"`
	// StateSince is when the instance entered its state.
	StateSince time.Time `json:"stateSince"`
}

// NewInstanceView returns inst as machine m reads it; nil for nil.
func NewInstanceView(m *models.StateMachine, inst *models.StateInstance) *InstanceView {
	if inst == nil {
		return nil
	}
	history := inst.History
	if history == nil {
		history = []models.StateHistoryEntry{}
	}
	return &InstanceView{
		Key: inst.Key, Scope: inst.Scope, State: inst.State,
		Attributes: statemachine.View(m, inst.Attributes),
		Version:    inst.Version, EventCount: inst.EventCount, History: history,
		UnknownState: m.State(inst.State) == nil,
		CreatedAt:    inst.CreatedAt, UpdatedAt: inst.UpdatedAt, ExpiresAt: inst.ExpiresAt,
		StateSince: inst.EnteredAt(),
	}
}
