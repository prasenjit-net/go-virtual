package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/storage"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

// apiClient sends requests through the full admin router.
type apiClient struct {
	t   *testing.T
	h   http.Handler
	cat *catalog.Catalog
}

func newAPIClient(t *testing.T, cat *catalog.Catalog) *apiClient {
	t.Helper()
	collector, traces := stats.NewCollector(), tracing.NewService(10)
	r := NewRouter(RouterConfig{
		Catalog:        cat,
		StatsCollector: collector,
		TracingService: traces,
		ProxyEngine:    proxy.NewEngine(cat, collector, traces),
	})
	return &apiClient{t: t, h: r.Handler(), cat: cat}
}

// do sends a request; ifMatch, when not empty, is sent as If-Match.
func (a *apiClient) do(method, path, body, ifMatch string) *httptest.ResponseRecorder {
	a.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "/_api"+path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	w := httptest.NewRecorder()
	a.h.ServeHTTP(w, req)
	return w
}

// expect fails unless w has the status, and returns its JSON object body.
func (a *apiClient) expect(w *httptest.ResponseRecorder, status int) map[string]any {
	a.t.Helper()
	if w.Code != status {
		a.t.Fatalf("got %d, want %d: %s", w.Code, status, w.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func revOf(t *testing.T, body map[string]any) int64 {
	t.Helper()
	rev, ok := body["rev"].(float64)
	if !ok {
		t.Fatalf("no rev in %v", body)
	}
	return int64(rev)
}

func quoted(rev int64) string { return strconv.Quote(strconv.FormatInt(rev, 10)) }

const revSpecContent = `{"openapi":"3.0.3","info":{"title":"Rev","version":"1"},"paths":{"/items":{"get":{"responses":{"200":{"description":"ok"}}}}}}`

func createRevSpec(t *testing.T, a *apiClient) (id string, rev int64) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": "Rev", "content": revSpecContent, "basePath": "/rev"})
	w := a.do("POST", "/specs", string(body), "")
	created := a.expect(w, http.StatusCreated)
	if w.Header().Get("ETag") != quoted(revOf(t, created)) {
		t.Fatalf("ETag %q does not match rev %v", w.Header().Get("ETag"), created["rev"])
	}
	return created["id"].(string), revOf(t, created)
}

// A write based on an old revision fails with 409 and the current revision;
// one based on the current revision, or sending none, succeeds.
func TestSpecRevisionChecks(t *testing.T) {
	a := newAPIClient(t, catalogtest.NewCatalog(t))
	id, rev := createRevSpec(t, a)

	updated := a.expect(a.do("PUT", "/specs/"+id, `{"name":"v2","rev":`+strconv.FormatInt(rev, 10)+`}`, ""), http.StatusOK)
	newRev := revOf(t, updated)
	if newRev != rev+1 {
		t.Fatalf("rev after update = %d, want %d", newRev, rev+1)
	}

	// Stale, in the body and in If-Match.
	conflict := a.expect(a.do("PUT", "/specs/"+id, `{"name":"lost","rev":`+strconv.FormatInt(rev, 10)+`}`, ""), http.StatusConflict)
	if revOf(t, conflict) != newRev {
		t.Fatalf("409 reports rev %v, want %d", conflict["rev"], newRev)
	}
	a.expect(a.do("PUT", "/specs/"+id+"/tracing", `{"enabled":true}`, quoted(rev)), http.StatusConflict)

	// Current revision in If-Match, then no revision at all.
	a.expect(a.do("PUT", "/specs/"+id+"/tracing", `{"enabled":true}`, quoted(newRev)), http.StatusOK)
	a.expect(a.do("PUT", "/specs/"+id, `{"name":"last write wins"}`, ""), http.StatusOK)
	a.expect(a.do("PUT", "/specs/"+id, `{"name":"x"}`, "not-a-rev"), http.StatusBadRequest)

	got := a.expect(a.do("GET", "/specs/"+id, "", ""), http.StatusOK)
	if got["name"] != "last write wins" || got["tracing"] != true {
		t.Fatalf("spec = %v", got)
	}

	// Deletes check the revision too: If-Match or ?rev=.
	current := revOf(t, got)
	a.expect(a.do("DELETE", "/specs/"+id+"?rev="+strconv.FormatInt(rev, 10), "", ""), http.StatusConflict)
	a.expect(a.do("DELETE", "/specs/"+id, "", quoted(current)), http.StatusOK)
	a.expect(a.do("GET", "/specs/"+id, "", ""), http.StatusNotFound)
}

func TestResponseRevisionChecks(t *testing.T) {
	a := newAPIClient(t, catalogtest.NewCatalog(t))
	specID, _ := createRevSpec(t, a)
	opID := catalogtest.OpID(specID, "GET", "/items")

	created := a.expect(a.do("POST", "/operations/"+opID+"/responses", `{"name":"r","statusCode":200,"body":"a"}`, ""), http.StatusCreated)
	id, rev := created["id"].(string), revOf(t, created)

	a.expect(a.do("PUT", "/responses/"+id, `{"body":"b"}`, quoted(rev)), http.StatusOK)
	a.expect(a.do("PUT", "/responses/"+id, `{"body":"c"}`, quoted(rev)), http.StatusConflict)
	a.expect(a.do("PUT", "/responses/"+id+"/priority", `{"priority":3,"rev":`+strconv.FormatInt(rev, 10)+`}`, ""), http.StatusConflict)
	a.expect(a.do("DELETE", "/responses/"+id, "", quoted(rev)), http.StatusConflict)

	got := a.expect(a.do("GET", "/responses/"+id, "", ""), http.StatusOK)
	if got["body"] != "b" {
		t.Fatalf("body = %v, want b", got["body"])
	}
	a.expect(a.do("DELETE", "/responses/"+id, "", quoted(revOf(t, got))), http.StatusOK)
}

func TestScriptAndBindingRevisionChecks(t *testing.T) {
	a := newAPIClient(t, catalogtest.NewCatalog(t))
	specID, _ := createRevSpec(t, a)
	opID := catalogtest.OpID(specID, "GET", "/items")

	script := a.expect(a.do("POST", "/scripts", `{"name":"s","source":"def run(req):\n    return {}\n","enabled":true}`, ""), http.StatusCreated)
	scriptID, scriptRev := script["id"].(string), revOf(t, script)
	a.expect(a.do("PUT", "/scripts/"+scriptID, `{"name":"s2","enabled":true}`, quoted(scriptRev)), http.StatusOK)
	a.expect(a.do("PUT", "/scripts/"+scriptID, `{"name":"s3","enabled":true}`, quoted(scriptRev)), http.StatusConflict)
	a.expect(a.do("DELETE", "/scripts/"+scriptID, "", quoted(scriptRev)), http.StatusConflict)

	binding := a.expect(a.do("POST", "/operations/"+opID+"/scripts", `{"scriptId":"`+scriptID+`","outputKey":"k","enabled":true}`, ""), http.StatusCreated)
	bindingID, bindingRev := binding["id"].(string), revOf(t, binding)
	a.expect(a.do("PUT", "/operations/"+opID+"/scripts/"+bindingID, `{"order":2,"enabled":true}`, quoted(bindingRev)), http.StatusOK)
	a.expect(a.do("PUT", "/operations/"+opID+"/scripts/"+bindingID, `{"order":3,"enabled":true,"rev":`+strconv.FormatInt(bindingRev, 10)+`}`, ""), http.StatusConflict)
	a.expect(a.do("DELETE", "/operations/"+opID+"/scripts/"+bindingID, "", quoted(bindingRev)), http.StatusConflict)

	// A binding is only reachable through the target it is attached to.
	a.expect(a.do("PUT", "/specs/"+specID+"/scripts/"+bindingID, `{"order":9,"enabled":true}`, ""), http.StatusNotFound)

	// Deleting the script takes its bindings with it.
	a.expect(a.do("DELETE", "/scripts/"+scriptID, "", ""), http.StatusNoContent)
	if _, ok := a.cat.View().Binding(bindingID); ok {
		t.Fatal("binding survived its script")
	}
}

// An operation's revision is that of its stored settings.
func TestOperationSettingsRevisionChecks(t *testing.T) {
	a := newAPIClient(t, catalogtest.NewCatalog(t))
	specID, _ := createRevSpec(t, a)
	opID := catalogtest.OpID(specID, "GET", "/items")

	if rev := revOf(t, a.expect(a.do("GET", "/operations/"+opID, "", ""), http.StatusOK)); rev != 0 {
		t.Fatalf("operation without settings has rev %d, want 0", rev)
	}
	set := a.expect(a.do("PUT", "/operations/"+opID+"/signature", `{"signatureConfig":{"pathParams":[]}}`, ""), http.StatusOK)
	rev := revOf(t, set)
	if rev == 0 {
		t.Fatal("saved settings have rev 0")
	}
	if got := revOf(t, a.expect(a.do("GET", "/operations/"+opID, "", ""), http.StatusOK)); got != rev {
		t.Fatalf("operation rev = %d, want %d", got, rev)
	}
	a.expect(a.do("PUT", "/operations/"+opID+"/signature", `{"signatureConfig":{"queryParams":["q"]}}`, quoted(rev)), http.StatusOK)
	a.expect(a.do("PUT", "/operations/"+opID+"/signature", `{"signatureConfig":null}`, quoted(rev)), http.StatusConflict)
	a.expect(a.do("PUT", "/operations/"+opID+"/signature", `{"signatureConfig":null}`, ""), http.StatusOK)
	if _, ok := a.cat.View().OperationSettings(opID); ok {
		t.Fatal("clearing the signature config left its settings record")
	}
}

// Deleting a spec through the API removes everything attached to it.
func TestDeleteSpecLeavesNothingBehind(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	store := catalog.NewLegacyStore(cat)
	a := newAPIClient(t, cat)
	specID, _ := createRevSpec(t, a)
	opID := catalogtest.OpID(specID, "GET", "/items")

	resp := a.expect(a.do("POST", "/operations/"+opID+"/responses", `{"name":"r","statusCode":200}`, ""), http.StatusCreated)
	respID := resp["id"].(string)
	script := a.expect(a.do("POST", "/scripts", `{"name":"s","source":"def run(req):\n    return {}\n","enabled":true}`, ""), http.StatusCreated)
	scriptID := script["id"].(string)
	for _, path := range []string{
		"/specs/" + specID + "/scripts",
		"/operations/" + opID + "/scripts",
		"/operations/" + opID + "/responses/" + respID + "/scripts",
	} {
		a.expect(a.do("POST", path, `{"scriptId":"`+scriptID+`","outputKey":"k","enabled":true}`, ""), http.StatusCreated)
	}
	a.expect(a.do("PUT", "/operations/"+opID+"/signature", `{"signatureConfig":{"pathParams":[]}}`, ""), http.StatusOK)
	if err := store.CreateCollectionMapping(&models.CollectionMapping{ID: "m", ResponseConfigID: respID, Name: "m", CollectionName: "c", Operation: models.ColOpFindMany, OutputKey: "m", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateValidationRule(&models.ValidationRule{ID: "v", OperationID: opID, Name: "v", Enabled: true}); err != nil {
		t.Fatal(err)
	}

	a.expect(a.do("DELETE", "/specs/"+specID, "", ""), http.StatusOK)

	snap, err := cat.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range snap.Records {
		switch rec.Kind {
		case models.KindScript, models.KindTag, models.KindAIScenario:
		default:
			t.Errorf("left behind: %s", rec.Ref())
		}
	}
	if _, ok := cat.View().Script(scriptID); !ok {
		t.Error("the script itself should stay")
	}
}

// A reorder naming an unknown step changes nothing.
func TestPipelineReorderIsAtomic(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	store := catalog.NewLegacyStore(cat)
	a := newAPIClient(t, cat)
	specID, _ := createRevSpec(t, a)
	opID := catalogtest.OpID(specID, "GET", "/items")
	if err := store.CreateScript(&models.Script{ID: "s", Name: "s", Source: "def run(req):\n    return {}\n", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"b1", "b2"} {
		if err := store.CreateScriptBinding(&models.ScriptBinding{ID: id, OperationID: opID, ScriptID: "s", OutputKey: id, Order: i + 5, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}

	a.expect(a.do("PUT", "/operations/"+opID+"/pipeline/reorder", `[{"type":"script","id":"b2"},{"type":"script","id":"missing"}]`, ""), http.StatusNotFound)
	if b, _ := cat.View().Binding("b2"); b.Order != 6 {
		t.Fatalf("failed reorder changed b2's order to %d", b.Order)
	}

	a.expect(a.do("PUT", "/operations/"+opID+"/pipeline/reorder", `[{"type":"script","id":"b2"},{"type":"script","id":"b1"}]`, ""), http.StatusOK)
	b1, _ := cat.View().Binding("b1")
	b2, _ := cat.View().Binding("b2")
	if b2.Order != 0 || b1.Order != 10 {
		t.Fatalf("orders after reorder: b2=%d b1=%d, want 0 and 10", b2.Order, b1.Order)
	}
}

// A clone carries the response's script bindings and collection mappings.
func TestCloneResponseCopiesBindingsAndMappings(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	store := catalog.NewLegacyStore(cat)
	a := newAPIClient(t, cat)
	specID, _ := createRevSpec(t, a)
	opID := catalogtest.OpID(specID, "GET", "/items")
	resp := a.expect(a.do("POST", "/operations/"+opID+"/responses", `{"name":"r","statusCode":200}`, ""), http.StatusCreated)
	respID := resp["id"].(string)
	if err := store.CreateScript(&models.Script{ID: "s", Name: "s", Source: "def run(req):\n    return {}\n", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateScriptBinding(&models.ScriptBinding{ID: "b", ResponseConfigID: respID, ScriptID: "s", OutputKey: "k", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateCollectionMapping(&models.CollectionMapping{ID: "m", ResponseConfigID: respID, Name: "m", CollectionName: "c", Operation: models.ColOpFindMany, OutputKey: "m", Enabled: true}); err != nil {
		t.Fatal(err)
	}

	clone := a.expect(a.do("POST", "/responses/"+respID+"/clone", `{"name":"copy"}`, ""), http.StatusCreated)
	cloneID := clone["id"].(string)
	view := cat.View()
	bindings, mappings := view.Bindings(models.ResponseScope(cloneID)), view.Mappings(models.ResponseScope(cloneID))
	if len(bindings) != 1 || bindings[0].ID == "b" || bindings[0].ScriptID != "s" {
		t.Fatalf("clone bindings = %+v", bindings)
	}
	if len(mappings) != 1 || mappings[0].ID == "m" || mappings[0].CollectionName != "c" {
		t.Fatalf("clone mappings = %+v", mappings)
	}
	if len(view.Bindings(models.ResponseScope(respID))) != 1 {
		t.Fatal("the source lost its binding")
	}
}

// A read-only catalog (headless mode) turns writes into 403.
func TestReadOnlyCatalogRejectsWrites(t *testing.T) {
	cat, err := catalog.Open(t.Context(), storage.NewMemoryBackend(), catalog.Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cat.Close() })
	a := newAPIClient(t, cat)

	a.expect(a.do("POST", "/scripts", `{"name":"s","enabled":true}`, ""), http.StatusForbidden)
	a.expect(a.do("GET", "/scripts", "", ""), http.StatusOK)
}

// Empty lists are [] in JSON, never null: the UI maps over them.
func TestEmptyListsAreArrays(t *testing.T) {
	a := newAPIClient(t, catalogtest.NewCatalog(t))
	specID, _ := createRevSpec(t, a)
	opID := catalogtest.OpID(specID, "GET", "/items")
	resp := a.expect(a.do("POST", "/operations/"+opID+"/responses", `{"name":"r","statusCode":200}`, ""), http.StatusCreated)
	respID := resp["id"].(string)
	a.expect(a.do("DELETE", "/responses/"+respID, "", ""), http.StatusOK)
	resp = a.expect(a.do("POST", "/operations/"+opID+"/responses", `{"name":"r","statusCode":200}`, ""), http.StatusCreated)
	respID = resp["id"].(string)

	for _, path := range []string{
		"/specs/" + specID + "/scripts",
		"/specs/" + specID + "/mappings",
		"/specs/" + specID + "/validations",
		"/operations/" + opID + "/scripts",
		"/operations/" + opID + "/mappings",
		"/operations/" + opID + "/validations",
		"/operations/" + opID + "/responses/" + respID + "/scripts",
		"/operations/" + opID + "/responses/" + respID + "/mappings",
		"/scripts",
	} {
		w := a.do("GET", path, "", "")
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Errorf("GET %s = %d %s, want 200 []", path, w.Code, w.Body.String())
		}
	}
}
