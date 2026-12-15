package admin

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/scripting"
)

func TestScriptCreateUpdate(t *testing.T) {
	ctx := context.Background()
	s := newScriptService(t)

	_, err := s.CreateScript(ctx, models.ScriptInput{Source: echoScript})
	wantInvalid(t, err, "name is required")
	_, err = s.CreateScript(ctx, models.ScriptInput{Name: "bad", Source: "def run(req):\n    return {"})
	var ce *CompileError
	if !errors.As(err, &ce) || ce.Error() == "" {
		t.Fatalf("want *CompileError, got %T %v", err, err)
	}

	sc := createScript(t, s)
	got, err := s.UpdateScript(ctx, sc.ID, sc.Rev, models.ScriptInput{Description: "echoes", Timeout: -1, Enabled: false})
	if err != nil {
		t.Fatalf("UpdateScript: %v", err)
	}
	if got.Name != "echo" || got.Source != echoScript || got.Description != "echoes" || got.Enabled {
		t.Fatalf("empty name/source must keep the stored ones: %+v", got)
	}
	got, err = s.UpdateScript(ctx, sc.ID, 0, models.ScriptInput{Name: "echo2", Timeout: 250})
	if err != nil || got.Name != "echo2" || got.Timeout != 250 {
		t.Fatalf("rename: %+v %v", got, err)
	}
	_, err = s.UpdateScript(ctx, sc.ID, 0, models.ScriptInput{Source: "def run(:"})
	if !errors.As(err, &ce) {
		t.Fatalf("want *CompileError on update, got %v", err)
	}
	_, err = s.UpdateScript(ctx, "nope", 0, models.ScriptInput{})
	wantNotFound(t, err)

	// Without a script engine source is refused, a name-only script is not.
	plain := newService(t)
	_, err = plain.CreateScript(ctx, models.ScriptInput{Name: "x", Source: echoScript})
	wantInvalid(t, err, "scripting is not available")
	if _, err := plain.CreateScript(ctx, models.ScriptInput{Name: "empty"}); err != nil {
		t.Fatalf("script without source: %v", err)
	}
}

func TestTestScript(t *testing.T) {
	ctx := context.Background()
	s := newScriptService(t)
	spec, _ := createPets(t, s)
	sc := createScript(t, s)
	createMachine(t, s, spec.ID)

	in := &scripting.ScriptInput{Path: map[string]string{"id": "7"}, Query: map[string]string{}, Header: map[string]string{}}
	res, err := s.TestScript(ctx, ScriptTest{ScriptID: sc.ID, Input: in})
	if err != nil || res.Error != nil {
		t.Fatalf("TestScript stored: %+v %v", res, err)
	}
	if out, _ := res.Output.(map[string]any); out["id"] != "7" {
		t.Fatalf("output = %#v", res.Output)
	}

	res, err = s.TestScript(ctx, ScriptTest{Source: "def run(req):\n    return {\"n\": 1}\n"})
	if err != nil || res.Error != nil || res.Output == nil {
		t.Fatalf("TestScript source: %+v %v", res, err)
	}

	res, err = s.TestScript(ctx, ScriptTest{Source: "def run(req):\n    fail(\"boom\")\n"})
	if err != nil || res.Error == nil || !strings.Contains(*res.Error, "boom") || res.Output != nil {
		t.Fatalf("a failing script reports its error: %+v %v", res, err)
	}

	src := "def run(req):\n    r = state_machine.send(\"order\", \"o-1\", \"pay\")\n    return {\"s\": r[\"_status\"]}\n"
	res, err = s.TestScript(ctx, ScriptTest{Source: src, SpecID: spec.ID})
	if err != nil || res.Error != nil {
		t.Fatalf("TestScript with machines: %+v %v", res, err)
	}
	if _, err := s.TestScript(ctx, ScriptTest{Source: src, SpecID: "nope"}); err == nil {
		t.Fatal("a missing specId was accepted")
	}

	_, err = s.TestScript(ctx, ScriptTest{ScriptID: "nope"})
	wantNotFound(t, err)
	_, err = s.TestScript(ctx, ScriptTest{})
	wantInvalid(t, err, "source is required")
	_, err = newService(t).TestScript(ctx, ScriptTest{Source: echoScript})
	wantInvalid(t, err, "scripting is not available")
}

func TestAIScenarioCreateUpdate(t *testing.T) {
	ctx := context.Background()
	s := newService(t)

	for _, tc := range []struct {
		sc   models.AIScenario
		want string
	}{
		{models.AIScenario{Name: "  "}, "name is required"},
		{models.AIScenario{Name: "x", StatusCode: 1000}, "invalid status code"},
		{models.AIScenario{Name: "x", Count: -1}, "count must be zero or greater"},
	} {
		_, err := s.CreateAIScenario(ctx, tc.sc)
		wantInvalid(t, err, tc.want)
	}

	sc, err := s.CreateAIScenario(ctx, models.AIScenario{Name: "  empty list ", Instructions: " return none ", StatusCode: 200, Enabled: true})
	if err != nil {
		t.Fatalf("CreateAIScenario: %v", err)
	}
	if sc.ID == "" || sc.Name != "empty list" || sc.Instructions != "return none" {
		t.Fatalf("scenario = %+v", sc)
	}
	if _, err := s.CreateAIScenario(ctx, models.AIScenario{Name: "EMPTY LIST"}); err == nil {
		t.Fatal("a duplicate name was accepted")
	}

	got, err := s.UpdateAIScenario(ctx, sc.ID, sc.Rev, models.AIScenario{Name: "server error", StatusCode: 500})
	if err != nil {
		t.Fatalf("UpdateAIScenario: %v", err)
	}
	if got.ID != sc.ID || !got.CreatedAt.Equal(sc.CreatedAt) || got.StatusCode != 500 {
		t.Fatalf("updated = %+v", got)
	}
	_, err = s.UpdateAIScenario(ctx, "nope", 0, models.AIScenario{Name: "x"})
	wantNotFound(t, err)
	_, err = s.UpdateAIScenario(ctx, sc.ID, 0, models.AIScenario{})
	wantInvalid(t, err, "name is required")
}
