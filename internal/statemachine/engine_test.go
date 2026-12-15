package statemachine

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
)

var now = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// ready normalises m and fails the test when it has lint errors.
func ready(t testing.TB, m *models.StateMachine) *models.StateMachine {
	t.Helper()
	Normalize(m)
	if err := Err(Lint(m)); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return m
}

func ev(name string, kv ...any) Event {
	e := Event{Name: name, Attributes: map[string]any{}}
	for i := 0; i < len(kv); i += 2 {
		e.Attributes[kv[i].(string)] = kv[i+1]
	}
	return e
}

// mustApply applies an event that must be applied.
func mustApply(t *testing.T, m *models.StateMachine, inst *models.StateInstance, e Event) (*models.StateInstance, Result) {
	t.Helper()
	next, res := Apply(m, inst, "o-1", e, now)
	if res.Status != StatusApplied || next == nil {
		t.Fatalf("%s: result = %+v, want applied", e.Name, res)
	}
	return next, res
}

func wantRejected(t *testing.T, m *models.StateMachine, inst *models.StateInstance, e Event, reason, detail string) Result {
	t.Helper()
	next, res := Apply(m, inst, "o-1", e, now)
	if next != nil || res.Status != StatusRejected || res.Reason != reason || res.Detail != detail {
		t.Fatalf("%s: result = %+v (next %v), want rejected %s %q", e.Name, res, next != nil, reason, detail)
	}
	return res
}

func TestApplyOrderLifecycle(t *testing.T) {
	m := ready(t, orderMachine())

	inst, res := mustApply(t, m, nil, ev("create", "amount", "42"))
	if !res.Created || res.State != "created" || res.PreviousState != "created" || res.Transition != "t0" {
		t.Errorf("create: %+v", res)
	}
	if inst.Version != 1 || inst.EventCount != 1 || inst.MachineID != "sm1" || inst.Key != "o-1" || !inst.CreatedAt.Equal(now) {
		t.Errorf("created instance = %+v", inst)
	}
	want := map[string]any{"amount": 42.0, "currency": "EUR", "attempts": 0.0}
	if !reflect.DeepEqual(res.Attributes, want) {
		t.Errorf("attributes = %v, want %v", res.Attributes, want)
	}
	if !reflect.DeepEqual(inst.Attributes, map[string]any{"amount": 42.0}) {
		t.Errorf("stored = %v: defaults are not stored", inst.Attributes)
	}

	// create again: the guard eventCount eq 0 fails.
	res = wantRejected(t, m, inst, ev("create", "amount", 1), ReasonNoTransition, "")
	if len(res.Candidates) != 1 || res.Candidates[0].GuardHeld || res.State != "created" || res.Version != 1 {
		t.Errorf("rejected create: %+v", res)
	}

	// pay 0: t1's guard fails, t2 counts the attempt and stays.
	inst, res = mustApply(t, m, inst, ev("pay", "amount", 0))
	if res.Transition != "t2" || res.State != "created" || res.Attributes["attempts"] != 1.0 {
		t.Errorf("pay 0: %+v", res)
	}
	if len(res.Candidates) != 2 || res.Candidates[0] != (Candidate{"t1", "paid", false}) || res.Candidates[1] != (Candidate{"t2", "created", true}) {
		t.Errorf("candidates = %+v", res.Candidates)
	}

	inst, res = mustApply(t, m, inst, ev("pay", "amount", 10))
	if res.State != "paid" || res.Attributes["amount"] != 10.0 || res.Attributes["paidAt"] != "2026-03-01T12:00:00Z" {
		t.Errorf("pay: %+v", res)
	}
	inst, _ = mustApply(t, m, inst, ev("ship", "carrier", "DHL"))
	inst, res = mustApply(t, m, inst, ev("deliver"))
	if res.State != "delivered" || inst.Version != 5 || inst.EventCount != 5 || len(inst.History) != 5 {
		t.Errorf("deliver: %+v, instance %+v", res, inst)
	}
	if h := inst.History[4]; h != (models.StateHistoryEntry{At: now, Event: "deliver", Transition: "t4", From: "shipped", To: "delivered"}) {
		t.Errorf("history = %+v", h)
	}

	wantRejected(t, m, inst, ev("cancel"), ReasonFinalState, "")
	wantRejected(t, m, inst, ev("nothing"), ReasonFinalState, "")
}

func TestApplyRejections(t *testing.T) {
	m := ready(t, orderMachine())
	inst, _ := mustApply(t, m, nil, ev("create", "amount", 5))

	wantRejected(t, m, inst, ev("ship"), ReasonNoTransition, "")
	wantRejected(t, m, inst, ev("1bad"), ReasonInvalidEvent, "")
	wantRejected(t, m, inst, ev(""), ReasonInvalidEvent, "")
	wantRejected(t, m, inst, ev("pay", "amount", map[string]any{"x": 1}), ReasonInvalidAttribute, "amount")
	wantRejected(t, m, inst, ev("pay", "b", []any{1}, "a", struct{}{}), ReasonInvalidAttribute, "a")
	wantRejected(t, m, inst, ev("pay", "amount", "lots"), ReasonInvalidAttribute, "amount")

	long := Event{Name: "pay", IdempotencyKey: strings.Repeat("k", MaxKeyBytes+1)}
	wantRejected(t, m, inst, long, ReasonLimitExceeded, "idempotencyKey")
	if _, res := Apply(m, inst, strings.Repeat("k", MaxKeyBytes+1), ev("pay"), now); res.Reason != ReasonLimitExceeded || res.Detail != "key" {
		t.Errorf("long key: %+v", res)
	}
	if next, res := Apply(m, inst, "", ev("pay"), now); next != nil || res.Status != StatusError || res.Reason != ReasonNoKey {
		t.Errorf("no key: %+v", res)
	}
	many := Event{Name: "pay", Attributes: map[string]any{}}
	for i := 0; i <= MaxEventAttributes; i++ {
		many.Attributes[fmt.Sprint("a", i)] = 1
	}
	wantRejected(t, m, inst, many, ReasonLimitExceeded, "attributes")

	// A new instance whose first event matches nothing is not created.
	next, res := Apply(m, nil, "o-2", ev("ship"), now)
	if next != nil || res.Reason != ReasonNoTransition || res.Created || res.State != "created" || res.Version != 0 {
		t.Errorf("first event without a transition: %+v", res)
	}

	m.OnMissingInstance = models.OnMissingReject
	wantRejected(t, m, nil, ev("create"), ReasonNotFound, "")
}

func TestApplyDoesNotChangeItsInput(t *testing.T) {
	m := ready(t, orderMachine())
	inst, _ := mustApply(t, m, nil, ev("create", "amount", 5))
	inst.Idempotency = []models.IdempotencyRecord{{Key: "k0", Hash: "h"}}
	before := inst.Clone()
	machineBefore := fmt.Sprintf("%+v", *m)
	attrs := map[string]any{"amount": 7}
	Apply(m, inst, "o-1", Event{Name: "pay", Attributes: attrs, IdempotencyKey: "k1"}, now)
	if !reflect.DeepEqual(inst, before) {
		t.Errorf("instance changed:\n%+v\n%+v", inst, before)
	}
	if fmt.Sprintf("%+v", *m) != machineBefore {
		t.Error("machine changed")
	}
	if attrs["amount"] != 7 {
		t.Error("event attributes changed")
	}
}

func TestApplyIsDeterministic(t *testing.T) {
	m := ready(t, orderMachine())
	inst, _ := mustApply(t, m, nil, ev("create", "amount", 5))
	e := Event{Name: "pay", Attributes: map[string]any{"amount": 3, "z": true, "a": nil}, IdempotencyKey: "k"}
	n1, r1 := Apply(m, inst, "o-1", e, now)
	for i := 0; i < 20; i++ {
		n2, r2 := Apply(m, inst, "o-1", e, now)
		if !reflect.DeepEqual(n1, n2) || !reflect.DeepEqual(r1, r2) {
			t.Fatal("Apply is not deterministic")
		}
	}
}

func TestApplyAnySourceAndUnknownState(t *testing.T) {
	m := orderMachine()
	m.Transitions = append(m.Transitions,
		models.MachineTransition{ID: "reset", Event: "reset", From: []string{"*"}, To: "created"},
		models.MachineTransition{ID: "touch", Event: "*", From: []string{"paid"}, To: "paid"},
	)
	ready(t, m)
	inst, _ := mustApply(t, m, nil, ev("create"))
	inst, _ = mustApply(t, m, inst, ev("pay", "amount", 1))

	// Event "*" matches any event that no earlier transition takes.
	_, res := mustApply(t, m, inst, ev("poke"))
	if res.Transition != "touch" {
		t.Errorf("poke took %s", res.Transition)
	}
	_, res = mustApply(t, m, inst, ev("ship"))
	if res.Transition != "t3" {
		t.Errorf("ship took %s; an earlier transition wins", res.Transition)
	}

	// A state the machine no longer has leaves only through "*".
	lost := inst.Clone()
	lost.State = "lost"
	wantRejected(t, m, lost, ev("ship"), ReasonUnknownState, "")
	if _, res := mustApply(t, m, lost, ev("reset")); res.State != "created" || res.PreviousState != "lost" {
		t.Errorf("reset: %+v", res)
	}

	// "*" never matches a final state.
	done := inst.Clone()
	done.State = "delivered"
	wantRejected(t, m, done, ev("reset"), ReasonFinalState, "")
}

func TestApplyStoreRules(t *testing.T) {
	m := ready(t, &models.StateMachine{
		ID: "m", Name: "m", InitialState: "s",
		States: []models.MachineState{{Name: "s"}},
		Attributes: []models.MachineAttribute{
			{Name: "n", Type: "number", Default: 10},
			{Name: "s", Type: "string"},
			{Name: "b", Type: "boolean"},
			{Name: "copy", Type: "string"},
			{Name: "meta", Type: "string"},
		},
		Transitions: []models.MachineTransition{
			{ID: "inc", Event: "inc", From: []string{"s"}, To: "s", Store: []models.StoreRule{
				{Op: "increment", Attribute: "n", From: "event", Key: "by"}}},
			{ID: "set", Event: "set", From: []string{"s"}, To: "s", Store: []models.StoreRule{
				{Op: "set", Attribute: "s", From: "event", Key: "s"},
				{Op: "set", Attribute: "b", From: "event", Key: "b"},
				{Op: "set", Attribute: "n", From: "event", Key: "n"}}},
			{ID: "copy", Event: "copy", From: []string{"s"}, To: "s", Store: []models.StoreRule{
				{Op: "set", Attribute: "copy", From: "attribute", Key: "s"},
				{Op: "set", Attribute: "s", From: "literal", Value: "overwritten"}}},
			{ID: "unset", Event: "unset", From: []string{"s"}, To: "s", Store: []models.StoreRule{
				{Op: "unset", Attribute: "n"}, {Op: "unset", Attribute: "s"}}},
			{ID: "need", Event: "need", From: []string{"s"}, To: "s", Store: []models.StoreRule{
				{Op: "set", Attribute: "s", From: "event", Key: "s", Required: true}}},
			{ID: "meta-key", Event: "meta-key", From: []string{"s"}, To: "s", Store: []models.StoreRule{
				{Op: "set", Attribute: "meta", From: "meta", Key: "key"}}},
			{ID: "meta-prev", Event: "meta-prev", From: []string{"s"}, To: "s", Store: []models.StoreRule{
				{Op: "set", Attribute: "meta", From: "meta", Key: "previousState"}}},
			{ID: "meta-event", Event: "meta-event", From: []string{"s"}, To: "s", Store: []models.StoreRule{
				{Op: "set", Attribute: "meta", From: "meta", Key: "event"}}},
			{ID: "meta-idem", Event: "meta-idem", From: []string{"s"}, To: "s", Store: []models.StoreRule{
				{Op: "set", Attribute: "meta", From: "meta", Key: "idempotencyKey"}}},
		},
	})
	attrs := func(inst *models.StateInstance) map[string]any { return View(m, inst.Attributes) }

	// increment starts from the default, takes strings, and skips a missing value.
	inst, _ := mustApply(t, m, nil, ev("inc", "by", "2.5"))
	if attrs(inst)["n"] != 12.5 {
		t.Errorf("n = %v", attrs(inst)["n"])
	}
	inst, _ = mustApply(t, m, inst, ev("inc"))
	inst, _ = mustApply(t, m, inst, ev("inc", "by", ""))
	if attrs(inst)["n"] != 12.5 || inst.Version != 3 {
		t.Errorf("n = %v after empty increments, version %d", attrs(inst)["n"], inst.Version)
	}
	wantRejected(t, m, inst, ev("inc", "by", true), ReasonInvalidAttribute, "n")
	huge, _ := mustApply(t, m, inst, ev("inc", "by", 1.7e308))
	wantRejected(t, m, huge, ev("inc", "by", 1.7e308), ReasonLimitExceeded, "n")

	// set converts to the declared type; "" is null for numbers and booleans.
	inst, _ = mustApply(t, m, inst, ev("set", "s", 42, "b", "TRUE", "n", ""))
	if got := attrs(inst); got["s"] != "42" || got["b"] != true || got["n"] != nil {
		t.Errorf("set: %v", got)
	}
	if v, ok := inst.Attributes["n"]; !ok || v != nil {
		t.Errorf("null is stored: %v %v", v, ok)
	}
	// increment on null counts from 0.
	inst, _ = mustApply(t, m, inst, ev("inc", "by", 1))
	if attrs(inst)["n"] != 1.0 {
		t.Errorf("increment of null = %v", attrs(inst)["n"])
	}
	wantRejected(t, m, inst, ev("set", "b", "yes"), ReasonInvalidAttribute, "b")
	wantRejected(t, m, inst, ev("set", "s", strings.Repeat("x", MaxStringBytes+1)), ReasonLimitExceeded, "s")

	// Copies read the instance before the event, whatever the rule order.
	inst, _ = mustApply(t, m, inst, ev("copy"))
	if got := attrs(inst); got["copy"] != "42" || got["s"] != "overwritten" {
		t.Errorf("copy: %v", got)
	}

	// unset brings the default back.
	inst, _ = mustApply(t, m, inst, ev("unset"))
	if got := attrs(inst); got["n"] != 10.0 {
		t.Errorf("unset n = %v", got["n"])
	}
	if _, ok := attrs(inst)["s"]; ok {
		t.Error("unset s without a default still reads")
	}

	wantRejected(t, m, inst, ev("need"), ReasonMissingAttribute, "s")
	inst, _ = mustApply(t, m, inst, ev("need", "s", nil))
	if v, ok := attrs(inst)["s"]; !ok || v != nil {
		t.Errorf("null from an event = %v %v", v, ok)
	}

	for e, want := range map[string]any{"meta-key": "o-1", "meta-prev": "s", "meta-event": "meta-event", "meta-idem": nil} {
		next, _ := mustApply(t, m, inst, ev(e))
		if got := attrs(next)["meta"]; got != want {
			t.Errorf("%s stored %v, want %v", e, got, want)
		}
	}
	next, _ := mustApply(t, m, inst, Event{Name: "meta-idem", IdempotencyKey: "idem-1"})
	if got := attrs(next)["meta"]; got != "idem-1" {
		t.Errorf("idempotency key stored %v", got)
	}
}

func TestApplyGuards(t *testing.T) {
	m := ready(t, &models.StateMachine{
		ID: "m", Name: "m", InitialState: "a",
		States:     []models.MachineState{{Name: "a"}, {Name: "b"}},
		Attributes: []models.MachineAttribute{{Name: "limit", Type: "number", Default: 3}, {Name: "note", Type: "string"}},
		Transitions: []models.MachineTransition{
			{ID: "null", Event: "go", From: []string{"a"}, To: "b", Guard: cond("event", "x", "eq", "null")},
			{ID: "exists", Event: "go", From: []string{"a"}, To: "b", Guard: cond("event", "y", "exists", "")},
			{ID: "attr", Event: "go", From: []string{"a"}, To: "b", Guard: cond("attribute", "limit", "gt", "2")},
			{ID: "key", Event: "go2", From: []string{"a"}, To: "b", Guard: cond("instance", "key", "startsWith", "o-")},
			{ID: "state", Event: "go3", From: []string{"a"}, To: "b", Guard: &models.ConditionNode{Operator: "AND", Children: []*models.ConditionNode{
				cond("instance", "state", "eq", "a"),
				{Operator: "NOT", Children: []*models.ConditionNode{cond("event", "flag", "eq", "true")}},
			}}},
		},
	})
	cases := []struct {
		e    Event
		want string
	}{
		{ev("go", "x", nil), "null"},
		{ev("go", "y", nil), "exists"},
		{ev("go", "y", ""), "attr"},
		{ev("go2"), "key"},
		{ev("go3", "flag", false), "state"},
	}
	for _, tc := range cases {
		if _, res := mustApply(t, m, nil, tc.e); res.Transition != tc.want {
			t.Errorf("%s %v took %s, want %s", tc.e.Name, tc.e.Attributes, res.Transition, tc.want)
		}
	}
	wantRejected(t, m, nil, ev("go3", "flag", true), ReasonNoTransition, "")

	// The attribute guard sees the stored value, not the default.
	inst := &models.StateInstance{Key: "o-1", State: "a", Version: 1, Attributes: map[string]any{"limit": 1.0}}
	wantRejected(t, m, inst, ev("go", "y", ""), ReasonNoTransition, "")
}

func TestApplyIdempotency(t *testing.T) {
	m := ready(t, orderMachine())
	inst, _ := mustApply(t, m, nil, ev("create", "amount", 5))

	pay := ev("pay", "amount", 9)
	pay.IdempotencyKey = "k1"
	inst, first := mustApply(t, m, inst, pay)

	// A retry returns the first result and stores nothing.
	next, res := Apply(m, inst, "o-1", pay, now.Add(time.Hour))
	if next != nil || res.Status != StatusDuplicate || res.State != "paid" || res.PreviousState != "created" ||
		res.Transition != first.Transition || res.Version != inst.Version {
		t.Errorf("retry: %+v", res)
	}
	// The same key after the state moved on is still a duplicate.
	inst, _ = mustApply(t, m, inst, ev("ship", "carrier", "UPS"))
	if _, res := Apply(m, inst, "o-1", pay, now); res.Status != StatusDuplicate || res.State != "paid" {
		t.Errorf("late retry: %+v", res)
	}
	// The same key with another payload is a conflict.
	other := ev("pay", "amount", 10)
	other.IdempotencyKey = "k1"
	wantRejected(t, m, inst, other, ReasonIdempotencyConflict, "")

	// Only the last MaxIdempotencyKeys keys are kept.
	loop := ready(t, &models.StateMachine{
		ID: "loop", Name: "loop", InitialState: "s", States: []models.MachineState{{Name: "s"}},
		Transitions: []models.MachineTransition{{Event: "tick", From: []string{"s"}, To: "s"}},
	})
	var cur *models.StateInstance
	for i := 0; i <= MaxIdempotencyKeys; i++ {
		cur, _ = mustApply(t, loop, cur, Event{Name: "tick", IdempotencyKey: fmt.Sprint("k", i)})
	}
	if len(cur.Idempotency) != MaxIdempotencyKeys || cur.Idempotency[0].Key != "k1" {
		t.Errorf("kept %d keys, first %s", len(cur.Idempotency), cur.Idempotency[0].Key)
	}
	if _, res := Apply(loop, cur, "o-1", Event{Name: "tick", IdempotencyKey: "k0"}, now); res.Status != StatusApplied {
		t.Errorf("an evicted key is applied again: %+v", res)
	}
	for i := 0; i < MaxHistory; i++ {
		cur, _ = mustApply(t, loop, cur, ev("tick"))
	}
	if len(cur.History) != MaxHistory {
		t.Errorf("history has %d entries", len(cur.History))
	}
}

func TestMachineEdits(t *testing.T) {
	m := ready(t, orderMachine())
	inst := &models.StateInstance{
		Key: "o-1", State: "created", Version: 4,
		Attributes: map[string]any{"amount": "not a number", "gone": "x", "carrier": "DHL"},
	}
	// A stored value that no longer converts reads as null; an attribute the
	// machine no longer declares is hidden, and dropped at the next event.
	want := map[string]any{"amount": nil, "carrier": "DHL", "currency": "EUR", "attempts": 0.0}
	if got := View(m, inst.Attributes); !reflect.DeepEqual(got, want) {
		t.Errorf("View = %v, want %v", got, want)
	}
	next, _ := mustApply(t, m, inst, ev("pay", "amount", 0))
	if !reflect.DeepEqual(next.Attributes, map[string]any{"amount": nil, "carrier": "DHL", "attempts": 1.0}) {
		t.Errorf("stored after an event = %v", next.Attributes)
	}
}

func TestQueryAndOutput(t *testing.T) {
	m := ready(t, orderMachine())
	if res := Query(m, nil, "o-9"); res.Status != StatusNotFound || res.Key != "o-9" {
		t.Errorf("missing: %+v", res)
	}
	inst, _ := mustApply(t, m, nil, ev("create", "amount", 5))
	res := Query(m, inst, "o-1")
	if res.Status != StatusFound || res.State != "created" || res.Version != 1 || res.Attributes["currency"] != "EUR" {
		t.Errorf("found: %+v", res)
	}
	out := res.Output()
	if out["_status"] != "found" || out["state"] != "created" || out["key"] != "o-1" || out["version"] != int64(1) {
		t.Errorf("output = %v", out)
	}
	if out["created"] != false || out["previousState"] != "" || out["reason"] != "" {
		t.Errorf("fields that do not apply must be empty: %v", out)
	}
	_, applied := mustApply(t, m, inst, ev("pay", "amount", 3))
	out = applied.Output()
	if out["created"] != false || out["previousState"] != "created" || out["transition"] != "t1" || out["event"] != "pay" {
		t.Errorf("applied output = %v", out)
	}
	if out := Rejection(StatusError, ReasonNoSession).Output(); out["_status"] != "error" || out["reason"] != "no_session" {
		t.Errorf("rejection output = %v", out)
	}
	if out := Rejection(StatusSkipped, "").Output(); out["attributes"] == nil {
		t.Error("attributes must always be a map")
	}
}

func TestSimulate(t *testing.T) {
	m := ready(t, orderMachine())
	steps := Simulate(m, nil, "o-1", []Event{
		ev("create", "amount", 5), ev("ship"), ev("pay", "amount", 5), ev("ship", "carrier", "DHL"),
	}, now)
	got := []string{}
	for _, s := range steps {
		got = append(got, s.Result.Status+":"+s.Instance.State)
	}
	want := []string{"applied:created", "rejected:created", "applied:paid", "applied:shipped"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("steps = %v, want %v", got, want)
	}
	if steps[0].Instance == steps[2].Instance || steps[0].Instance.Version != 1 {
		t.Error("steps share instances")
	}

	// From a given start, which is not changed.
	start := &models.StateInstance{Key: "o-1", State: "shipped", Version: 7}
	steps = Simulate(m, start, "o-1", []Event{ev("deliver")}, now)
	if steps[0].Result.State != "delivered" || steps[0].Instance.Version != 8 || start.State != "shipped" {
		t.Errorf("from start: %+v", steps[0])
	}
	// A first event that fails leaves no instance.
	if steps := Simulate(m, nil, "o-1", []Event{ev("ship")}, now); steps[0].Instance != nil {
		t.Errorf("instance after a failed first event: %+v", steps[0].Instance)
	}
}

func TestConvert(t *testing.T) {
	cases := []struct {
		typ  string
		in   any
		want any
		err  bool
	}{
		{"string", "a", "a", false},
		{"string", 1.5, "1.5", false},
		{"string", 2, "2", false},
		{"string", true, "true", false},
		{"string", nil, nil, false},
		{"number", " 42 ", 42.0, false},
		{"number", "", nil, false},
		{"number", "NaN", nil, true},
		{"number", "1e400", nil, true},
		{"number", true, nil, true},
		{"number", int64(3), 3.0, false},
		{"boolean", "False", false, false},
		{"boolean", "", nil, false},
		{"boolean", "1", nil, true},
		{"boolean", 1.0, nil, true},
		{"string", []any{}, nil, true},
		{"color", "red", nil, true},
	}
	for _, tc := range cases {
		got, err := Convert(tc.typ, tc.in)
		if (err != nil) != tc.err || got != tc.want {
			t.Errorf("Convert(%s, %#v) = %#v, %v", tc.typ, tc.in, got, err)
		}
	}
	for v, want := range map[any]string{nil: "null", 3.0: "3", 0.25: "0.25", true: "true", "x": "x"} {
		if got := Format(v); got != want {
			t.Errorf("Format(%v) = %q", v, got)
		}
	}
}

// FuzzApply checks that Apply never panics, and never stores an undeclared
// attribute or a value of the wrong type, whatever the event.
func FuzzApply(f *testing.F) {
	f.Add("pay", "amount", "42", 1.5, true, "k", uint8(0))
	f.Add("create", "carrier", "", -1.0, false, "", uint8(1))
	f.Add("*", "amount", "abc", 1e308, true, "k", uint8(2))
	f.Add("ship", "", "x", 0.0, false, "k2", uint8(3))
	f.Fuzz(func(t *testing.T, name, attr, s string, n float64, b bool, idem string, start uint8) {
		m := ready(t, orderMachine())
		var inst *models.StateInstance
		states := []string{"", "created", "paid", "shipped", "delivered", "gone"}
		if st := states[int(start)%len(states)]; st != "" {
			inst = &models.StateInstance{Key: "k", State: st, Version: 1,
				Attributes: map[string]any{"amount": s, "attempts": b, "undeclared": n}}
		}
		for _, v := range []any{s, n, b, nil} {
			e := Event{Name: name, IdempotencyKey: idem, Attributes: map[string]any{attr: v, "amount": v, "carrier": v}}
			next, res := Apply(m, inst, "k", e, now)
			if (next != nil) != (res.Status == StatusApplied) {
				t.Fatalf("next %v with status %s", next != nil, res.Status)
			}
			if next == nil {
				continue
			}
			if m.State(next.State) == nil {
				t.Fatalf("moved to undeclared state %q", next.State)
			}
			for k, v := range next.Attributes {
				a := m.Attribute(k)
				if a == nil {
					t.Fatalf("stored undeclared attribute %q", k)
				}
				if !ValueFits(a.Type, v) {
					t.Fatalf("stored %#v in %s attribute %s", v, a.Type, k)
				}
			}
			inst = next
		}
	})
}
