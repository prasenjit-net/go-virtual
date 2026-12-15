package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/statemachine"
	"github.com/prasenjit/go-virtual/internal/store"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

const sessionHeader = "X-Session"

type smFixture struct {
	engine  *Engine
	st      *catalogtest.Store
	traces  *tracing.Service
	states  *store.MemoryStateBackend
	payOp   string
	getOp   string
	shipOp  string
	machine *models.StateMachine
}

// newSMFixture serves spec "shop" with an order machine and these bindings:
// POST /orders/{id}/pay sends "pay" with the body's amount, and GET
// /orders/{id} queries the order.
func newSMFixture(t *testing.T) *smFixture {
	t.Helper()
	f := &smFixture{st: catalogtest.NewStore(t), traces: tracing.NewService(100), states: store.NewMemoryStateBackend()}
	f.engine = NewEngine(f.st.Catalog(), stats.NewCollector(), f.traces)
	t.Cleanup(f.engine.Close)
	f.engine.SetStateService(statemachine.NewService(f.states, statemachine.ServiceOptions{}))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f.engine.SetSessionManager(store.NewSessionManager(ctx, nil, config.SessionConfig{
		HeaderName: sessionHeader, InactivityTimeout: time.Hour, MaxSessions: 100,
	}), sessionHeader)

	catalogtest.AddSpec(t, f.st, &models.Spec{ID: "shop", Name: "Shop", BasePath: "/shop", Enabled: true, Tracing: true},
		&models.Operation{Method: "POST", Path: "/orders/{id}/pay"},
		&models.Operation{Method: "GET", Path: "/orders/{id}"},
		&models.Operation{Method: "POST", Path: "/orders/{id}/ship"},
	)
	f.payOp = catalogtest.OpID("shop", "POST", "/orders/{id}/pay")
	f.getOp = catalogtest.OpID("shop", "GET", "/orders/{id}")
	f.shipOp = catalogtest.OpID("shop", "POST", "/orders/{id}/ship")

	f.machine = &models.StateMachine{
		ID: "sm-order", SpecID: "shop", Name: "order", Enabled: true,
		Visibility: models.StateMachineGlobal, InitialState: "created",
		States:     []models.MachineState{{Name: "created"}, {Name: "paid"}, {Name: "shipped", Final: true}},
		Attributes: []models.MachineAttribute{{Name: "amount", Type: models.AttrNumber}},
		Transitions: []models.MachineTransition{
			{ID: "pay", Event: "pay", From: []string{"created"}, To: "paid",
				Store: []models.StoreRule{{Op: models.StoreSet, Attribute: "amount", From: models.StoreFromEvent, Key: "amount"}}},
			{ID: "ship", Event: "ship", From: []string{"paid"}, To: "shipped"},
		},
	}
	f.insert(t,
		f.machine,
		&models.StateMachineBinding{ID: "b-pay", OperationID: f.payOp, MachineID: "sm-order", OutputKey: "order", Enabled: true,
			Mode:        models.BindingModeEvent,
			Event:       &models.FieldMappingRule{SourceType: "literal", SourceKey: "pay"},
			InstanceKey: models.FieldMappingRule{SourceType: "path", SourceKey: "id"},
			Attributes:  []models.FieldMappingRule{{TargetField: "amount", SourceType: "body", SourceKey: "amount"}}},
		&models.StateMachineBinding{ID: "b-get", OperationID: f.getOp, MachineID: "sm-order", OutputKey: "order", Enabled: true,
			Mode: models.BindingModeQuery, InstanceKey: models.FieldMappingRule{SourceType: "path", SourceKey: "id"}},
		&models.ResponseConfig{ID: "pay-409", OperationID: f.payOp, StatusCode: 409, Priority: 0, Enabled: true,
			Conditions: []models.Condition{{Source: models.SourceState, Key: "order._status", Operator: "eq", Value: "rejected"}},
			Body:       `order is {{.State.order.state}}`},
		&models.ResponseConfig{ID: "pay-200", OperationID: f.payOp, StatusCode: 200, Priority: 1, Enabled: true,
			Body: `{{.State.order.state}} {{.State.order.attributes.amount}} v{{.State.order.version}}`},
		&models.ResponseConfig{ID: "get-200", OperationID: f.getOp, StatusCode: 200, Enabled: true,
			Body: `{{.State.order._status}}:{{.State.order.state}}`},
	)
	return f
}

func (f *smFixture) insert(t *testing.T, es ...models.Entity) {
	t.Helper()
	if err := f.st.Insert(es...); err != nil {
		t.Fatal(err)
	}
}

func (f *smFixture) do(method, path, body string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	f.engine.ServeHTTP(w, r)
	return w
}

func expect(t *testing.T, w *httptest.ResponseRecorder, code int, body string) {
	t.Helper()
	if w.Code != code || w.Body.String() != body {
		t.Fatalf("got %d %q, want %d %q", w.Code, w.Body.String(), code, body)
	}
}

func TestStateMachineEventAndQueryBindings(t *testing.T) {
	f := newSMFixture(t)

	expect(t, f.do("GET", "/shop/orders/o-1", ""), 200, "not_found:")
	expect(t, f.do("POST", "/shop/orders/o-1/pay", `{"amount": 42}`), 200, "paid 42 v1")
	// The second pay is rejected: a condition on source "state" picks the 409.
	expect(t, f.do("POST", "/shop/orders/o-1/pay", `{"amount": 1}`), 409, "order is paid")
	expect(t, f.do("GET", "/shop/orders/o-1", ""), 200, "found:paid")
	// Another key is another instance.
	expect(t, f.do("POST", "/shop/orders/o-2/pay", `{"amount": "7"}`), 200, "paid 7 v1")

	// The trace has one entry per binding, without attribute values.
	traces := f.traces.GetTraces(&models.TraceFilter{})
	var found bool
	for _, tr := range traces {
		for _, s := range tr.StateMachines {
			if s.BindingID == "b-pay" && s.InstanceKey == "o-2" {
				found = true
				if s.Status != "applied" || s.Scope != "operation" || s.InstanceScope != "global" || s.Event != "pay" ||
					s.PreviousState != "created" || s.State != "paid" || s.Transition != "pay" || !s.Created ||
					len(s.EventAttributes) != 1 || s.EventAttributes[0] != "amount" || len(s.Candidates) != 1 || s.MachineName != "order" {
					t.Errorf("trace = %+v", s)
				}
			}
		}
	}
	if !found {
		t.Fatal("no trace entry for the binding")
	}
}

func TestStateMachineResponseBinding(t *testing.T) {
	f := newSMFixture(t)
	f.insert(t,
		&models.ResponseConfig{ID: "ship-404", OperationID: f.shipOp, StatusCode: 404, Priority: 0, Enabled: true,
			Conditions: []models.Condition{{Source: models.SourceHeader, Key: "X-Missing", Operator: "eq", Value: "yes"}},
			Body:       `missing {{.State.ship._status}}`},
		&models.ResponseConfig{ID: "ship-202", OperationID: f.shipOp, StatusCode: 202, Priority: 1, Enabled: true,
			Body: `{{.State.ship._status}} {{.State.ship.state}}`},
	)
	for _, resp := range []string{"ship-404", "ship-202"} {
		f.insert(t, &models.StateMachineBinding{ID: "b-" + resp, ResponseConfigID: resp, MachineID: "sm-order", OutputKey: "ship", Enabled: true,
			Mode:        models.BindingModeEvent,
			Event:       &models.FieldMappingRule{SourceType: "literal", SourceKey: "ship"},
			InstanceKey: models.FieldMappingRule{SourceType: "path", SourceKey: "id"}})
	}
	f.do("POST", "/shop/orders/o-1/pay", `{"amount": 1}`)

	// The 404 is chosen: only its binding runs, and it ships the order.
	expect(t, f.do("POST", "/shop/orders/o-1/ship", "", "X-Missing", "yes"), 404, "missing applied")
	expect(t, f.do("GET", "/shop/orders/o-1", ""), 200, "found:shipped")
	// Shipped is final: the 202's binding is rejected.
	expect(t, f.do("POST", "/shop/orders/o-1/ship", ""), 202, "rejected shipped")
}

func TestStateMachineSessionsAndConditions(t *testing.T) {
	f := newSMFixture(t)
	m, _ := f.st.Catalog().CopyView().StateMachine("sm-order")
	m.Visibility = models.StateMachineSession
	updateEntity(t, f, m)

	// Without a session there is no instance to talk to.
	expect(t, f.do("GET", "/shop/orders/o-1", ""), 200, "error:")
	// Each session has its own instance.
	expect(t, f.do("POST", "/shop/orders/o-1/pay", `{"amount": 5}`, sessionHeader, "s-a"), 200, "paid 5 v1")
	expect(t, f.do("GET", "/shop/orders/o-1", "", sessionHeader, "s-a"), 200, "found:paid")
	expect(t, f.do("GET", "/shop/orders/o-1", "", sessionHeader, "s-b"), 200, "not_found:")
	if _, ok, _ := f.states.Get("sm-order", "session:s-a", "o-1"); !ok {
		t.Fatal("instance not stored under the session scope")
	}

	// A when condition skips the binding.
	b, _ := f.st.Catalog().CopyView().StateMachineBinding("b-pay")
	b.When = &models.ConditionNode{Condition: &models.Condition{Source: models.SourceHeader, Key: "X-Go", Operator: "eq", Value: "yes"}}
	updateEntity(t, f, b)
	expect(t, f.do("POST", "/shop/orders/o-9/pay", `{"amount": 5}`, sessionHeader, "s-a"), 200, " <no value> v0")
	expect(t, f.do("GET", "/shop/orders/o-9", "", sessionHeader, "s-a"), 200, "not_found:")
	expect(t, f.do("POST", "/shop/orders/o-9/pay", `{"amount": 5}`, sessionHeader, "s-a", "X-Go", "yes"), 200, "paid 5 v1")

	// A disabled machine is skipped.
	m, _ = f.st.Catalog().CopyView().StateMachine("sm-order")
	m.Enabled = false
	updateEntity(t, f, m)
	expect(t, f.do("GET", "/shop/orders/o-9", "", sessionHeader, "s-a"), 200, "skipped:")
}

func updateEntity(t *testing.T, f *smFixture, e models.Entity) {
	t.Helper()
	if err := f.st.Catalog().Update(context.Background(), func(tx *catalog.Tx) error { return tx.Put(e) }); err != nil {
		t.Fatal(err)
	}
}

func TestStateMachineBindingsWithoutService(t *testing.T) {
	f := newSMFixture(t)
	f.engine.SetStateService(nil)
	// Nothing runs, and nothing is stored.
	if w := f.do("POST", "/shop/orders/o-1/pay", `{"amount": 1}`); w.Code != http.StatusOK {
		t.Fatalf("pay without a service: %d", w.Code)
	}
	if n, _ := f.states.CountByState("sm-order", ""); len(n) != 0 {
		t.Fatalf("instances stored without a service: %v", n)
	}
}

// A script uses the spec's machines through the state_machine module, in
// the request's scope, with the same instances as bindings.
func TestStateMachineFromScript(t *testing.T) {
	f := newSMFixture(t)
	f.insert(t,
		&models.Script{ID: "s-ship", Name: "ship", Enabled: true, Source: `
def run(req):
    r = state_machine.send("order", key=req.path("id", ""), event="ship")
    o = state_machine.get("order", key=req.path("id", ""))
    missing = state_machine.get("nope", key="x")
    return {"status": r["_status"], "reason": r["reason"], "state": o["state"], "missing": missing["reason"]}
`},
		&models.ScriptBinding{ID: "sb-ship", OperationID: f.shipOp, ScriptID: "s-ship", OutputKey: "ship", Enabled: true},
		&models.ResponseConfig{ID: "ship-200", OperationID: f.shipOp, StatusCode: 200, Enabled: true,
			Body: `{{.Script.ship.status}}/{{.Script.ship.reason}} {{.Script.ship.state}} {{.Script.ship.missing}}`},
	)

	// No instance yet: ship is not a transition from the initial state.
	expect(t, f.do("POST", "/shop/orders/o-1/ship", ""), 200, "rejected/no_transition  not_found")
	expect(t, f.do("POST", "/shop/orders/o-1/pay", `{"amount": 3}`), 200, "paid 3 v1")
	expect(t, f.do("POST", "/shop/orders/o-1/ship", ""), 200, "applied/ shipped not_found")
	// The binding reads what the script did.
	expect(t, f.do("GET", "/shop/orders/o-1", ""), 200, "found:shipped")
}
