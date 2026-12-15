package admin

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
)

const petsSpec = `openapi: 3.0.0
info:
  title: Pets
  version: "1"
paths:
  /pets:
    get:
      operationId: listPets
      responses:
        "200":
          description: ok
  /pets/{id}:
    get:
      operationId: getPet
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: string
      responses:
        "200":
          description: ok
        "404":
          description: missing
`

func newService(t *testing.T) *Service {
	t.Helper()
	return New(Config{Catalog: catalogtest.NewCatalog(t)})
}

func createPets(t *testing.T, s *Service) (*models.Spec, *models.Operation) {
	t.Helper()
	spec, err := s.CreateSpec(context.Background(), models.SpecInput{Name: "pets", Content: petsSpec, BasePath: "/api"})
	if err != nil {
		t.Fatalf("CreateSpec: %v", err)
	}
	for _, op := range s.View().Operations(spec.ID) {
		if op.Path == "/pets/{id}" {
			return spec, op
		}
	}
	t.Fatal("GET /pets/{id} not derived")
	return nil, nil
}

func wantInvalid(t *testing.T, err error, contains string) {
	t.Helper()
	var inv *InvalidError
	if !errors.As(err, &inv) {
		t.Fatalf("want *InvalidError, got %T %v", err, err)
	}
	if !strings.Contains(inv.Error(), contains) {
		t.Fatalf("error %q does not contain %q", inv.Error(), contains)
	}
}

func wantNotFound(t *testing.T, err error) {
	t.Helper()
	var nf *NotFoundError
	if !errors.As(err, &nf) {
		t.Fatalf("want *NotFoundError, got %T %v", err, err)
	}
}

func TestCreateSpec(t *testing.T) {
	s := newService(t)
	spec, op := createPets(t, s)
	if spec.Name != "pets" || spec.BasePath != "/api" {
		t.Errorf("name/basePath = %q/%q", spec.Name, spec.BasePath)
	}
	if spec.EnabledTags == nil {
		t.Error("EnabledTags is nil; want an empty list")
	}
	if spec.Rev == 0 {
		t.Error("Rev not set")
	}
	if op.FullPath != "/api/pets/{id}" {
		t.Errorf("FullPath = %q", op.FullPath)
	}
	if got := len(s.View().Operations(spec.ID)); got != 2 {
		t.Errorf("operations = %d, want 2", got)
	}
}

func TestCreateSpecRefusesBadContent(t *testing.T) {
	s := newService(t)
	_, err := s.CreateSpec(context.Background(), models.SpecInput{Content: "not: [openapi"})
	wantInvalid(t, err, "Invalid OpenAPI spec")
	if n := len(s.View().Specs()); n != 0 {
		t.Errorf("specs = %d, want 0", n)
	}
}

func TestUpdateSpecModePolicy(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	spec, _ := createPets(t, s)

	proxyOn := models.ModePolicy{Proxy: models.ConditionalModeConfig{Enabled: true}}
	_, err := s.UpdateSpec(ctx, spec.ID, 0, models.SpecUpdate{ModePolicy: &proxyOn})
	wantInvalid(t, err, "backendUri must be set")

	uri := "http://backend.test"
	got, err := s.UpdateSpec(ctx, spec.ID, 0, models.SpecUpdate{BackendURI: &uri, ModePolicy: &proxyOn})
	if err != nil {
		t.Fatalf("UpdateSpec: %v", err)
	}
	if !got.EffectiveModePolicy().Proxy.Enabled {
		t.Error("proxy not enabled")
	}

	empty := ""
	got, err = s.UpdateSpec(ctx, spec.ID, 0, models.SpecUpdate{BackendURI: &empty})
	if err != nil {
		t.Fatalf("UpdateSpec: %v", err)
	}
	if got.EffectiveModePolicy().Proxy.Enabled {
		t.Error("clearing backendUri left proxy enabled")
	}

	aiOn := models.ModePolicy{AI: models.ConditionalModeConfig{Enabled: true}}
	_, err = s.UpdateSpec(ctx, spec.ID, 0, models.SpecUpdate{ModePolicy: &aiOn})
	wantInvalid(t, err, "must be configured before enabling AI mode")

	bad := models.ModePolicy{Proxy: models.ConditionalModeConfig{Conditions: []models.Condition{{Source: "nope", Operator: "eq", Key: "k"}}}}
	_, err = s.UpdateSpec(ctx, spec.ID, 0, models.SpecUpdate{ModePolicy: &bad})
	wantInvalid(t, err, "invalid proxy conditions")
}

func TestUpdateSpecRevision(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	spec, _ := createPets(t, s)
	name := "renamed"
	updated, err := s.UpdateSpec(ctx, spec.ID, spec.Rev, models.SpecUpdate{Name: &name})
	if err != nil {
		t.Fatalf("UpdateSpec: %v", err)
	}
	if updated.Rev == spec.Rev {
		t.Error("rev did not change")
	}
	if _, err := s.UpdateSpec(ctx, spec.ID, spec.Rev, models.SpecUpdate{Name: &name}); !errors.Is(err, catalog.ErrConflict) {
		t.Fatalf("stale rev: got %v, want ErrConflict", err)
	}
	_, err = s.UpdateSpec(ctx, "missing", 0, models.SpecUpdate{Name: &name})
	wantNotFound(t, err)
}

func TestDeleteSpecCascades(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	spec, op := createPets(t, s)
	cfg, err := s.CreateResponse(ctx, op.ID, models.ResponseConfigInput{Name: "ok"})
	if err != nil {
		t.Fatalf("CreateResponse: %v", err)
	}
	if err := s.DeleteSpec(ctx, spec.ID, 0); err != nil {
		t.Fatalf("DeleteSpec: %v", err)
	}
	if _, ok := s.View().Response(cfg.ID); ok {
		t.Error("response survived its spec")
	}
	wantNotFound(t, s.DeleteSpec(ctx, spec.ID, 0))
}

func TestCreateResponseDefaults(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	_, op := createPets(t, s)

	cfg, err := s.CreateResponse(ctx, op.ID, models.ResponseConfigInput{Name: "ok", Tag: "  "})
	if err != nil {
		t.Fatalf("CreateResponse: %v", err)
	}
	if cfg.Tag != models.DefaultTagName || cfg.StatusCode != 200 || cfg.Headers == nil || cfg.Conditions == nil || cfg.Kind != models.ResponseKindManual {
		t.Errorf("defaults not applied: %+v", cfg)
	}

	_, err = s.CreateResponse(ctx, "missing", models.ResponseConfigInput{Name: "x"})
	wantNotFound(t, err)

	_, err = s.CreateResponse(ctx, op.ID, models.ResponseConfigInput{Name: "c", Kind: models.ResponseKindCollection})
	wantInvalid(t, err, "collectionResponse is required")
	var inv *InvalidError
	if errors.As(err, &inv); len(inv.Fields) == 0 {
		t.Error("collection problems not listed in Fields")
	}
}

func TestUpdateResponse(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	_, op := createPets(t, s)
	cfg, err := s.CreateResponse(ctx, op.ID, models.ResponseConfigInput{Name: "ok"})
	if err != nil {
		t.Fatalf("CreateResponse: %v", err)
	}

	status, tag := 404, ""
	got, err := s.UpdateResponse(ctx, cfg.ID, cfg.Rev, models.ResponseConfigUpdate{StatusCode: &status, Tag: &tag})
	if err != nil {
		t.Fatalf("UpdateResponse: %v", err)
	}
	if got.StatusCode != 404 || got.Tag != models.DefaultTagName {
		t.Errorf("got status %d tag %q", got.StatusCode, got.Tag)
	}

	_, err = s.UpdateResponse(ctx, cfg.ID, 0, models.ResponseConfigUpdate{CollectionResponse: &models.CollectionResponseConfig{}})
	wantInvalid(t, err, "only be updated on a response created with kind")

	if _, err := s.UpdateResponse(ctx, cfg.ID, cfg.Rev, models.ResponseConfigUpdate{StatusCode: &status}); !errors.Is(err, catalog.ErrConflict) {
		t.Fatalf("stale rev: got %v, want ErrConflict", err)
	}
}

func TestCloneResponse(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	_, op := createPets(t, s)
	src, err := s.CreateResponse(ctx, op.ID, models.ResponseConfigInput{
		Name: "src",
		Conditions: []models.Condition{
			{Source: models.SourcePath, Key: "id", Operator: models.OpEquals, Value: "1"},
			{Source: models.SourceSignature, Operator: models.OpEquals, Value: "abc"},
		},
		Headers: map[string]string{"X-A": "1"},
	})
	if err != nil {
		t.Fatalf("CreateResponse: %v", err)
	}
	if err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		if err := tx.Insert(&models.Script{ID: "s1", Name: "s1", Source: "result = {}", Enabled: true}); err != nil {
			return err
		}
		return tx.Insert(&models.ScriptBinding{ID: "b1", ResponseConfigID: src.ID, ScriptID: "s1", OutputKey: "out", Enabled: true})
	}); err != nil {
		t.Fatalf("seed binding: %v", err)
	}

	_, err = s.CloneResponse(ctx, "missing", "")
	wantNotFound(t, err)
	_, err = s.CloneResponse(ctx, src.ID, "")
	wantInvalid(t, err, "name is required")

	clone, err := s.CloneResponse(ctx, src.ID, "copy")
	if err != nil {
		t.Fatalf("CloneResponse: %v", err)
	}
	if clone.ID == src.ID || clone.Name != "copy" || clone.Origin != models.ResponseOriginManual {
		t.Errorf("clone = %+v", clone)
	}
	if len(clone.Conditions) != 1 || clone.Conditions[0].Source != models.SourcePath {
		t.Errorf("signature condition not stripped: %+v", clone.Conditions)
	}
	bindings := s.View().Bindings(models.ResponseScope(clone.ID))
	if len(bindings) != 1 || bindings[0].ID == "b1" {
		t.Errorf("bindings not copied under a new ID: %+v", bindings)
	}
}

func TestValidateTagList(t *testing.T) {
	s := newService(t)
	got, err := s.ValidateTagList([]string{" Default ", ""})
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := s.ValidateTagList([]string{"nope"}); err == nil {
		t.Fatal("unknown tag accepted")
	}
}

func TestAsInvalidKeepsClassifiedErrors(t *testing.T) {
	nf := NotFound("x")
	if asInvalid(nf) != nf {
		t.Error("NotFoundError rewrapped")
	}
	if !errors.Is(asInvalid(catalog.ErrConflict), catalog.ErrConflict) {
		t.Error("ErrConflict rewrapped")
	}
	wantInvalid(t, asInvalid(errors.New("plain")), "plain")
}
