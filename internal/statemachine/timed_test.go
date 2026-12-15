package statemachine

import (
	"strings"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
)

// jobMachine: queued --after 10s--> running --after 20s--> done, unless it
// is cancelled or fails first.
func jobMachine() *models.StateMachine {
	return &models.StateMachine{
		ID: "job", SpecID: "s", Name: "job", Enabled: true, Visibility: models.StateMachineGlobal,
		InitialState: "queued",
		States: []models.MachineState{
			{Name: "queued"}, {Name: "running"}, {Name: "done", Final: true}, {Name: "failed", Final: true},
		},
		Attributes: []models.MachineAttribute{{Name: "startedAt", Type: "string"}, {Name: "ticks", Type: "number", Default: 0}},
		Transitions: []models.MachineTransition{
			{ID: "create", Event: "create", From: []string{"queued"}, To: "queued"},
			{ID: "start", After: "10s", From: []string{"queued"}, To: "running",
				Store: []models.StoreRule{{Op: "set", Attribute: "startedAt", From: "meta", Key: "now"}}},
			{ID: "finish", After: "20s", From: []string{"running"}, To: "done"},
			{ID: "fail", Event: "fail", From: []string{"running"}, To: "failed"},
			{ID: "cancel", Event: "cancel", From: []string{"*"}, To: "failed"},
		},
	}
}

func lintCodes(m *models.StateMachine) string {
	Normalize(m)
	var codes []string
	for _, p := range Lint(m) {
		codes = append(codes, p.Severity+":"+p.Code+":"+p.Transition)
	}
	return strings.Join(codes, " ")
}

func TestLintTimedTransitions(t *testing.T) {
	if got := lintCodes(jobMachine()); got != "" {
		t.Fatalf("job machine: %s", got)
	}
	cases := []struct {
		name string
		edit func(m *models.StateMachine)
		want string
	}{
		{"bad duration", func(m *models.StateMachine) { m.Transitions[1].After = "soon" }, "error:invalid_after:start"},
		{"too short", func(m *models.StateMachine) { m.Transitions[1].After = "10ms" }, "error:invalid_after:start"},
		{"too long", func(m *models.StateMachine) { m.Transitions[1].After = "9000h" }, "error:invalid_after:start"},
		{"with an event", func(m *models.StateMachine) { m.Transitions[1].Event = "go" }, "error:timed_with_event:start"},
		{"neither", func(m *models.StateMachine) { m.Transitions[2].After = "" }, "error:no_event:finish"},
		{"store reads the event", func(m *models.StateMachine) {
			m.Transitions[1].Store = []models.StoreRule{{Op: "set", Attribute: "startedAt", From: "event", Key: "at"}}
		}, "error:invalid_store_rule:start"},
		{"guard reads the event", func(m *models.StateMachine) {
			m.Transitions[2].Guard = &models.ConditionNode{Condition: &models.Condition{Source: "event", Key: "x", Operator: "exists"}}
		}, "warning:timed_guard_reads_event:finish"},
		{"a longer timer is shadowed", func(m *models.StateMachine) {
			m.Transitions = append(m.Transitions, models.MachineTransition{ID: "late", After: "1m", From: []string{"queued"}, To: "failed"})
		}, "warning:shadowed_transition:late"},
		{"a shorter one listed later wins", func(m *models.StateMachine) {
			m.Transitions = append(m.Transitions, models.MachineTransition{ID: "early", After: "5s", From: []string{"queued"}, To: "failed"})
		}, "warning:shadowed_transition:start"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := jobMachine()
			tc.edit(m)
			if got := lintCodes(m); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAdvance(t *testing.T) {
	m := ready(t, jobMachine())
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	inst, res := Apply(m, nil, "j1", ev("create"), t0)
	if res.Status != StatusApplied || inst.EnteredAt() != t0 {
		t.Fatalf("create: %+v", res)
	}

	if got, steps := Advance(m, inst, t0.Add(9*time.Second)); got != inst || steps != nil {
		t.Fatal("nothing is due after 9s")
	}
	if got, _ := Advance(m, nil, t0.Add(time.Hour)); got != nil {
		t.Fatal("a missing instance stays missing")
	}

	// Read long after: both timers fire, each at the time it fell due.
	got, steps := Advance(m, inst, t0.Add(time.Hour))
	if got.State != "done" || len(steps) != 2 || got.Version != inst.Version+2 || got.EventCount != inst.EventCount {
		t.Fatalf("after an hour: state %s, %d steps, version %d", got.State, len(steps), got.Version)
	}
	if !steps[0].At.Equal(t0.Add(10*time.Second)) || !steps[1].At.Equal(t0.Add(30*time.Second)) || !got.EnteredAt().Equal(t0.Add(30*time.Second)) {
		t.Fatalf("times: %+v, entered %v", steps, got.EnteredAt())
	}
	if got.Attributes["startedAt"] != t0.Add(10*time.Second).Format(time.RFC3339Nano) && got.Attributes["startedAt"] != t0.Add(10*time.Second).Format(time.RFC3339) {
		t.Fatalf("meta now is the time the timer fell due: %v", got.Attributes["startedAt"])
	}
	h := got.History[len(got.History)-1]
	if h.Transition != "finish" || h.From != "running" || h.To != "done" || h.Event != "" {
		t.Fatalf("history: %+v", h)
	}
	if inst.State != "queued" {
		t.Fatal("Advance changed its input")
	}

	// Between the two: only the first.
	mid, steps := Advance(m, inst, t0.Add(15*time.Second))
	if mid.State != "running" || len(steps) != 1 {
		t.Fatalf("after 15s: %s", mid.State)
	}
	// An event resets the clock: entering running again at 25s means done
	// is due at 45s, not 30s.
	m.Transitions = append(m.Transitions, models.MachineTransition{ID: "ping", Event: "ping", From: []string{"running"}, To: "running"})
	pinged, res := Apply(m, mid, "j1", ev("ping"), t0.Add(25*time.Second))
	if res.Status != StatusApplied {
		t.Fatalf("ping: %+v", res)
	}
	if got, _ := Advance(m, pinged, t0.Add(40*time.Second)); got.State != "running" {
		t.Fatal("the ping should have reset the timer")
	}
	if got, _ := Advance(m, pinged, t0.Add(45*time.Second)); got.State != "done" {
		t.Fatal("done is due 20s after the ping")
	}
}

func TestAdvanceGuardsAndLimits(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	// A guard that does not hold keeps the timer from firing.
	m := jobMachine()
	m.Transitions[1].Guard = &models.ConditionNode{Condition: &models.Condition{Source: "attribute", Key: "ticks", Operator: "gt", Value: "0"}}
	m = ready(t, m)
	inst, _ := Apply(m, nil, "j", ev("create"), t0)
	if got, _ := Advance(m, inst, t0.Add(time.Hour)); got.State != "queued" {
		t.Fatalf("guarded timer fired: %s", got.State)
	}

	// A timed self-loop read much later stops after MaxTimedSteps.
	m = ready(t, &models.StateMachine{
		ID: "tick", Name: "tick", Enabled: true, InitialState: "on",
		States:     []models.MachineState{{Name: "on"}},
		Attributes: []models.MachineAttribute{{Name: "n", Type: "number", Default: 0}},
		Transitions: []models.MachineTransition{
			{ID: "boot", Event: "boot", From: []string{"on"}, To: "on"},
			{ID: "tick", After: "1s", From: []string{"on"}, To: "on",
				Store: []models.StoreRule{{Op: "increment", Attribute: "n", From: "literal", Value: 1}}},
		},
	})
	inst, _ = Apply(m, nil, "k", ev("boot"), t0)
	got, steps := Advance(m, inst, t0.Add(time.Hour))
	if len(steps) != MaxTimedSteps || got.Attributes["n"] != float64(MaxTimedSteps) {
		t.Fatalf("%d steps, n = %v", len(steps), got.Attributes["n"])
	}
	// The next read goes on from where it stopped.
	if _, more := Advance(m, got, t0.Add(time.Hour)); len(more) != MaxTimedSteps {
		t.Fatalf("second read took %d steps", len(more))
	}
}

func TestServiceTimedTransitions(t *testing.T) {
	svc, backend, clk := newTestService(t, ServiceOptions{})
	m := ready(t, jobMachine())
	t0 := clk.t
	if res, _, _ := svc.Send(m, models.StateScopeGlobal, "j", ev("create")); res.Status != StatusApplied {
		t.Fatalf("create: %+v", res)
	}

	// Reading after 12s takes the first timer and stores it.
	clk.t = t0.Add(12 * time.Second)
	res, _, err := svc.Query(m, models.StateScopeGlobal, "j")
	if err != nil || res.State != "running" {
		t.Fatalf("query: %+v %v", res, err)
	}
	stored, _, _ := backend.Get(m.ID, models.StateScopeGlobal, "j")
	if stored.State != "running" || !stored.EnteredAt().Equal(t0.Add(10*time.Second)) {
		t.Fatalf("stored %s since %v", stored.State, stored.EnteredAt())
	}

	// An event after the second timer is due applies to the advanced state:
	// fail is only possible from running, and the instance is done by now.
	clk.t = t0.Add(time.Minute)
	res, _, _ = svc.Send(m, models.StateScopeGlobal, "j", ev("fail"))
	if res.Status != StatusRejected || res.Reason != ReasonFinalState || res.State != "done" {
		t.Fatalf("fail after done: %+v", res)
	}
	// The rejection still kept what the timer did.
	if stored, _, _ := backend.Get(m.ID, models.StateScopeGlobal, "j"); stored.State != "done" {
		t.Fatalf("stored %s after a rejected event", stored.State)
	}

	// Current advances and stores, without an event.
	if _, err := svc.Set(m, models.StateScopeGlobal, "j2", "queued", nil, AnyVersion); err != nil {
		t.Fatal(err)
	}
	clk.t = clk.t.Add(11 * time.Second)
	inst, ok, err := svc.Current(m, models.StateScopeGlobal, "j2")
	if err != nil || !ok || inst.State != "running" {
		t.Fatalf("current: %v %v %v", inst, ok, err)
	}
	if stored, _, _ := backend.Get(m.ID, models.StateScopeGlobal, "j2"); stored.Version != inst.Version {
		t.Fatal("Current did not store the advanced instance")
	}
}

func TestSimulateWaits(t *testing.T) {
	m := ready(t, jobMachine())
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	steps := SimulateSteps(m, nil, "j", []SimInput{
		{Wait: time.Second},
		{Event: ev("create")},
		{Wait: 5 * time.Second},
		{Wait: 30 * time.Second},
		{Event: ev("cancel")},
	}, t0)
	got := func(i int) string {
		return steps[i].Result.Status + "/" + steps[i].Result.Reason + "/" + steps[i].Result.State
	}
	want := []string{"skipped/not_found/", "applied//queued", "skipped/nothing_due/queued", "applied//done", "rejected/final_state/done"}
	for i, w := range want {
		if got(i) != w {
			t.Errorf("step %d: %s, want %s", i, got(i), w)
		}
	}
	if len(steps[3].Timed) != 2 || steps[3].Timed[0].Transition != "start" || steps[3].Result.PreviousState != "queued" || steps[3].Result.Transition != "finish" {
		t.Fatalf("the long wait: %+v", steps[3])
	}
}
