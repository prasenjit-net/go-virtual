package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/statemachine"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/store"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

type smAPI struct {
	t      *testing.T
	h      http.Handler
	st     *catalogtest.Store
	states *store.MemoryStateBackend
	opID   string
}

func newSMAPI(t *testing.T) *smAPI {
	t.Helper()
	st := catalogtest.NewStore(t)
	collector := stats.NewCollector()
	tracingSvc := tracing.NewService(10)
	engine := proxy.NewEngine(st.Catalog(), collector, tracingSvc)
	t.Cleanup(engine.Close)
	states := store.NewMemoryStateBackend()
	r := NewRouter(RouterConfig{
		Catalog: st.Catalog(), StatsCollector: collector, TracingService: tracingSvc, ProxyEngine: engine,
		StateService: statemachine.NewService(states, statemachine.ServiceOptions{}),
	})
	catalogtest.AddSpec(t, st, &models.Spec{ID: "shop", Name: "Shop", BasePath: "/shop", Enabled: true},
		&models.Operation{Method: "POST", Path: "/orders/{id}"})
	return &smAPI{t: t, h: r.Handler(), st: st, states: states, opID: catalogtest.OpID("shop", "POST", "/orders/{id}")}
}

// call sends a request and decodes a JSON answer into out, if given.
func (a *smAPI) call(method, path string, body any, out any, headers ...string) *httptest.ResponseRecorder {
	a.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if s, ok := body.(string); ok {
			buf.WriteString(s)
		} else if err := json.NewEncoder(&buf).Encode(body); err != nil {
			a.t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "/_api"+path, &buf)
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	a.h.ServeHTTP(w, req)
	if out != nil && w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			a.t.Fatalf("%s %s: %v: %s", method, path, err, w.Body.String())
		}
	}
	return w
}

func (a *smAPI) want(w *httptest.ResponseRecorder, code int) {
	a.t.Helper()
	if w.Code != code {
		a.t.Fatalf("status %d, want %d: %s", w.Code, code, w.Body.String())
	}
}

const orderDraft = `{
  "name": "order", "visibility": "global", "initialState": "created",
  "states": [{"name": "created"}, {"name": "paid"}, {"name": "done", "final": true}],
  "attributes": [{"name": "amount", "type": "number"}],
  "transitions": [
    {"event": "pay", "from": ["created"], "to": "paid",
     "guard": {"condition": {"source": "event", "key": "amount", "operator": "gt", "value": "0"}},
     "store": [{"op": "set", "attribute": "amount", "from": "event", "key": "amount"}]},
    {"event": "finish", "from": ["paid"], "to": "done"}
  ]
}`

func TestStateMachineCRUD(t *testing.T) {
	a := newSMAPI(t)

	var m models.StateMachine
	w := a.call("POST", "/specs/shop/state-machines", orderDraft, &m)
	a.want(w, http.StatusCreated)
	if m.ID == "" || m.SpecID != "shop" || !m.Enabled || m.Rev != 1 || m.Transitions[0].ID != "t1" || w.Header().Get("ETag") != `"1"` {
		t.Fatalf("created = %+v (etag %s)", m, w.Header().Get("ETag"))
	}
	a.want(a.call("POST", "/specs/nope/state-machines", orderDraft, nil), http.StatusNotFound)

	// Lint errors come back as a list.
	var bad struct {
		Error    string                 `json:"error"`
		Problems []statemachine.Problem `json:"problems"`
	}
	a.want(a.call("POST", "/specs/shop/state-machines", `{"name": "x", "states": [], "initialState": "a"}`, &bad), http.StatusBadRequest)
	if len(bad.Problems) == 0 || bad.Problems[0].Code != "no_states" {
		t.Fatalf("problems = %+v", bad.Problems)
	}
	// A duplicate name is refused by the catalog.
	a.want(a.call("POST", "/specs/shop/state-machines", orderDraft, nil), http.StatusBadRequest)

	var list []models.StateMachine
	a.want(a.call("GET", "/specs/shop/state-machines", nil, &list), http.StatusOK)
	if len(list) != 1 {
		t.Fatalf("list = %d", len(list))
	}

	// Update with a stale revision is a 409; with the current one it works.
	m.Description = "orders"
	a.want(a.call("PUT", "/state-machines/"+m.ID, m, nil, "If-Match", `"7"`), http.StatusConflict)
	var updated models.StateMachine
	a.want(a.call("PUT", "/state-machines/"+m.ID, m, &updated, "If-Match", `"1"`), http.StatusOK)
	if updated.Description != "orders" || updated.Rev != 2 || !updated.Enabled || updated.SpecID != "shop" {
		t.Fatalf("updated = %+v", updated)
	}
	// Leaving enabled out keeps it.
	a.want(a.call("PUT", "/state-machines/"+m.ID, `{"name":"order","initialState":"created","states":[{"name":"created"}]}`, &updated), http.StatusOK)
	if !updated.Enabled {
		t.Fatal("enabled lost on update")
	}

	var got models.StateMachine
	a.want(a.call("GET", "/state-machines/"+m.ID, nil, &got), http.StatusOK)
	a.want(a.call("GET", "/state-machines/nope", nil, nil), http.StatusNotFound)

	// Delete takes the bindings with it.
	var b models.StateMachineBinding
	a.want(a.call("POST", "/operations/"+a.opID+"/state-machine-bindings", map[string]any{
		"machineId": m.ID, "outputKey": "order", "mode": "query",
		"instanceKey": map[string]any{"sourceType": "path", "sourceKey": "id"},
	}, &b), http.StatusCreated)
	var mb []models.StateMachineBinding
	a.want(a.call("GET", "/state-machines/"+m.ID+"/bindings", nil, &mb), http.StatusOK)
	if len(mb) != 1 {
		t.Fatalf("machine bindings = %d", len(mb))
	}
	a.want(a.call("DELETE", "/state-machines/"+m.ID+"?rev=1", nil, nil), http.StatusConflict)
	a.want(a.call("DELETE", "/state-machines/"+m.ID, nil, nil), http.StatusNoContent)
	a.want(a.call("GET", "/state-machine-bindings/"+b.ID, nil, nil), http.StatusNotFound)
}

func TestStateMachineLintAndSimulate(t *testing.T) {
	a := newSMAPI(t)

	var lint struct {
		Valid    bool                   `json:"valid"`
		Problems []statemachine.Problem `json:"problems"`
		Machine  models.StateMachine    `json:"machine"`
	}
	a.want(a.call("POST", "/state-machines/lint", orderDraft, &lint), http.StatusOK)
	if !lint.Valid || len(lint.Problems) != 0 || lint.Machine.Transitions[1].ID != "t2" {
		t.Fatalf("lint = %+v", lint)
	}
	a.want(a.call("POST", "/state-machines/lint", `{"name":"x","initialState":"a","states":[{"name":"a"},{"name":"b"}]}`, &lint), http.StatusOK)
	if !lint.Valid || len(lint.Problems) == 0 || lint.Problems[0].Code != "unreachable_state" {
		t.Fatalf("warnings = %+v", lint)
	}

	var draft map[string]any
	if err := json.Unmarshal([]byte(orderDraft), &draft); err != nil {
		t.Fatal(err)
	}
	var sim struct {
		Steps []struct {
			Event    string         `json:"event"`
			Result   map[string]any `json:"result"`
			Instance *instanceView  `json:"instance"`
		} `json:"steps"`
	}
	a.want(a.call("POST", "/state-machines/simulate", map[string]any{
		"machine": draft,
		"events": []map[string]any{
			{"event": "pay", "attributes": map[string]any{"amount": 0}},
			{"event": "pay", "attributes": map[string]any{"amount": 9}},
			{"event": "finish"},
		},
	}, &sim), http.StatusOK)
	if len(sim.Steps) != 3 {
		t.Fatalf("steps = %+v", sim.Steps)
	}
	if r := sim.Steps[0].Result; r["_status"] != "rejected" || r["reason"] != "no_transition" || sim.Steps[0].Instance != nil {
		t.Errorf("step 0 = %+v", sim.Steps[0])
	}
	if s := sim.Steps[2]; s.Result["state"] != "done" || s.Instance.Attributes["amount"] != 9.0 || s.Instance.Version != 2 {
		t.Errorf("step 2 = %+v %+v", s.Result, s.Instance)
	}

	// From a given start; a bad start is a 400.
	a.want(a.call("POST", "/state-machines/simulate", map[string]any{
		"machine": draft, "start": map[string]any{"state": "paid", "attributes": map[string]any{"amount": "4"}},
		"events": []map[string]any{{"event": "finish"}},
	}, &sim), http.StatusOK)
	if s := sim.Steps[0]; s.Result["previousState"] != "paid" || s.Instance.Attributes["amount"] != 4.0 {
		t.Errorf("from start = %+v", s)
	}
	a.want(a.call("POST", "/state-machines/simulate", map[string]any{
		"machine": draft, "start": map[string]any{"state": "nowhere"},
	}, nil), http.StatusBadRequest)
	a.want(a.call("POST", "/state-machines/simulate", map[string]any{"events": []any{}}, nil), http.StatusBadRequest)
	a.want(a.call("POST", "/state-machines/simulate", map[string]any{"machineId": "nope"}, nil), http.StatusNotFound)
}

func TestStateMachineBindingRoutes(t *testing.T) {
	a := newSMAPI(t)
	var m models.StateMachine
	a.want(a.call("POST", "/specs/shop/state-machines", orderDraft, &m), http.StatusCreated)
	if err := a.st.CreateResponseConfig(&models.ResponseConfig{ID: "r1", OperationID: a.opID, StatusCode: 200, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	binding := map[string]any{
		"machineId": m.ID, "outputKey": "order",
		"event":       map[string]any{"sourceType": "literal", "sourceKey": "pay"},
		"instanceKey": map[string]any{"sourceType": "path", "sourceKey": "id"},
	}
	var spec, op, resp models.StateMachineBinding
	a.want(a.call("POST", "/specs/shop/state-machine-bindings", map[string]any{
		"machineId": m.ID, "outputKey": "spec_wide", "mode": "query",
		"instanceKey": map[string]any{"sourceType": "literal", "sourceKey": "default"},
	}, &spec), http.StatusCreated)
	a.want(a.call("POST", "/operations/"+a.opID+"/state-machine-bindings", binding, &op), http.StatusCreated)
	if op.Mode != "event" || !op.Enabled || op.OperationID != a.opID {
		t.Fatalf("op binding = %+v", op)
	}
	// The same output key on the operation's response collides.
	a.want(a.call("POST", "/operations/"+a.opID+"/responses/r1/state-machine-bindings", binding, nil), http.StatusBadRequest)
	binding["outputKey"] = "after"
	binding["enabled"] = false
	a.want(a.call("POST", "/operations/"+a.opID+"/responses/r1/state-machine-bindings", binding, &resp), http.StatusCreated)
	if resp.Enabled || resp.ResponseConfigID != "r1" {
		t.Fatalf("response binding = %+v", resp)
	}
	a.want(a.call("POST", "/operations/nope/state-machine-bindings", binding, nil), http.StatusNotFound)

	for path, want := range map[string]string{
		"/specs/shop/state-machine-bindings":                             spec.ID,
		"/operations/" + a.opID + "/state-machine-bindings":              op.ID,
		"/operations/" + a.opID + "/responses/r1/state-machine-bindings": resp.ID,
	} {
		var list []models.StateMachineBinding
		a.want(a.call("GET", path, nil, &list), http.StatusOK)
		if len(list) != 1 || list[0].ID != want {
			t.Errorf("%s = %+v", path, list)
		}
	}

	var got models.StateMachineBinding
	a.want(a.call("GET", "/state-machine-bindings/"+op.ID, nil, &got), http.StatusOK)
	got.Name = "pay"
	a.want(a.call("PUT", "/state-machine-bindings/"+op.ID, got, &got), http.StatusOK)
	if got.Name != "pay" || got.Rev != 2 || got.OperationID != a.opID {
		t.Fatalf("updated = %+v", got)
	}
	got.Rev = 1
	a.want(a.call("PUT", "/state-machine-bindings/"+op.ID, got, nil), http.StatusConflict)
	a.want(a.call("DELETE", "/state-machine-bindings/"+op.ID, nil, nil), http.StatusNoContent)
	a.want(a.call("DELETE", "/state-machine-bindings/"+op.ID, nil, nil), http.StatusNotFound)
}

func TestStateInstanceRoutes(t *testing.T) {
	a := newSMAPI(t)
	var m models.StateMachine
	a.want(a.call("POST", "/specs/shop/state-machines", orderDraft, &m), http.StatusCreated)
	root := "/state-machines/" + m.ID
	byName := "/specs/shop/state-machines/ORDER"

	var res map[string]any
	a.want(a.call("POST", root+"/instances/o-1/events", map[string]any{"event": "pay", "attributes": map[string]any{"amount": 3}}, &res), http.StatusOK)
	if res["_status"] != "applied" || res["state"] != "paid" || res["created"] != true {
		t.Fatalf("event = %v", res)
	}
	a.want(a.call("POST", byName+"/instances/o-1/events", map[string]any{"event": "pay"}, &res), http.StatusUnprocessableEntity)
	if res["reason"] != "no_transition" || res["candidates"] == nil {
		t.Fatalf("rejection = %v", res)
	}
	a.want(a.call("POST", root+"/instances/o-1/events", map[string]any{"event": "pay"}, nil, "X-Ignored", ""), http.StatusUnprocessableEntity)
	a.want(a.call("POST", root+"/instances/o-1/events?session=s1", map[string]any{"event": "pay"}, nil), http.StatusBadRequest)
	a.want(a.call("POST", "/specs/shop/state-machines/nope/instances/o-1/events", map[string]any{"event": "pay"}, nil), http.StatusNotFound)

	var inst instanceView
	w := a.call("GET", byName+"/instances/o-1", nil, &inst)
	a.want(w, http.StatusOK)
	if inst.State != "paid" || inst.Attributes["amount"] != 3.0 || inst.Version != 1 || len(inst.History) != 1 || w.Header().Get("ETag") != `"1"` {
		t.Fatalf("instance = %+v", inst)
	}
	a.want(a.call("GET", root+"/instances/o-9", nil, nil), http.StatusNotFound)

	// PUT sets state and attributes; If-Match is the instance version.
	a.want(a.call("PUT", root+"/instances/o-1", map[string]any{"state": "created"}, nil, "If-Match", `"5"`), http.StatusConflict)
	a.want(a.call("PUT", root+"/instances/o-1", map[string]any{"state": "created", "attributes": map[string]any{"amount": "8"}}, &inst, "If-Match", `"1"`), http.StatusOK)
	if inst.State != "created" || inst.Attributes["amount"] != 8.0 || inst.Version != 2 {
		t.Fatalf("put = %+v", inst)
	}
	a.want(a.call("PUT", root+"/instances/o-1", map[string]any{"state": "gone"}, nil), http.StatusBadRequest)
	a.want(a.call("PUT", root+"/instances/o-1", map[string]any{"state": "paid", "attributes": map[string]any{"x": 1}}, nil), http.StatusBadRequest)
	a.want(a.call("PUT", root+"/instances/o-2", map[string]any{"state": "paid"}, &inst), http.StatusOK)

	var listed struct {
		Instances  []instanceView `json:"instances"`
		NextCursor string         `json:"nextCursor"`
	}
	a.want(a.call("GET", root+"/instances?limit=1", nil, &listed), http.StatusOK)
	if len(listed.Instances) != 1 || listed.NextCursor == "" || listed.Instances[0].Key != "o-1" {
		t.Fatalf("page 1 = %+v", listed)
	}
	a.want(a.call("GET", root+"/instances?limit=1&cursor="+listed.NextCursor, nil, &listed), http.StatusOK)
	if len(listed.Instances) != 1 || listed.Instances[0].Key != "o-2" || listed.NextCursor != "" {
		t.Fatalf("page 2 = %+v", listed)
	}
	a.want(a.call("GET", root+"/instances?state=paid", nil, &listed), http.StatusOK)
	if len(listed.Instances) != 1 {
		t.Fatalf("by state = %+v", listed)
	}
	a.want(a.call("GET", root+"/instances?cursor=zzz", nil, nil), http.StatusBadRequest)
	a.want(a.call("GET", root+"/instances?limit=0", nil, nil), http.StatusBadRequest)

	var sum struct {
		Counts map[string]int `json:"counts"`
		Total  int            `json:"total"`
	}
	a.want(a.call("GET", byName+"/summary", nil, &sum), http.StatusOK)
	if sum.Total != 2 || sum.Counts["paid"] != 1 || sum.Counts["created"] != 1 {
		t.Fatalf("summary = %+v", sum)
	}

	a.want(a.call("DELETE", root+"/instances/o-2", nil, nil), http.StatusNoContent)
	var del struct{ Deleted int }
	a.want(a.call("DELETE", root+"/instances", nil, &del), http.StatusOK)
	if del.Deleted != 1 {
		t.Fatalf("deleted = %d", del.Deleted)
	}

	// A disabled machine refuses events but still reads.
	m.Enabled = false
	a.want(a.call("PUT", root, m, nil), http.StatusOK)
	a.want(a.call("POST", root+"/instances/o-1/events", map[string]any{"event": "pay"}, nil), http.StatusConflict)
	a.want(a.call("GET", root+"/summary", nil, nil), http.StatusOK)
}

func TestStateInstanceSessions(t *testing.T) {
	a := newSMAPI(t)
	var m models.StateMachine
	draft := `{"name":"cart","initialState":"open","states":[{"name":"open"}],
	  "transitions":[{"event":"touch","from":["open"],"to":"open"}]}`
	a.want(a.call("POST", "/specs/shop/state-machines", draft, &m), http.StatusCreated)
	if m.Visibility != "session" {
		t.Fatalf("visibility = %s", m.Visibility)
	}
	root := "/state-machines/" + m.ID
	a.want(a.call("POST", root+"/instances/c/events", map[string]any{"event": "touch"}, nil), http.StatusBadRequest)
	a.want(a.call("POST", root+"/instances/c/events?session=s1", map[string]any{"event": "touch"}, nil), http.StatusOK)
	a.want(a.call("POST", root+"/instances/c/events?session=s2", map[string]any{"event": "touch"}, nil), http.StatusOK)

	var sum struct{ Total int }
	a.want(a.call("GET", root+"/summary", nil, &sum), http.StatusOK)
	if sum.Total != 2 {
		t.Fatalf("all sessions = %d", sum.Total)
	}
	a.want(a.call("GET", root+"/summary?session=s1", nil, &sum), http.StatusOK)
	if sum.Total != 1 {
		t.Fatalf("one session = %d", sum.Total)
	}
	a.want(a.call("GET", root+"/instances/c?session=s2", nil, nil), http.StatusOK)
	a.want(a.call("GET", root+"/instances/c", nil, nil), http.StatusBadRequest)
}

func TestStateInstancesWithoutService(t *testing.T) {
	h, st, r := setupTestHandler(t)
	catalogtest.AddSpec(t, st, &models.Spec{ID: "shop", Name: "Shop"})
	r.GET("/state-machines/:id/summary", h.StateInstanceSummary)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/state-machines/x/summary", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", w.Code)
	}
}
