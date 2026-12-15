package proxy

import (
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
)

// State machine bindings are pipeline steps: they run in Order with the
// scope's scripts, validations and collections, later steps see their
// results, and a failing validation skips the bindings after it.
func TestStateMachineBindingsArePipelineSteps(t *testing.T) {
	f := newSMFixture(t)
	f.insert(t,
		// 0: read the order.
		&models.StateMachineBinding{ID: "b-probe", OperationID: f.shipOp, MachineID: "sm-order", Name: "probe",
			OutputKey: "probe", Enabled: true, Order: 0, Mode: models.BindingModeQuery,
			InstanceKey: models.FieldMappingRule{SourceType: "path", SourceKey: "id"}},
		// 10: it must be paid; the condition reads the step before.
		&models.ValidationRule{ID: "v-paid", OperationID: f.shipOp, Name: "paidFirst", Enabled: true, Order: 10,
			ConditionTree: &models.ConditionNode{Condition: &models.Condition{
				Source: models.SourceState, Key: "probe.state", Operator: "eq", Value: "paid"}}},
		// 20: ship it, only when the validation passed.
		&models.StateMachineBinding{ID: "b-ship", OperationID: f.shipOp, MachineID: "sm-order", Name: "ship",
			OutputKey: "ship", Enabled: true, Order: 20, Mode: models.BindingModeEvent,
			Event:       &models.FieldMappingRule{SourceType: "literal", SourceKey: "ship"},
			InstanceKey: models.FieldMappingRule{SourceType: "path", SourceKey: "id"}},
		&models.ResponseConfig{ID: "ship-200", OperationID: f.shipOp, StatusCode: 200, Enabled: true,
			Body: `{{.State.probe.state}}/{{with .State.ship}}{{._status}}{{else}}none{{end}}/{{.Validation.paidFirst.status}}`},
	)

	// Not paid: the validation fails, and the ship step does not run.
	expect(t, f.do("POST", "/shop/orders/o-1/ship", ""), 200, "/none/fail")
	if inst, ok, _ := f.states.Get("sm-order", models.StateScopeGlobal, "o-1"); ok {
		t.Fatalf("a skipped step changed the instance: %+v", inst)
	}

	expect(t, f.do("POST", "/shop/orders/o-1/pay", `{"amount": 5}`), 200, "paid 5 v1")
	expect(t, f.do("POST", "/shop/orders/o-1/ship", ""), 200, "paid/applied/pass")

	// The trace's pipeline lists the bindings where they ran.
	traces := f.traces.GetTraces(&models.TraceFilter{})
	var last *models.Trace
	for _, tr := range traces {
		if tr.OperationID == f.shipOp && (last == nil || tr.Timestamp.After(last.Timestamp)) {
			last = tr
		}
	}
	if last == nil {
		t.Fatal("no trace for the ship request")
	}
	var got []string
	for _, it := range last.Pipeline {
		switch {
		case it.State != nil:
			got = append(got, "state:"+it.State.BindingID+":"+it.State.Status)
		case it.Validation != nil:
			got = append(got, "validation")
		default:
			got = append(got, string(it.Type))
		}
	}
	want := []string{"state:b-probe:found", "validation", "state:b-ship:applied"}
	if len(got) != len(want) {
		t.Fatalf("pipeline = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("pipeline = %v, want %v", got, want)
		}
	}
	if len(last.StateMachines) != 2 {
		t.Fatalf("stateMachines = %+v", last.StateMachines)
	}
}

// Spec-scope bindings run in the spec pipeline, before the operation's
// steps, which can read their results.
func TestSpecStateBindingRunsBeforeOperationSteps(t *testing.T) {
	f := newSMFixture(t)
	f.insert(t,
		&models.StateMachineBinding{ID: "b-spec", SpecID: "shop", MachineID: "sm-order", Name: "every",
			OutputKey: "seen", Enabled: true, Order: 50, Mode: models.BindingModeQuery,
			InstanceKey: models.FieldMappingRule{SourceType: "path", SourceKey: "id"}},
		&models.ValidationRule{ID: "v-seen", OperationID: f.shipOp, Name: "seen", Enabled: true, Order: 0,
			ConditionTree: &models.ConditionNode{Condition: &models.Condition{
				Source: models.SourceState, Key: "seen._status", Operator: "eq", Value: "found"}}},
		&models.ResponseConfig{ID: "ship-200", OperationID: f.shipOp, StatusCode: 200, Enabled: true,
			Body: `{{.Validation.seen.status}}`},
	)
	expect(t, f.do("POST", "/shop/orders/o-1/ship", ""), 200, "fail")
	expect(t, f.do("POST", "/shop/orders/o-1/pay", `{"amount": 5}`), 200, "paid 5 v1")
	expect(t, f.do("POST", "/shop/orders/o-1/ship", ""), 200, "pass")
}
