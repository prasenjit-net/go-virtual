package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tidwall/gjson"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/condition"
	"github.com/prasenjit/go-virtual/internal/logging"
	"github.com/prasenjit/go-virtual/internal/metrics"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/scripting"
	"github.com/prasenjit/go-virtual/internal/statemachine"
	"github.com/prasenjit/go-virtual/internal/store"
)

// SetStateService wires the state machine service into the engine. Without
// one, state machine bindings do not run.
func (e *Engine) SetStateService(s *statemachine.Service) { e.stateService = s }

// scriptMachines gives a request's scripts the spec's machines through the
// state_machine module, in the request's scope. It is nil when state
// machines are off.
func (e *Engine) scriptMachines(view catalog.Reader, specID string, sess store.SessionState) scripting.Machines {
	if e.stateService == nil {
		return nil
	}
	return &statemachine.ScriptMachines{
		Service: e.stateService,
		Lookup:  func(name string) (*models.StateMachine, bool) { return view.StateMachineByName(specID, name) },
		Session: func() string { _, id := sessionOf(sess); return id },
		Observe: func(m *models.StateMachine, label string, res statemachine.Result) {
			metrics.StateMachineEventsTotal.WithLabelValues(specID, m.ID, label, res.Status).Inc()
		},
	}
}

// machineRun carries one request's state machine results through the
// pipeline: the outputs (.State and the "state" condition source) and the
// traces.
type machineRun struct {
	output map[string]any
	traces []models.StateMachineTrace
}

func newMachineRun() *machineRun { return &machineRun{output: map[string]any{}} }

// requestValues is what a binding's value rules read from.
type requestValues struct {
	pathParams map[string]string
	query      map[string][]string
	headers    http.Header
	body       string
	session    store.SessionState // nil, or a session that exists
	reqData    *condition.RequestData
}

// sessionOf returns the request's session if it exists, without creating a
// lazy one, and its ID.
func sessionOf(sess store.SessionState) (store.SessionState, string) {
	if lazy, ok := sess.(*store.LazySession); ok {
		sess = lazy.Materialized()
	}
	if sess == nil {
		return nil, ""
	}
	return sess, sess.Info(false).ID
}

// runMachineBindings runs the enabled bindings of one scope in order. Each
// result is visible to the next binding's conditions and values.
func (e *Engine) runMachineBindings(view catalog.Reader, specID, scope string, bindings []*models.StateMachineBinding,
	vals *requestValues, sess store.SessionState, run *machineRun) {
	if e.stateService == nil || len(bindings) == 0 {
		return
	}
	session, sessionID := sessionOf(sess)
	vals.session = session
	if vals.reqData != nil {
		vals.reqData.StateOutput = run.output
	}
	for _, b := range bindings {
		if b == nil || !b.Enabled {
			continue
		}
		start := time.Now()
		res, tr := e.runMachineBinding(view, specID, b, vals, sessionID)
		tr.Scope = scope
		tr.DurationMs = float64(time.Since(start).Microseconds()) / 1000
		run.output[b.OutputKey] = res.Output()
		run.traces = append(run.traces, tr)
	}
}

func (e *Engine) runMachineBinding(view catalog.Reader, specID string, b *models.StateMachineBinding, vals *requestValues, sessionID string) (statemachine.Result, models.StateMachineTrace) {
	tr := models.StateMachineTrace{
		BindingID: b.ID, BindingName: b.Name, MachineID: b.MachineID, OutputKey: b.OutputKey, Mode: b.Mode,
	}
	finish := func(res statemachine.Result, label string) (statemachine.Result, models.StateMachineTrace) {
		tr.Status, tr.Reason, tr.Detail = res.Status, res.Reason, res.Detail
		tr.State, tr.PreviousState, tr.Transition = res.State, res.PreviousState, res.Transition
		tr.Created, tr.Version = res.Created, res.Version
		for _, c := range res.Candidates {
			tr.Candidates = append(tr.Candidates, models.StateTraceCandidate{Transition: c.Transition, To: c.To, GuardHeld: c.GuardHeld})
		}
		metrics.StateMachineEventsTotal.WithLabelValues(specID, b.MachineID, label, res.Status).Inc()
		return res, tr
	}
	label := "query"

	m, ok := view.StateMachine(b.MachineID)
	if !ok {
		return finish(statemachine.Rejection(statemachine.StatusError, statemachine.ReasonNotFound), label)
	}
	tr.MachineName = m.Name
	if b.Mode == models.BindingModeEvent {
		label = "other"
		if b.Event != nil && b.Event.SourceType == "literal" && handles(m, b.Event.SourceKey) {
			label = b.Event.SourceKey
		}
	}
	if !m.Enabled {
		return finish(statemachine.Rejection(statemachine.StatusSkipped, statemachine.ReasonDisabled), label)
	}
	if b.When != nil && !e.condEvaluator.EvaluateTree(b.When, vals.reqData) {
		return finish(statemachine.Rejection(statemachine.StatusSkipped, "when"), label)
	}
	scope, ok := statemachine.Scope(m, sessionID)
	if !ok {
		return finish(statemachine.Rejection(statemachine.StatusError, statemachine.ReasonNoSession), label)
	}
	tr.InstanceScope = scope
	key, ok := resolveString(b.InstanceKey, vals)
	if !ok || key == "" {
		tr.Missing = "instanceKey"
		return finish(statemachine.Rejection(statemachine.StatusError, statemachine.ReasonNoKey), label)
	}
	tr.InstanceKey = key

	var (
		res statemachine.Result
		err error
	)
	if b.Mode == models.BindingModeQuery {
		res, _, err = e.stateService.Query(m, scope, key)
	} else {
		ev := statemachine.Event{Attributes: map[string]any{}}
		if b.Event != nil {
			ev.Name, _ = resolveString(*b.Event, vals)
		}
		tr.Event = ev.Name
		if !handles(m, ev.Name) {
			label = "other"
		} else {
			label = ev.Name
		}
		if b.IdempotencyKey != nil {
			ev.IdempotencyKey, _ = resolveString(*b.IdempotencyKey, vals)
		}
		for _, r := range b.Attributes {
			if v, ok := resolveTyped(r, vals); ok {
				ev.Attributes[r.TargetField] = v
				tr.EventAttributes = append(tr.EventAttributes, r.TargetField)
			}
		}
		sort.Strings(tr.EventAttributes)
		res, _, err = e.stateService.Send(m, scope, key, ev)
	}
	if err != nil {
		logging.Logger("proxy.statemachine").Error("State machine store failed",
			"event", "state_machine_store_failed",
			"machine_id", m.ID, "binding_id", b.ID, "error", err)
	}
	return finish(res, label)
}

// handles reports whether some transition of m takes event name, by name or
// through "*". It keeps metric labels to names the machine knows.
func handles(m *models.StateMachine, name string) bool {
	if name == "" {
		return false
	}
	for _, t := range m.Transitions {
		if t.Event == name {
			return true
		}
	}
	return false
}

// resolveString resolves a value rule to a string. Numbers and booleans from
// a JSON body render as JSON does.
func resolveString(r models.FieldMappingRule, vals *requestValues) (string, bool) {
	v, ok := resolveTyped(r, vals)
	if !ok {
		return "", false
	}
	switch x := v.(type) {
	case string:
		return x, true
	case nil:
		return "", true
	}
	return statemachine.Format(v), true
}

// resolveTyped resolves a value rule. Path, query and header values are
// strings; body, session, store and step outputs keep their JSON type. A
// missing value uses the rule's default, when it has one.
func resolveTyped(r models.FieldMappingRule, vals *requestValues) (any, bool) {
	v, ok := lookup(r, vals)
	if !ok && r.DefaultValue != nil {
		return *r.DefaultValue, true
	}
	return v, ok
}

func lookup(r models.FieldMappingRule, vals *requestValues) (any, bool) {
	key := r.SourceKey
	switch r.SourceType {
	case "literal":
		return key, true
	case "path":
		v, ok := vals.pathParams[key]
		return v, ok
	case "query":
		if vs := vals.query[key]; len(vs) > 0 {
			return vs[0], true
		}
	case "header":
		for name, vs := range vals.headers {
			if strings.EqualFold(name, key) && len(vs) > 0 {
				return vs[0], true
			}
		}
	case "body":
		if vals.body == "" {
			return nil, false
		}
		if key == "" {
			return vals.body, true
		}
		return gjsonValue(gjson.Get(vals.body, key))
	case "session":
		if vals.session != nil {
			return vals.session.Get(key)
		}
	case "store":
		// The global store is not available to bindings yet.
	case "script":
		if vals.reqData != nil {
			return jsonPath(vals.reqData.ScriptOutput, key)
		}
	case "collection":
		if vals.reqData != nil {
			return jsonPath(vals.reqData.CollectionOutput, key)
		}
	case "validation":
		if vals.reqData == nil {
			return nil, false
		}
		name, field, ok := strings.Cut(key, ".")
		if !ok {
			return nil, false
		}
		res, ok := vals.reqData.ValidationOutput[name]
		if !ok || res == nil {
			return nil, false
		}
		if field == "status" || field == "_status" {
			return res.Status, true
		}
		v, ok := res.Properties[field]
		return v, ok
	}
	return nil, false
}

// jsonPath reads a dot path from step output, as conditions do.
func jsonPath(out map[string]any, key string) (any, bool) {
	if len(out) == 0 {
		return nil, false
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, false
	}
	return gjsonValue(gjson.GetBytes(b, key))
}

// gjsonValue turns a gjson result into a value. Objects and arrays are
// returned as they are; the engine refuses them as attributes.
func gjsonValue(res gjson.Result) (any, bool) {
	if !res.Exists() {
		return nil, false
	}
	switch res.Type {
	case gjson.Null:
		return nil, true
	case gjson.False:
		return false, true
	case gjson.True:
		return true, true
	case gjson.Number:
		return res.Float(), true
	case gjson.String:
		return res.String(), true
	}
	return res.Value(), true
}

type machineRunKey struct{}

func withMachineRun(ctx context.Context, run *machineRun) context.Context {
	return context.WithValue(ctx, machineRunKey{}, run)
}

// machineRunFrom returns the request's state machine results, or nil.
func machineRunFrom(ctx context.Context) *machineRun {
	run, _ := ctx.Value(machineRunKey{}).(*machineRun)
	return run
}

// outputs returns the results for templates; nil for a nil run.
func (r *machineRun) outputs() map[string]any {
	if r == nil {
		return nil
	}
	return r.output
}
