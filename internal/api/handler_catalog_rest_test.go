package api

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
)

func TestMappingRevisionChecks(t *testing.T) {
	a := newAPIClient(t, catalogtest.NewCatalog(t))
	specID, _ := createRevSpec(t, a)
	opID := catalogtest.OpID(specID, "GET", "/items")

	created := a.expect(a.do("POST", "/operations/"+opID+"/mappings", `{"name":"m","collectionName":"c","operation":"find-many","outputKey":"m","enabled":true}`, ""), http.StatusCreated)
	id, rev := created["id"].(string), revOf(t, created)

	a.expect(a.do("PUT", "/mappings/"+id, `{"name":"m2","collectionName":"c","operation":"find-many","outputKey":"m"}`, quoted(rev)), http.StatusOK)
	a.expect(a.do("PUT", "/mappings/"+id, `{"name":"m3","collectionName":"c","operation":"find-many","outputKey":"m","rev":`+strconv.FormatInt(rev, 10)+`}`, ""), http.StatusConflict)
	a.expect(a.do("DELETE", "/mappings/"+id, "", quoted(rev)), http.StatusConflict)

	got := a.expect(a.do("GET", "/mappings/"+id, "", ""), http.StatusOK)
	if got["name"] != "m2" {
		t.Fatalf("name = %v, want m2", got["name"])
	}
	a.expect(a.do("DELETE", "/mappings/"+id, "", quoted(revOf(t, got))), http.StatusNoContent)
	a.expect(a.do("GET", "/mappings/"+id, "", ""), http.StatusNotFound)
}

// Mappings on a response config: created, listed, and checked for input and target.
func TestResponseMappings(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	a := newAPIClient(t, cat)
	specID, _ := createRevSpec(t, a)
	opID := catalogtest.OpID(specID, "GET", "/items")
	resp := a.expect(a.do("POST", "/operations/"+opID+"/responses", `{"name":"r","statusCode":200}`, ""), http.StatusCreated)
	path := "/operations/" + opID + "/responses/" + resp["id"].(string) + "/mappings"

	a.expect(a.do("POST", path, `{"collectionName":"c","operation":"find-one","outputKey":"o"}`, ""), http.StatusCreated)
	a.expect(a.do("POST", path, `{"collectionName":"c","operation":"find-one"}`, ""), http.StatusBadRequest)
	a.expect(a.do("POST", "/operations/"+opID+"/responses/nope/mappings", `{"collectionName":"c","operation":"find-one","outputKey":"o"}`, ""), http.StatusNotFound)
	if list := cat.View().Mappings(models.ResponseScope(resp["id"].(string))); len(list) != 1 {
		t.Fatalf("response mappings = %d, want 1", len(list))
	}
}

func TestValidationRevisionChecks(t *testing.T) {
	a := newAPIClient(t, catalogtest.NewCatalog(t))
	specID, _ := createRevSpec(t, a)

	created := a.expect(a.do("POST", "/specs/"+specID+"/validations", `{"name":"auth","enabled":true}`, ""), http.StatusCreated)
	id, rev := created["id"].(string), revOf(t, created)

	a.expect(a.do("PUT", "/validations/"+id, `{"name":"auth2"}`, quoted(rev)), http.StatusOK)
	a.expect(a.do("PUT", "/validations/"+id, `{"name":"auth3","rev":`+strconv.FormatInt(rev, 10)+`}`, ""), http.StatusConflict)
	a.expect(a.do("PUT", "/validations/"+id, `{"name":"not valid"}`, ""), http.StatusBadRequest)
	a.expect(a.do("DELETE", "/validations/"+id+"?rev="+strconv.FormatInt(rev, 10), "", ""), http.StatusConflict)

	list := a.do("GET", "/specs/"+specID+"/validations", "", "")
	a.expect(list, http.StatusOK)
	a.expect(a.do("DELETE", "/validations/"+id, "", ""), http.StatusNoContent)
	a.expect(a.do("GET", "/validations/"+id, "", ""), http.StatusNotFound)
	a.expect(a.do("GET", "/operations/nope/validations", "", ""), http.StatusNotFound)
}

func TestAIScenarioRevisionChecks(t *testing.T) {
	a := newAPIClient(t, catalogtest.NewCatalog(t))

	created := a.expect(a.do("POST", "/ai-scenarios", `{"scenario":{"name":"slow","enabled":true}}`, ""), http.StatusCreated)
	scenario := created["scenario"].(map[string]any)
	id, rev := scenario["id"].(string), revOf(t, scenario)

	// Names are unique, ignoring case.
	a.expect(a.do("POST", "/ai-scenarios", `{"scenario":{"name":"SLOW"}}`, ""), http.StatusBadRequest)
	a.expect(a.do("POST", "/ai-scenarios", `{"scenario":{"name":"x","statusCode":1000}}`, ""), http.StatusBadRequest)

	a.expect(a.do("PUT", "/ai-scenarios/"+id, `{"scenario":{"name":"slower"}}`, quoted(rev)), http.StatusOK)
	a.expect(a.do("PUT", "/ai-scenarios/"+id, `{"scenario":{"name":"slowest","rev":`+strconv.FormatInt(rev, 10)+`}}`, ""), http.StatusConflict)
	a.expect(a.do("DELETE", "/ai-scenarios/"+id, "", quoted(rev)), http.StatusConflict)
	a.expect(a.do("DELETE", "/ai-scenarios/"+id, "", ""), http.StatusOK)
	a.expect(a.do("DELETE", "/ai-scenarios/"+id, "", ""), http.StatusNotFound)
}

// Deleting a tag moves its responses to the default tag and takes it out of
// every spec's enabled tags, in the same transaction.
func TestTagLifecycleThroughCatalog(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	a := newAPIClient(t, cat)
	specID, _ := createRevSpec(t, a)
	opID := catalogtest.OpID(specID, "GET", "/items")

	tag := a.expect(a.do("POST", "/tags", `{"name":"Slow","description":"d"}`, ""), http.StatusCreated)
	if tag["name"] != "slow" {
		t.Fatalf("tag name = %v, want the normalised slow", tag["name"])
	}
	a.expect(a.do("POST", "/tags", `{"name":"slow"}`, ""), http.StatusBadRequest)
	rev := revOf(t, tag)
	a.expect(a.do("PUT", "/tags/slow", `{"description":"d2"}`, quoted(rev)), http.StatusOK)
	a.expect(a.do("PUT", "/tags/slow", `{"description":"d3"}`, quoted(rev)), http.StatusConflict)

	resp := a.expect(a.do("POST", "/operations/"+opID+"/responses", `{"name":"r","statusCode":200,"tag":"slow"}`, ""), http.StatusCreated)
	a.expect(a.do("PUT", "/specs/"+specID+"/tags", `{"tags":["slow"]}`, ""), http.StatusOK)
	if s, _ := cat.View().Spec(specID); len(s.EnabledTags) != 1 || s.EnabledTags[0] != "slow" {
		t.Fatalf("spec enables %v, want [slow]", s.EnabledTags)
	}

	a.expect(a.do("DELETE", "/tags/slow", "", quoted(rev)), http.StatusConflict)
	a.expect(a.do("DELETE", "/tags/slow", "", ""), http.StatusOK)
	a.expect(a.do("DELETE", "/tags/slow", "", ""), http.StatusNotFound)
	a.expect(a.do("DELETE", "/tags/"+models.DefaultTagName, "", ""), http.StatusBadRequest)

	view := cat.View()
	if r, _ := view.Response(resp["id"].(string)); r.Tag != models.DefaultTagName {
		t.Errorf("response tag = %q, want the default", r.Tag)
	}
	if s, _ := view.Spec(specID); len(s.EnabledTags) != 0 {
		t.Errorf("spec still enables %v", s.EnabledTags)
	}
}

func TestIntegrityReport(t *testing.T) {
	ctx := t.Context()
	b := storage.NewMemoryBackend()
	bad := storage.Record{Kind: models.KindScriptBinding, ID: "bad", Rev: 1, Data: []byte(`{"id":"bad","scriptId":"missing","specId":"x"}`)}
	if err := b.Commit(ctx, []storage.Mutation{storage.PutMutation(bad, 0)}); err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(ctx, b, catalog.Options{AllowInvalid: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cat.Close() })

	a := newAPIClient(t, cat)
	got := a.expect(a.do("GET", "/system/integrity", "", ""), http.StatusOK)
	problems, _ := got["problems"].([]any)
	if got["ok"] != false || len(problems) != 1 || got["readOnly"] != false {
		t.Fatalf("integrity = %v", got)
	}
	if p := problems[0].(map[string]any); p["id"] != "bad" || p["kind"] != string(models.KindScriptBinding) || p["error"] == "" {
		t.Fatalf("problem = %v", p)
	}

	clean := newAPIClient(t, catalogtest.NewCatalog(t))
	if got := clean.expect(clean.do("GET", "/system/integrity", "", ""), http.StatusOK); got["ok"] != true {
		t.Fatalf("clean integrity = %v", got)
	}
}
