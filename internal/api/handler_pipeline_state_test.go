package api

import (
	"net/http"
	"testing"

	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
)

func addPipelineMachine(t *testing.T, store *catalogtest.Store, bindings ...*models.StateMachineBinding) {
	t.Helper()
	es := []models.Entity{&models.StateMachine{ID: "sm-1", SpecID: "spec-1", Name: "order", Enabled: true,
		Visibility: models.StateMachineGlobal, InitialState: "open", States: []models.MachineState{{Name: "open"}}}}
	for _, b := range bindings {
		b.MachineID, b.Mode, b.Enabled = "sm-1", models.BindingModeQuery, true
		b.InstanceKey = models.FieldMappingRule{SourceType: "query", SourceKey: "id"}
		es = append(es, b)
	}
	if err := store.Insert(es...); err != nil {
		t.Fatal(err)
	}
}

// State machine bindings are listed and reordered with the other steps of
// their scope.
func TestPipelineStateMachineSteps(t *testing.T) {
	handler, store, r := setupPipelineTest(t)
	r.GET("/operations/:id/pipeline", handler.ListOperationPipeline)
	r.GET("/responses/:id/pipeline", handler.ListResponsePipeline)
	r.PUT("/operations/:id/pipeline/reorder", handler.ReorderOperationPipeline)

	mustCreateScriptBinding(t, store, &models.ScriptBinding{ID: "op-script", OperationID: pipelineOpID, ScriptID: "script-1", OutputKey: "s", Order: 10, Enabled: true})
	mustCreateCollectionMapping(t, store, &models.CollectionMapping{ID: "op-collection", OperationID: pipelineOpID, CollectionName: "pets", Operation: models.ColOpFindOne, OutputKey: "c", Order: 10, Enabled: true})
	addPipelineMachine(t, store,
		&models.StateMachineBinding{ID: "op-state", OperationID: pipelineOpID, Name: "read", OutputKey: "order", Order: 10},
		&models.StateMachineBinding{ID: "op-state-first", OperationID: pipelineOpID, Name: "first", OutputKey: "first", Order: 0},
		&models.StateMachineBinding{ID: "resp-state", ResponseConfigID: "resp-1", Name: "after", OutputKey: "after", Order: 5},
	)

	w := performPipelineRequest(r, http.MethodGet, "/operations/"+pipelineOpID+"/pipeline", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var got []string
	for _, s := range decodePipelineSteps(t, w.Body) {
		got = append(got, string(s.Type)+":"+admin.StepID(s))
		if s.Type == models.PipelineStepState && (s.State == nil || s.Order != s.State.Order) {
			t.Fatalf("state step = %+v", s)
		}
	}
	// Order first; ties run scripts, collections, then state machines.
	want := []string{"state:op-state-first", "script:op-script", "collection:op-collection", "state:op-state"}
	if len(got) != len(want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("steps = %v, want %v", got, want)
		}
	}

	w = performPipelineRequest(r, http.MethodGet, "/responses/resp-1/pipeline", "")
	if steps := decodePipelineSteps(t, w.Body); len(steps) != 1 || steps[0].Type != models.PipelineStepState {
		t.Fatalf("response steps = %+v", steps)
	}

	// Reorder: the state machine binding moves to the front.
	body := `[{"type":"state","id":"op-state"},{"type":"collection","id":"op-collection"},
		{"type":"script","id":"op-script"},{"type":"state","id":"op-state-first"}]`
	if w := performPipelineRequest(r, http.MethodPut, "/operations/"+pipelineOpID+"/pipeline/reorder", body); w.Code != http.StatusOK {
		t.Fatalf("reorder status=%d body=%s", w.Code, w.Body.String())
	}
	view := store.Catalog().View()
	for id, order := range map[string]int{"op-state": 0, "op-state-first": 30} {
		if b, _ := view.StateMachineBinding(id); b.Order != order {
			t.Errorf("%s order = %d, want %d", id, b.Order, order)
		}
	}

	// A binding of another scope is refused, and nothing changes.
	body = `[{"type":"state","id":"op-state-first"},{"type":"state","id":"resp-state"}]`
	if w := performPipelineRequest(r, http.MethodPut, "/operations/"+pipelineOpID+"/pipeline/reorder", body); w.Code != http.StatusNotFound {
		t.Fatalf("foreign binding status=%d body=%s", w.Code, w.Body.String())
	}
	if b, _ := store.Catalog().View().StateMachineBinding("op-state-first"); b.Order != 30 {
		t.Errorf("a refused reorder changed the order to %d", b.Order)
	}
}
