package statemachine

import (
	"slices"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
)

func cond(source, key, op, value string) *models.ConditionNode {
	return &models.ConditionNode{Condition: &models.Condition{Source: source, Key: key, Operator: op, Value: value}}
}

// orderMachine is the order machine of docs/state-machines.html, with no
// problems.
func orderMachine() *models.StateMachine {
	return &models.StateMachine{
		ID: "sm1", SpecID: "shop", Name: "order", Enabled: true,
		InitialState: "created",
		States: []models.MachineState{
			{Name: "created"}, {Name: "paid"}, {Name: "shipped"},
			{Name: "delivered", Final: true}, {Name: "cancelled", Final: true},
		},
		Attributes: []models.MachineAttribute{
			{Name: "amount", Type: "number"},
			{Name: "currency", Type: "string", Default: "EUR"},
			{Name: "paidAt", Type: "string"},
			{Name: "carrier", Type: "string"},
			{Name: "attempts", Type: "number", Default: 0},
		},
		Transitions: []models.MachineTransition{
			{ID: "t0", Event: "create", From: []string{"created"}, To: "created",
				Guard: cond("instance", "eventCount", "eq", "0"),
				Store: []models.StoreRule{{Op: "set", Attribute: "amount", From: "event", Key: "amount"}}},
			{ID: "t1", Event: "pay", From: []string{"created"}, To: "paid",
				Guard: cond("event", "amount", "gt", "0"),
				Store: []models.StoreRule{
					{Op: "set", Attribute: "amount", From: "event", Key: "amount"},
					{Op: "set", Attribute: "paidAt", From: "meta", Key: "now"},
				}},
			{ID: "t2", Event: "pay", From: []string{"created"}, To: "created",
				Store: []models.StoreRule{{Op: "increment", Attribute: "attempts", From: "literal", Value: 1}}},
			{ID: "t3", Event: "ship", From: []string{"paid"}, To: "shipped",
				Store: []models.StoreRule{{Op: "set", Attribute: "carrier", From: "event", Key: "carrier"}}},
			{ID: "t4", Event: "deliver", From: []string{"shipped"}, To: "delivered"},
			{ID: "t5", Event: "cancel", From: []string{"created", "paid"}, To: "cancelled"},
		},
	}
}

func lint(m *models.StateMachine) []Problem {
	Normalize(m)
	return Lint(m)
}

func TestLintCleanMachine(t *testing.T) {
	if got := lint(orderMachine()); len(got) != 0 {
		t.Fatalf("problems: %+v", got)
	}
}

func TestNormalize(t *testing.T) {
	m := &models.StateMachine{
		Name: " order ", InitialState: " a ",
		States:      []models.MachineState{{Name: " a "}},
		Attributes:  []models.MachineAttribute{{Name: "n", Type: "NUMBER", Default: 3}},
		Transitions: []models.MachineTransition{{ID: "t1"}, {}, {}},
	}
	Normalize(m)
	if m.Visibility != "session" || m.OnMissingInstance != "create" || m.Name != "order" || m.InitialState != "a" || m.States[0].Name != "a" {
		t.Errorf("normalized = %+v", m)
	}
	if m.Attributes[0].Type != "number" || m.Attributes[0].Default != float64(3) {
		t.Errorf("attribute = %+v", m.Attributes[0])
	}
	var ids []string
	for _, tr := range m.Transitions {
		ids = append(ids, tr.ID)
	}
	if !slices.Equal(ids, []string{"t1", "t2", "t3"}) {
		t.Errorf("transition ids = %v", ids)
	}
	empty := &models.StateMachine{}
	Normalize(empty)
	if empty.States == nil || empty.Attributes == nil || empty.Transitions == nil {
		t.Error("lists should not be nil")
	}
}

// Each case breaks the clean machine in one way and expects exactly that
// problem.
func TestLintProblems(t *testing.T) {
	cases := []struct {
		name     string
		edit     func(m *models.StateMachine)
		severity string
		code     string
		mention  string
	}{
		{"bad machine name", func(m *models.StateMachine) { m.Name = "1order" }, SeverityError, "invalid_name", "1order"},
		{"bad visibility", func(m *models.StateMachine) { m.Visibility = "public" }, SeverityError, "invalid_visibility", "public"},
		{"bad on-missing", func(m *models.StateMachine) { m.OnMissingInstance = "ignore" }, SeverityError, "invalid_on_missing", "ignore"},
		{"no states", func(m *models.StateMachine) { m.States = nil; m.Transitions = nil }, SeverityError, "no_states", ""},
		{"duplicate state", func(m *models.StateMachine) { m.States = append(m.States, models.MachineState{Name: "paid"}) }, SeverityError, "duplicate_state", "paid"},
		{"bad state name", func(m *models.StateMachine) { m.States = append(m.States, models.MachineState{Name: "on hold"}) }, SeverityError, "invalid_state_name", "on hold"},
		{"no initial", func(m *models.StateMachine) { m.InitialState = "" }, SeverityError, "no_initial_state", ""},
		{"unknown initial", func(m *models.StateMachine) { m.InitialState = "new" }, SeverityError, "unknown_initial_state", "new"},
		{"bad attribute name", func(m *models.StateMachine) {
			m.Attributes = append(m.Attributes, models.MachineAttribute{Name: "paid-at", Type: "string"})
		}, SeverityError, "invalid_attribute_name", "paid-at"},
		{"duplicate attribute", func(m *models.StateMachine) {
			m.Attributes = append(m.Attributes, models.MachineAttribute{Name: "amount", Type: "number"})
		}, SeverityError, "duplicate_attribute", "amount"},
		{"bad attribute type", func(m *models.StateMachine) {
			m.Attributes = append(m.Attributes, models.MachineAttribute{Name: "tags", Type: "array"})
		}, SeverityError, "invalid_attribute_type", "array"},
		{"default of the wrong type", func(m *models.StateMachine) { m.Attributes[1].Default = 5 }, SeverityError, "invalid_default", "currency"},
		{"object default", func(m *models.StateMachine) { m.Attributes[1].Default = map[string]any{} }, SeverityError, "invalid_default", "currency"},
		{"duplicate transition id", func(m *models.StateMachine) { m.Transitions[4].ID = "t3" }, SeverityError, "duplicate_transition_id", "t3"},
		{"bad event", func(m *models.StateMachine) { m.Transitions[3].Event = "ship it" }, SeverityError, "invalid_event", "ship it"},
		{"no source", func(m *models.StateMachine) { m.Transitions[3].From = nil }, SeverityError, "no_source", "t3"},
		{"any mixed with states", func(m *models.StateMachine) { m.Transitions[5].From = []string{"*", "paid"} }, SeverityError, "mixed_any", "t5"},
		{"unknown source", func(m *models.StateMachine) { m.Transitions[3].From = []string{"packed"} }, SeverityError, "unknown_state", "packed"},
		{"unknown target", func(m *models.StateMachine) { m.Transitions[3].To = "packed" }, SeverityError, "unknown_state", "packed"},
		{"any as target", func(m *models.StateMachine) { m.Transitions[3].To = "*" }, SeverityError, "any_target", "t3"},
		{"guard: request source", func(m *models.StateMachine) { m.Transitions[1].Guard = cond("header", "X", "eq", "1") }, SeverityError, "invalid_guard", "header"},
		{"guard: undeclared attribute", func(m *models.StateMachine) { m.Transitions[1].Guard = cond("attribute", "total", "gt", "1") }, SeverityError, "invalid_guard", "total"},
		{"guard: bad instance key", func(m *models.StateMachine) { m.Transitions[1].Guard = cond("instance", "version", "gt", "1") }, SeverityError, "invalid_guard", "version"},
		{"guard: bad operator", func(m *models.StateMachine) { m.Transitions[1].Guard = cond("event", "amount", "bigger", "1") }, SeverityError, "invalid_guard", "bigger"},
		{"guard: NOT with two", func(m *models.StateMachine) {
			m.Transitions[1].Guard = &models.ConditionNode{Operator: "NOT", Children: []*models.ConditionNode{cond("event", "a", "exists", ""), cond("event", "b", "exists", "")}}
		}, SeverityError, "invalid_guard", "NOT"},
		{"guard: empty AND", func(m *models.StateMachine) { m.Transitions[1].Guard = &models.ConditionNode{Operator: "AND"} }, SeverityError, "invalid_guard", "AND"},
		{"store: undeclared attribute", func(m *models.StateMachine) {
			m.Transitions[3].Store = []models.StoreRule{{Op: "set", Attribute: "tracking", From: "event", Key: "tracking"}}
		}, SeverityError, "invalid_store_rule", "tracking"},
		{"store: bad op", func(m *models.StateMachine) { m.Transitions[3].Store[0].Op = "append" }, SeverityError, "invalid_store_rule", "append"},
		{"store: increment a string", func(m *models.StateMachine) {
			m.Transitions[3].Store = []models.StoreRule{{Op: "increment", Attribute: "carrier", From: "literal", Value: 1}}
		}, SeverityError, "invalid_store_rule", "number attribute"},
		{"store: increment by a string", func(m *models.StateMachine) { m.Transitions[2].Store[0].Value = "1" }, SeverityError, "invalid_store_rule", "needs a number"},
		{"store: literal of the wrong type", func(m *models.StateMachine) {
			m.Transitions[3].Store = []models.StoreRule{{Op: "set", Attribute: "carrier", From: "literal", Value: true}}
		}, SeverityError, "invalid_store_rule", "not a string"},
		{"store: meta into a number", func(m *models.StateMachine) {
			m.Transitions[3].Store = []models.StoreRule{{Op: "set", Attribute: "amount", From: "meta", Key: "now"}}
		}, SeverityError, "invalid_store_rule", "is a number"},
		{"store: unknown meta", func(m *models.StateMachine) { m.Transitions[1].Store[1].Key = "today" }, SeverityError, "invalid_store_rule", "today"},
		{"store: event without key", func(m *models.StateMachine) { m.Transitions[3].Store[0].Key = "" }, SeverityError, "invalid_store_rule", "needs a key"},
		{"store: bad from", func(m *models.StateMachine) { m.Transitions[3].Store[0].From = "request" }, SeverityError, "invalid_store_rule", "request"},

		{"unreachable", func(m *models.StateMachine) {
			m.States = append(m.States, models.MachineState{Name: "lost", Final: true})
		}, SeverityWarning, "unreachable_state", "lost"},
		{"dead end", func(m *models.StateMachine) { m.Transitions[4].From = []string{"paid"} }, SeverityWarning, "dead_end", "shipped"},
		{"final with transitions", func(m *models.StateMachine) {
			m.Transitions = append(m.Transitions, models.MachineTransition{ID: "t6", Event: "reopen", From: []string{"cancelled"}, To: "created"})
		}, SeverityWarning, "final_has_transitions", "cancelled"},
		{"shadowed", func(m *models.StateMachine) { m.Transitions[1].Guard = nil }, SeverityWarning, "shadowed_transition", "t2"},
		{"shadowed by any event", func(m *models.StateMachine) {
			m.Transitions = append([]models.MachineTransition{{ID: "tx", Event: "*", From: []string{"shipped"}, To: "delivered"}}, m.Transitions...)
		}, SeverityWarning, "shadowed_transition", "t4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := orderMachine()
			tc.edit(m)
			got := lint(m)
			if len(got) != 1 {
				t.Fatalf("want 1 problem, got %d: %+v", len(got), got)
			}
			p := got[0]
			if p.Severity != tc.severity || p.Code != tc.code || !strings.Contains(p.Message, tc.mention) {
				t.Fatalf("problem = %+v, want %s %s mentioning %q", p, tc.severity, tc.code, tc.mention)
			}
		})
	}
}

// "*" sources reach every non-final state, and a final state is left out.
func TestLintAnySource(t *testing.T) {
	m := orderMachine()
	m.Transitions = append(m.Transitions, models.MachineTransition{ID: "t6", Event: "reset", From: []string{"*"}, To: "created"})
	if got := lint(m); len(got) != 0 {
		t.Fatalf("problems: %+v", got)
	}
}

func TestLintErrorsFirstAndErr(t *testing.T) {
	m := orderMachine()
	m.States = append(m.States, models.MachineState{Name: "lost", Final: true}) // warning
	m.Name = ""                                                                 // error
	got := lint(m)
	if len(got) == 0 || got[0].Severity != SeverityError {
		t.Fatalf("problems = %+v", got)
	}
	if err := Err(got); err == nil || !strings.Contains(err.Error(), "machine name") {
		t.Fatalf("Err = %v", err)
	}
	if err := Err([]Problem{{Severity: SeverityWarning, Message: "w"}}); err != nil {
		t.Fatalf("warnings are not errors: %v", err)
	}
}

func TestNormalizeValueAndFits(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want any
		ok   bool
	}{
		{nil, nil, true}, {"x", "x", true}, {true, true, true}, {3, float64(3), true}, {int64(-2), float64(-2), true},
		{float32(1.5), float64(1.5), true}, {map[string]any{}, nil, false}, {[]any{1}, nil, false},
	} {
		got, ok := NormalizeValue(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("NormalizeValue(%#v) = %#v, %v", tc.in, got, ok)
		}
	}
	if !ValueFits("number", nil) || !ValueFits("number", 1.0) || ValueFits("number", "1") || !ValueFits("boolean", false) || ValueFits("string", 1.0) {
		t.Error("ValueFits")
	}
}
