package catalog_test

import (
	"errors"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
)

func TestLegacyStoreReadsReturnCopies(t *testing.T) {
	s := catalogtest.NewLegacyStore(t)
	catalogtest.AddSpec(t, s, &models.Spec{ID: "s1", Name: "Pets", Enabled: true})

	got, err := s.GetSpec("s1")
	if err != nil {
		t.Fatal(err)
	}
	got.Name = "changed"
	again, _ := s.GetSpec("s1")
	if again.Name != "Pets" {
		t.Fatalf("changing a read value changed the store: %q", again.Name)
	}
	if again.Rev != 1 {
		t.Fatalf("rev = %d, want 1", again.Rev)
	}
}

func TestLegacyStoreNotFound(t *testing.T) {
	s := catalogtest.NewLegacyStore(t)
	checks := map[string]error{}
	_, checks["spec"] = s.GetSpec("x")
	_, checks["operation"] = s.GetOperation("x")
	_, checks["response"] = s.GetResponseConfig("x")
	_, checks["script"] = s.GetScript("x")
	_, checks["tag"] = s.GetTag("x")
	checks["update spec"] = s.UpdateSpec(&models.Spec{ID: "x", Content: catalogtest.SpecContent()})
	checks["delete script"] = s.DeleteScript("x")
	for name, err := range checks {
		if !errors.Is(err, catalog.ErrNotFound) {
			t.Errorf("%s: err = %v, want ErrNotFound", name, err)
		}
	}
}

func TestLegacyStoreOperationsAreDerived(t *testing.T) {
	s := catalogtest.NewLegacyStore(t)
	opID := catalogtest.AddOp(t, s, "s1", "GET", "/pets")

	// An operation the content does not define cannot be created.
	err := s.CreateOperation(&models.Operation{ID: "made-up", SpecID: "s1", Method: "GET", Path: "/other"})
	if !errors.Is(err, catalog.ErrInvalid) {
		t.Fatalf("CreateOperation(made-up): err = %v, want ErrInvalid", err)
	}

	// UpdateOperation stores the signature config as operation settings.
	op, _ := s.GetOperation(opID)
	yes := true
	op.SignatureConfig = &models.SignatureConfig{IncludeBody: &yes}
	if err := s.UpdateOperation(op); err != nil {
		t.Fatal(err)
	}
	stored, _ := s.GetOperation(opID)
	if stored.SignatureConfig == nil || stored.SignatureConfig.IncludeBody == nil {
		t.Fatalf("signature config not stored: %+v", stored.SignatureConfig)
	}

	// Clearing it, or deleting the operation, removes the settings only.
	if err := s.DeleteOperation(opID); err != nil {
		t.Fatal(err)
	}
	stored, err = s.GetOperation(opID)
	if err != nil || stored.SignatureConfig != nil {
		t.Fatalf("after DeleteOperation: %+v, %v", stored, err)
	}
	if all, _ := s.GetAllOperations(); len(all) != 1 {
		t.Fatalf("GetAllOperations = %d operations, want 1", len(all))
	}
}

func TestLegacyStoreUpdateTagRenamesReferences(t *testing.T) {
	s := catalogtest.NewLegacyStore(t)
	opID := catalogtest.AddOp(t, s, "s1", "GET", "/pets")
	if err := s.CreateTag(&models.Tag{Name: "old"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateResponseConfig(&models.ResponseConfig{ID: "r1", OperationID: opID, Tag: "old", StatusCode: 200}); err != nil {
		t.Fatal(err)
	}
	spec, _ := s.GetSpec("s1")
	spec.EnabledTags = []string{"old"}
	if err := s.UpdateSpec(spec); err != nil {
		t.Fatal(err)
	}

	if err := s.UpdateTag("old", &models.Tag{Name: "new", Description: "renamed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetTag("old"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("old tag still there: %v", err)
	}
	if tag, _ := s.GetTag("new"); tag == nil || tag.Description != "renamed" {
		t.Errorf("new tag = %+v", tag)
	}
	if r, _ := s.GetResponseConfig("r1"); r.Tag != "new" {
		t.Errorf("response tag = %q", r.Tag)
	}
	if sp, _ := s.GetSpec("s1"); len(sp.EnabledTags) != 1 || sp.EnabledTags[0] != "new" {
		t.Errorf("spec tags = %v", sp.EnabledTags)
	}
}

func TestLegacyStoreCascadeMethods(t *testing.T) {
	s := catalogtest.NewLegacyStore(t)
	opID := catalogtest.AddOp(t, s, "s1", "GET", "/pets")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.CreateScript(&models.Script{ID: "sc", Name: "sc", Source: "def run(req): return 1"}))
	must(s.CreateResponseConfig(&models.ResponseConfig{ID: "r1", OperationID: opID, StatusCode: 200}))
	must(s.CreateScriptBinding(&models.ScriptBinding{ID: "b1", OperationID: opID, ScriptID: "sc", OutputKey: "a"}))
	must(s.CreateScriptBinding(&models.ScriptBinding{ID: "b2", ResponseConfigID: "r1", ScriptID: "sc", OutputKey: "b"}))
	must(s.CreateCollectionMapping(&models.CollectionMapping{ID: "m1", ResponseConfigID: "r1", CollectionName: "c", Operation: models.ColOpFindOne, OutputKey: "m"}))

	must(s.DeleteScriptBindingsByScript("sc"))
	if b, _ := s.GetScriptBindings(opID); len(b) != 0 {
		t.Errorf("operation bindings left: %d", len(b))
	}
	if b, _ := s.GetResponseScriptBindings("r1"); len(b) != 0 {
		t.Errorf("response bindings left: %d", len(b))
	}

	// Deleting the responses of an operation cascades to their mappings.
	must(s.DeleteResponseConfigsByOperation(opID))
	if _, err := s.GetCollectionMapping("m1"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("mapping survived its response: %v", err)
	}
}

func TestLegacyStoreValidationRuleReturnsStoredCopy(t *testing.T) {
	s := catalogtest.NewLegacyStore(t)
	catalogtest.AddOp(t, s, "s1", "GET", "/pets")
	in := &models.ValidationRule{ID: "v1", SpecID: "s1", Name: "auth"}
	out, err := s.CreateValidationRule(in)
	if err != nil {
		t.Fatal(err)
	}
	if out == in || out.Rev != 1 {
		t.Fatalf("CreateValidationRule returned %p (rev %d); want a copy at rev 1", out, out.Rev)
	}
}
