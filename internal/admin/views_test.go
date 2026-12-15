package admin

import (
	"context"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

func TestConfigureSpecKeepsOtherModeHalf(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	spec, _ := createPets(t, s)
	uri := "http://backend.test"
	cond := []models.Condition{{Source: models.SourceHeader, Key: "x-proxy", Operator: models.OpExists}}
	got, err := s.ConfigureSpec(ctx, spec.ID, 0, SpecConfig{
		SpecUpdate: models.SpecUpdate{BackendURI: &uri},
		Proxy:      &models.ConditionalModeConfig{Enabled: true, Conditions: cond},
	})
	if err != nil {
		t.Fatalf("ConfigureSpec: %v", err)
	}
	policy := got.EffectiveModePolicy()
	if !policy.Proxy.Enabled || len(policy.Proxy.Conditions) != 1 || policy.AI.Enabled {
		t.Fatalf("policy = %+v", policy)
	}

	// Replacing the AI half (off) keeps the proxy half.
	got, err = s.ConfigureSpec(ctx, spec.ID, 0, SpecConfig{AI: &models.ConditionalModeConfig{}})
	if err != nil {
		t.Fatalf("ConfigureSpec: %v", err)
	}
	if p := got.EffectiveModePolicy(); !p.Proxy.Enabled || len(p.Proxy.Conditions) != 1 {
		t.Fatalf("proxy half lost: %+v", p)
	}

	tags := []string{"nope"}
	_, err = s.ConfigureSpec(ctx, spec.ID, 0, SpecConfig{EnabledTags: &tags})
	wantInvalid(t, err, `tag "nope" not found`)
}

func TestOperationViewEffectivePipeline(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	spec, op := createPets(t, s)
	cfg, err := s.CreateResponse(ctx, op.ID, models.ResponseConfigInput{Name: "ok", Priority: 5, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.CreateResponse(ctx, op.ID, models.ResponseConfigInput{Name: "first", Priority: 0, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		if err := tx.Insert(&models.Script{ID: "s1", Name: "s1", Source: "result = {}", Enabled: true}); err != nil {
			return err
		}
		for _, b := range []*models.ScriptBinding{
			{ID: "bs", SpecID: spec.ID, ScriptID: "s1", OutputKey: "spec", Enabled: true},
			{ID: "bo", OperationID: op.ID, ScriptID: "s1", OutputKey: "op", Enabled: true},
			{ID: "br", ResponseConfigID: cfg.ID, ScriptID: "s1", OutputKey: "resp", Enabled: true},
		} {
			if err := tx.Insert(b); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	v, err := s.OperationView(op.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Responses) != 2 || v.Responses[0].ID != first.ID {
		t.Errorf("responses not in priority order: %+v", v.Responses)
	}
	if len(v.Pipeline.Spec) != 1 || len(v.Pipeline.Operation) != 1 || len(v.Pipeline.Responses[cfg.ID]) != 1 {
		t.Errorf("pipeline = %+v", v.Pipeline)
	}
	if len(v.Parameters) != 1 || v.Parameters[0].Name != "id" || len(v.SpecResponses) != 2 {
		t.Errorf("spec detail: params %+v responses %+v", v.Parameters, v.SpecResponses)
	}
	if _, err := s.OperationView("nope"); err == nil {
		t.Error("unknown operation accepted")
	}

	// A condition may read operation-scope output, but not the response's own.
	cfg.Conditions = []models.Condition{
		{Source: models.SourceScriptOutput, Key: "op.ok", Operator: models.OpExists},
		{Source: models.SourceScriptOutput, Key: "resp.ok", Operator: models.OpExists},
	}
	cfg.Body = `{{.Script.resp.x}} {{.Script.other.y}}`
	warnings := strings.Join(s.ResponseWarnings(s.View(), cfg), "\n")
	if strings.Contains(warnings, `"op.ok"`) || !strings.Contains(warnings, `"resp.ok"`) {
		t.Errorf("condition warnings wrong:\n%s", warnings)
	}
	if strings.Contains(warnings, ".Script.resp") || !strings.Contains(warnings, ".Script.other") {
		t.Errorf("template warnings wrong:\n%s", warnings)
	}
}

func TestDuplicatePriorityWarning(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	_, op := createPets(t, s)
	a, _ := s.CreateResponse(ctx, op.ID, models.ResponseConfigInput{Name: "a", Enabled: true})
	if _, err := s.CreateResponse(ctx, op.ID, models.ResponseConfigInput{Name: "b", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if w := strings.Join(s.ResponseWarnings(s.View(), a), "\n"); !strings.Contains(w, "only one of them can ever match") {
		t.Errorf("warnings = %s", w)
	}
}

func TestSpecWarnings(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	spec, _ := createPets(t, s)
	off := false
	got, err := s.UpdateSpec(ctx, spec.ID, 0, models.SpecUpdate{Enabled: &off, UseExampleFallback: &off})
	if err != nil {
		t.Fatal(err)
	}
	w := strings.Join(s.SpecWarnings(s.View(), got), "\n")
	if !strings.Contains(w, "is disabled") || !strings.Contains(w, "2 operation(s) have no response config") {
		t.Errorf("warnings = %s", w)
	}
}
