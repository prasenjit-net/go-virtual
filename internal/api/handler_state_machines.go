package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/statemachine"
)

// State machines belong to a spec. Their definitions are catalog records
// with the usual revision rules; lint and simulate work on drafts and store
// nothing.

// stateMachineInput is the body of a create or update. ID and spec come
// from the URL. Enabled defaults to true on create.
type stateMachineInput struct {
	models.StateMachine
	Enabled *bool `json:"enabled"`
}

func bindStateMachine(c *gin.Context) (*stateMachineInput, bool) {
	var in stateMachineInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil, false
	}
	return &in, true
}

// lintOrReject normalises m and answers 400 with every problem when lint
// finds errors. The catalog checks again; this gives the designer the
// structured list.
func lintOrReject(c *gin.Context, m *models.StateMachine) bool {
	statemachine.Normalize(m)
	problems := statemachine.Lint(m)
	if err := statemachine.Err(problems); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "problems": problems})
		return false
	}
	return true
}

// ListSpecStateMachines lists a spec's machines, by name.
func (h *Handler) ListSpecStateMachines(c *gin.Context) {
	view := h.cat.View()
	if _, ok := view.Spec(c.Param("id")); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "spec not found"})
		return
	}
	c.JSON(http.StatusOK, view.StateMachines(c.Param("id")))
}

// CreateStateMachine creates a machine in a spec.
func (h *Handler) CreateStateMachine(c *gin.Context) {
	specID := c.Param("id")
	if _, ok := h.cat.View().Spec(specID); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "spec not found"})
		return
	}
	in, ok := bindStateMachine(c)
	if !ok {
		return
	}
	m := in.StateMachine
	m.ID, m.SpecID, m.Rev = generateID(), specID, 0
	m.Enabled = in.Enabled == nil || *in.Enabled
	if !lintOrReject(c, &m) {
		return
	}
	if !h.update(c, func(tx *catalog.Tx) error { return tx.Insert(&m) }) {
		return
	}
	setETag(c, m.Rev)
	c.JSON(http.StatusCreated, &m)
}

// GetStateMachine returns a machine.
func (h *Handler) GetStateMachine(c *gin.Context) {
	m, ok := h.cat.View().StateMachine(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "state machine not found"})
		return
	}
	setETag(c, m.Rev)
	c.JSON(http.StatusOK, m)
}

// UpdateStateMachine replaces a machine's definition. Instances keep their
// state and attributes; see the plan on edits with live instances.
func (h *Handler) UpdateStateMachine(c *gin.Context) {
	id := c.Param("id")
	old, ok := h.cat.View().StateMachine(id)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "state machine not found"})
		return
	}
	in, ok := bindStateMachine(c)
	if !ok {
		return
	}
	rev, ok := clientRev(c, in.Rev)
	if !ok {
		return
	}
	m := in.StateMachine
	m.ID, m.SpecID = id, old.SpecID
	m.Enabled = old.Enabled
	if in.Enabled != nil {
		m.Enabled = *in.Enabled
	}
	if !lintOrReject(c, &m) {
		return
	}
	if !h.update(c, func(tx *catalog.Tx) error {
		cur, found := tx.StateMachine(id)
		if !found {
			return notFoundErr("state machine not found")
		}
		m.SpecID = cur.SpecID
		m.Rev = rev
		return tx.Put(&m)
	}) {
		return
	}
	setETag(c, m.Rev)
	c.JSON(http.StatusOK, &m)
}

// DeleteStateMachine deletes a machine and its bindings; its instances are
// removed after the commit.
func (h *Handler) DeleteStateMachine(c *gin.Context) {
	id := c.Param("id")
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	if !h.update(c, func(tx *catalog.Tx) error {
		if _, found := tx.StateMachine(id); !found {
			return notFoundErr("state machine not found")
		}
		if err := tx.CheckRev(models.KindStateMachine, id, rev); err != nil {
			return err
		}
		return tx.Delete(models.KindStateMachine, id)
	}) {
		return
	}
	c.Status(http.StatusNoContent)
}

// ListMachineBindings lists every binding of a machine, wherever it is
// attached: what deleting the machine would delete.
func (h *Handler) ListMachineBindings(c *gin.Context) {
	view := h.cat.View()
	if _, ok := view.StateMachine(c.Param("id")); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "state machine not found"})
		return
	}
	c.JSON(http.StatusOK, view.MachineBindings(c.Param("id")))
}

// LintStateMachine checks a draft definition and stores nothing. It answers
// 200 whatever it finds: valid says whether a save would be accepted.
func (h *Handler) LintStateMachine(c *gin.Context) {
	var m models.StateMachine
	if err := c.ShouldBindJSON(&m); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	statemachine.Normalize(&m)
	problems := statemachine.Lint(&m)
	if problems == nil {
		problems = []statemachine.Problem{}
	}
	c.JSON(http.StatusOK, gin.H{
		"valid":    statemachine.Err(problems) == nil,
		"problems": problems,
		"machine":  &m,
	})
}

// maxSimulatedEvents bounds one simulation.
const maxSimulatedEvents = 200

// maxSimulatedWait bounds one wait in a simulation.
const maxSimulatedWait = 10 * 366 * 24 * time.Hour

type simulateInput struct {
	// MachineID simulates a stored machine; Machine a draft. One is needed.
	MachineID string               `json:"machineId"`
	Machine   *models.StateMachine `json:"machine"`
	// Start is the instance to start from; none means a new instance.
	Start *struct {
		State      string         `json:"state"`
		Attributes map[string]any `json:"attributes"`
		EventCount int64          `json:"eventCount"`
	} `json:"start"`
	Key string `json:"key"`
	// Events are sent in order. An entry with wait (a duration such as
	// "30s") lets that much time pass instead, taking the timed transitions
	// that fall due.
	Events []struct {
		Event          string         `json:"event"`
		Attributes     map[string]any `json:"attributes"`
		IdempotencyKey string         `json:"idempotencyKey"`
		Wait           string         `json:"wait"`
	} `json:"events"`
}

// SimulateStateMachine sends a list of events to an instance that exists
// only for the request, with the same engine as real requests, and returns
// every step. Nothing is stored.
func (h *Handler) SimulateStateMachine(c *gin.Context) {
	var in simulateInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var m *models.StateMachine
	switch {
	case in.Machine != nil:
		m = in.Machine
	case in.MachineID != "":
		stored, ok := h.cat.View().StateMachine(in.MachineID)
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "state machine not found"})
			return
		}
		m = stored
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "give machine (a draft) or machineId"})
		return
	}
	if !lintOrReject(c, m) {
		return
	}
	if len(in.Events) > maxSimulatedEvents {
		c.JSON(http.StatusBadRequest, gin.H{"error": "at most 200 events can be simulated at once"})
		return
	}
	key := in.Key
	if key == "" {
		key = "simulated"
	}
	now := time.Now().UTC()
	var start *models.StateInstance
	if in.Start != nil {
		if m.State(in.Start.State) == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "start.state is not a state of the machine"})
			return
		}
		attrs := map[string]any{}
		for name, v := range in.Start.Attributes {
			a := m.Attribute(name)
			if a == nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "start.attributes: the machine has no attribute " + name})
				return
			}
			cv, err := statemachine.Convert(a.Type, v)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "start.attributes: " + name + " must be a " + a.Type})
				return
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
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("events[%d].wait %q must be a duration such as 30s or 5m, up to %v", i, e.Wait, maxSimulatedWait)})
				return
			}
			inputs[i] = statemachine.SimInput{Wait: d}
			continue
		}
		inputs[i] = statemachine.SimInput{Event: statemachine.Event{Name: e.Event, Attributes: e.Attributes, IdempotencyKey: e.IdempotencyKey}}
	}

	type step struct {
		Event    string                   `json:"event"`
		Wait     string                   `json:"wait,omitempty"`
		Result   map[string]any           `json:"result"`
		Instance *instanceView            `json:"instance"`
		Timed    []statemachine.TimedStep `json:"timed,omitempty"`
	}
	steps := []step{}
	for _, s := range statemachine.SimulateSteps(m, start, key, inputs, now) {
		st := step{Event: s.Event.Name, Result: resultBody(s.Result), Instance: newInstanceView(m, s.Instance), Timed: s.Timed}
		if s.Wait > 0 {
			st.Wait = s.Wait.String()
		}
		steps = append(steps, st)
	}
	c.JSON(http.StatusOK, gin.H{"steps": steps, "problems": statemachine.Lint(m)})
}

// resultBody is a result as the API returns it: the fields templates see,
// plus the transitions that were tried.
func resultBody(r statemachine.Result) map[string]any {
	out := r.Output()
	if r.Candidates != nil {
		out["candidates"] = r.Candidates
	} else {
		out["candidates"] = []statemachine.Candidate{}
	}
	return out
}

// instanceView is an instance as the API returns it: attributes as they
// read (converted, with defaults), without the idempotency records.
type instanceView struct {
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

func newInstanceView(m *models.StateMachine, inst *models.StateInstance) *instanceView {
	if inst == nil {
		return nil
	}
	history := inst.History
	if history == nil {
		history = []models.StateHistoryEntry{}
	}
	return &instanceView{
		Key: inst.Key, Scope: inst.Scope, State: inst.State,
		Attributes: statemachine.View(m, inst.Attributes),
		Version:    inst.Version, EventCount: inst.EventCount, History: history,
		UnknownState: m.State(inst.State) == nil,
		CreatedAt:    inst.CreatedAt, UpdatedAt: inst.UpdatedAt, ExpiresAt: inst.ExpiresAt,
		StateSince: inst.EnteredAt(),
	}
}

// decodeJSON is a small helper for bodies with optional fields.
func decodeJSON(c *gin.Context, v any) bool {
	dec := json.NewDecoder(c.Request.Body)
	if err := dec.Decode(v); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON body: " + err.Error()})
		return false
	}
	return true
}
