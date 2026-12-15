package statemachine

import (
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
)

func TestScriptMachines(t *testing.T) {
	svc, backend, _ := newTestService(t, ServiceOptions{})
	order := ready(t, orderMachine())
	off := ready(t, orderMachine())
	off.ID, off.Name, off.Enabled = "sm2", "off", false
	shared := ready(t, orderMachine())
	shared.ID, shared.Name, shared.Visibility = "sm3", "shared", models.StateMachineGlobal
	byName := map[string]*models.StateMachine{"order": order, "off": off, "shared": shared}

	session := ""
	var observed []string
	sm := &ScriptMachines{
		Service: svc,
		Lookup:  func(name string) (*models.StateMachine, bool) { m, ok := byName[name]; return m, ok },
		Session: func() string { return session },
		Observe: func(m *models.StateMachine, label string, res Result) {
			observed = append(observed, m.Name+":"+label+":"+res.Status)
		},
	}
	status := func(r map[string]any) string { return r["_status"].(string) + "/" + r["reason"].(string) }

	// A session machine needs a session; the script may create one as it runs.
	if got := status(sm.Send("order", "o-1", "pay", map[string]any{"amount": 5}, "")); got != "error/no_session" {
		t.Fatalf("send without a session: %s", got)
	}
	session = "s1"
	r := sm.Send("order", "o-1", "pay", map[string]any{"amount": 5}, "")
	if r["_status"] != "applied" || r["state"] != "paid" || r["created"] != true {
		t.Fatalf("send: %v", r)
	}
	if _, ok, _ := backend.Get(order.ID, models.SessionStateScope("s1"), "o-1"); !ok {
		t.Fatal("the instance was not stored in the session's scope")
	}
	g := sm.Get("order", "o-1")
	if g["_status"] != "found" || g["state"] != "paid" || g["attributes"].(map[string]any)["amount"] != float64(5) {
		t.Fatalf("get: %v", g)
	}
	if got := status(sm.Send("order", "o-1", "bogus", nil, "")); got != "rejected/no_transition" {
		t.Fatalf("unknown event: %s", got)
	}

	// A global machine needs no session.
	session = ""
	if got := sm.Send("shared", "g-1", "pay", map[string]any{"amount": 1}, "k")["_status"]; got != "applied" {
		t.Fatalf("global send: %v", got)
	}

	// Machines that cannot be used.
	if got := status(sm.Get("missing", "x")); got != "error/not_found" {
		t.Fatalf("unknown machine: %s", got)
	}
	if got := status(sm.Send("off", "x", "pay", nil, "")); got != "skipped/disabled" {
		t.Fatalf("disabled machine: %s", got)
	}

	want := "order:pay:applied order:query:found order:other:rejected shared:pay:applied"
	if got := strings.Join(observed, " "); got != want {
		t.Fatalf("observed %q, want %q", got, want)
	}
}
