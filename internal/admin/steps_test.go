package admin

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/scripting"
	"github.com/prasenjit/go-virtual/internal/storage"
)

const echoScript = "def run(req):\n    return {\"id\": req.path(\"id\", \"\")}\n"

func newScriptService(t *testing.T) *Service {
	t.Helper()
	s := newService(t)
	s.scripts = scripting.NewScriptEngine(100)
	return s
}

func createScript(t *testing.T, s *Service) *models.Script {
	t.Helper()
	sc, err := s.CreateScript(context.Background(), models.ScriptInput{Name: "echo", Source: echoScript, Enabled: true})
	if err != nil {
		t.Fatalf("CreateScript: %v", err)
	}
	return sc
}

func TestScriptBindingCreateUpdate(t *testing.T) {
	ctx := context.Background()
	s := newScriptService(t)
	_, op := createPets(t, s)
	script := createScript(t, s)
	scope := models.OperationScope(op.ID)

	_, err := s.CreateBinding(ctx, scope, models.ScriptBindingInput{OutputKey: "x"})
	wantInvalid(t, err, "scriptId is required")
	_, err = s.CreateBinding(ctx, scope, models.ScriptBindingInput{ScriptID: script.ID})
	wantInvalid(t, err, "outputKey is required")
	_, err = s.CreateBinding(ctx, scope, models.ScriptBindingInput{ScriptID: "nope", OutputKey: "x"})
	wantInvalid(t, err, "script not found")
	_, err = s.CreateBinding(ctx, models.OperationScope("missing"), models.ScriptBindingInput{ScriptID: script.ID, OutputKey: "x"})
	if err == nil {
		t.Fatal("binding on a missing operation was accepted")
	}

	b, err := s.CreateBinding(ctx, scope, models.ScriptBindingInput{ScriptID: script.ID, OutputKey: "pet", Enabled: true})
	if err != nil {
		t.Fatalf("CreateBinding: %v", err)
	}
	if b.ScriptName != "echo" || b.OperationID != op.ID {
		t.Fatalf("binding = %+v", b)
	}

	key, order, off := "animal", 30, false
	got, err := s.UpdateBinding(ctx, &scope, b.ID, 0, BindingChange{OutputKey: &key, Order: &order, Enabled: &off})
	if err != nil {
		t.Fatalf("UpdateBinding: %v", err)
	}
	if got.OutputKey != "animal" || got.Order != 30 || got.Enabled {
		t.Fatalf("updated = %+v", got)
	}
	other := models.SpecScope(op.SpecID)
	_, err = s.UpdateBinding(ctx, &other, b.ID, 0, BindingChange{})
	wantNotFound(t, err)
	_, err = s.UpdateBinding(ctx, nil, "nope", 0, BindingChange{})
	wantNotFound(t, err)
	_, err = s.UpdateBinding(ctx, nil, b.ID, got.Rev+5, BindingChange{})
	if !errors.Is(err, catalog.ErrConflict) {
		t.Fatalf("stale rev: want RevisionConflict, got %v", err)
	}
}

func TestValidationCreateUpdate(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	spec, op := createPets(t, s)
	tree := &models.ConditionNode{Condition: &models.Condition{Source: models.SourceHeader, Key: "x-api-key", Operator: models.OpExists}}

	_, err := s.CreateValidation(ctx, models.OperationScope(op.ID), models.ValidationInput{ConditionTree: tree})
	wantInvalid(t, err, "name is required")
	_, err = s.CreateValidation(ctx, models.OperationScope(op.ID), models.ValidationInput{Name: "has key", ConditionTree: tree})
	wantInvalid(t, err, "name must match")

	rule, err := s.CreateValidation(ctx, models.OperationScope(op.ID), models.ValidationInput{
		Name: "auth", Enabled: true, ConditionTree: tree, OnFailure: map[string]string{"reason": "no key"},
	})
	if err != nil {
		t.Fatalf("CreateValidation: %v", err)
	}
	if rule.OperationID != op.ID || rule.OnFailure["reason"] != "no key" {
		t.Fatalf("rule = %+v", rule)
	}
	if _, err := s.CreateValidation(ctx, models.SpecScope(spec.ID), models.ValidationInput{Name: "global", Enabled: true, ConditionTree: tree}); err != nil {
		t.Fatalf("spec-scope validation: %v", err)
	}

	got, err := s.UpdateValidation(ctx, rule.ID, rule.Rev, models.ValidationInput{Name: "auth2", Order: 5, ConditionTree: tree})
	if err != nil {
		t.Fatalf("UpdateValidation: %v", err)
	}
	if got.Name != "auth2" || got.Order != 5 || got.Enabled {
		t.Fatalf("updated = %+v", got)
	}
	_, err = s.UpdateValidation(ctx, rule.ID, 0, models.ValidationInput{Name: "bad name", ConditionTree: tree})
	wantInvalid(t, err, "name must match")
	_, err = s.UpdateValidation(ctx, "nope", 0, models.ValidationInput{Name: "x", ConditionTree: tree})
	wantNotFound(t, err)
}

func TestMappingCreateUpdate(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	_, op := createPets(t, s)
	scope := models.OperationScope(op.ID)

	for _, tc := range []struct {
		in   models.CollectionMappingInput
		want string
	}{
		{models.CollectionMappingInput{OutputKey: "p", Operation: models.ColOpFindOne}, "collectionName is required"},
		{models.CollectionMappingInput{CollectionName: "pets", Operation: models.ColOpFindOne}, "outputKey is required"},
		{models.CollectionMappingInput{CollectionName: "pets", OutputKey: "p"}, "operation is required"},
	} {
		_, err := s.CreateMapping(ctx, scope, tc.in)
		wantInvalid(t, err, tc.want)
	}

	cm, err := s.CreateMapping(ctx, scope, models.CollectionMappingInput{
		CollectionName: "pets", Operation: models.ColOpFindOne, OutputKey: "pet", Enabled: true,
		FilterRules: []models.FieldMappingRule{{TargetField: "id", SourceType: "path", SourceKey: "id"}},
	})
	if err != nil {
		t.Fatalf("CreateMapping: %v", err)
	}
	if cm.DataRules == nil || len(cm.FilterRules) != 1 {
		t.Fatalf("mapping = %+v", cm)
	}

	got, err := s.UpdateMapping(ctx, cm.ID, cm.Rev, models.CollectionMappingInput{
		CollectionName: "animals", Operation: models.ColOpFindMany, OutputKey: "pets",
	})
	if err != nil {
		t.Fatalf("UpdateMapping: %v", err)
	}
	if got.CollectionName != "animals" || got.FilterRules == nil || got.Enabled {
		t.Fatalf("updated = %+v", got)
	}
	_, err = s.UpdateMapping(ctx, "nope", 0, models.CollectionMappingInput{})
	wantNotFound(t, err)
}

func createMachine(t *testing.T, s *Service, specID string) *models.StateMachine {
	t.Helper()
	m, err := s.CreateStateMachine(context.Background(), specID, orderMachine(), nil)
	if err != nil {
		t.Fatalf("CreateStateMachine: %v", err)
	}
	return m
}

func TestStateBindingCreateUpdate(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	spec, op := createPets(t, s)
	m := createMachine(t, s, spec.ID)
	scope := models.OperationScope(op.ID)

	in := StateBindingInput{
		Name: "read", MachineID: m.ID, OutputKey: "order", Mode: models.BindingModeQuery,
		InstanceKey: models.FieldMappingRule{SourceType: "path", SourceKey: "id"},
	}
	b, err := s.CreateStateBinding(ctx, scope, in)
	if err != nil {
		t.Fatalf("CreateStateBinding: %v", err)
	}
	if !b.Enabled || b.MachineID != m.ID {
		t.Fatalf("binding = %+v", b)
	}
	if _, err := s.CreateStateBinding(ctx, models.OperationScope("missing"), in); err == nil {
		t.Fatal("binding on a missing operation was accepted")
	}

	off := false
	in.Enabled, in.OutputKey = &off, "o"
	got, err := s.UpdateStateBinding(ctx, b.ID, b.Rev, in)
	if err != nil {
		t.Fatalf("UpdateStateBinding: %v", err)
	}
	if got.Enabled || got.OutputKey != "o" {
		t.Fatalf("updated = %+v", got)
	}
	in.Enabled = nil
	if got, err = s.UpdateStateBinding(ctx, b.ID, 0, in); err != nil || got.Enabled {
		t.Fatalf("enabled must be kept when left out: %+v %v", got, err)
	}
	_, err = s.UpdateStateBinding(ctx, "nope", 0, in)
	wantNotFound(t, err)
}

func TestReorderPipelineAndNextOrder(t *testing.T) {
	ctx := context.Background()
	s := newScriptService(t)
	spec, op := createPets(t, s)
	script := createScript(t, s)
	m := createMachine(t, s, spec.ID)
	scope := models.OperationScope(op.ID)

	if NextOrder(s.View(), scope) != 0 {
		t.Fatal("NextOrder of an empty scope must be 0")
	}
	b, _ := s.CreateBinding(ctx, scope, models.ScriptBindingInput{ScriptID: script.ID, OutputKey: "s", Order: 0, Enabled: true})
	v, _ := s.CreateValidation(ctx, scope, models.ValidationInput{Name: "v", Order: 10, Enabled: true,
		ConditionTree: &models.ConditionNode{Condition: &models.Condition{Source: models.SourceHeader, Key: "k", Operator: models.OpExists}}})
	cm, _ := s.CreateMapping(ctx, scope, models.CollectionMappingInput{CollectionName: "pets", Operation: models.ColOpFindOne, OutputKey: "c", Order: 20, Enabled: true})
	sb, err := s.CreateStateBinding(ctx, scope, StateBindingInput{Name: "st", MachineID: m.ID, OutputKey: "o", Mode: models.BindingModeQuery,
		InstanceKey: models.FieldMappingRule{SourceType: "path", SourceKey: "id"}, Order: 30})
	if err != nil || b == nil || v == nil || cm == nil {
		t.Fatalf("setup: %v", err)
	}
	if got := NextOrder(s.View(), scope); got != 40 {
		t.Fatalf("NextOrder = %d, want 40", got)
	}

	items := []models.PipelineReorderItem{
		{Type: models.PipelineStepState, ID: sb.ID},
		{Type: models.PipelineStepCollection, ID: cm.ID},
		{Type: models.PipelineStepValidation, ID: v.ID},
		{Type: models.PipelineStepScript, ID: b.ID},
	}
	if err := s.ReorderPipeline(ctx, scope, items); err != nil {
		t.Fatalf("ReorderPipeline: %v", err)
	}
	steps := PipelineSteps(s.View(), scope)
	if len(steps) != 4 || StepID(steps[0]) != sb.ID || StepID(steps[3]) != b.ID {
		t.Fatalf("order after reorder: %+v", steps)
	}

	for _, bad := range []models.PipelineReorderItem{
		{Type: models.PipelineStepScript, ID: "nope"},
		{Type: models.PipelineStepValidation, ID: "nope"},
		{Type: models.PipelineStepCollection, ID: "nope"},
		{Type: models.PipelineStepState, ID: "nope"},
	} {
		err := s.ReorderPipeline(ctx, scope, []models.PipelineReorderItem{bad})
		wantNotFound(t, err)
	}
	err = s.ReorderPipeline(ctx, scope, []models.PipelineReorderItem{{Type: "magic", ID: "x"}})
	wantInvalid(t, err, "unknown step type")
	// A failed reorder changes nothing.
	if steps := PipelineSteps(s.View(), scope); StepID(steps[0]) != sb.ID {
		t.Fatal("a refused reorder changed the order")
	}
}

func TestStepWarnings(t *testing.T) {
	ctx := context.Background()
	s := newScriptService(t)
	_, op := createPets(t, s)
	script := createScript(t, s)
	scope := models.OperationScope(op.ID)

	a, _ := s.CreateBinding(ctx, scope, models.ScriptBindingInput{ScriptID: script.ID, OutputKey: "dup", Enabled: true})
	if w := StepWarnings(s.View(), scope, a.ID); len(w) != 0 {
		t.Fatalf("no warnings expected, got %v", w)
	}
	b, _ := s.CreateBinding(ctx, scope, models.ScriptBindingInput{ScriptID: script.ID, OutputKey: "dup", Enabled: false})
	w := strings.Join(StepWarnings(s.View(), scope, b.ID), "\n")
	if !strings.Contains(w, "disabled") || !strings.Contains(w, "dup") {
		t.Fatalf("warnings = %q", w)
	}
}

func TestDeleteCascadesAndNotFound(t *testing.T) {
	ctx := context.Background()
	s := newScriptService(t)
	spec, op := createPets(t, s)
	script := createScript(t, s)
	b, _ := s.CreateBinding(ctx, models.OperationScope(op.ID), models.ScriptBindingInput{ScriptID: script.ID, OutputKey: "s", Enabled: true})
	cfg, err := s.CreateResponse(ctx, op.ID, models.ResponseConfigInput{Name: "ok"})
	if err != nil {
		t.Fatal(err)
	}

	removed, err := s.Delete(ctx, models.KindSpec, spec.ID, 0)
	if err != nil {
		t.Fatalf("Delete spec: %v", err)
	}
	if removed[0] != (storage.RecordRef{Kind: models.KindSpec, ID: spec.ID}) {
		t.Fatalf("first removed = %+v", removed[0])
	}
	seen := map[string]bool{}
	for _, r := range removed {
		seen[r.ID] = true
	}
	if !seen[b.ID] || !seen[cfg.ID] {
		t.Fatalf("cascade missed the binding or response: %+v", removed)
	}
	if _, ok := s.View().Script(script.ID); !ok {
		t.Fatal("deleting a spec must keep global scripts")
	}

	_, err = s.Delete(ctx, models.KindScript, "nope", 0)
	wantNotFound(t, err)
	var nf *NotFoundError
	if errors.As(err, &nf); nf.Msg != "script not found" {
		t.Fatalf("message = %q", nf.Msg)
	}
	if _, err := s.Delete(ctx, models.KindScript, script.ID, script.Rev+3); err == nil {
		t.Fatal("stale rev was accepted")
	}
	if _, err := s.Delete(ctx, models.KindScript, script.ID, 0); err != nil {
		t.Fatalf("Delete script: %v", err)
	}
}
