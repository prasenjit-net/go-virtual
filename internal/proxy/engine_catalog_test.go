package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/condition"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/scripting"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/storage"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

func serve(e *Engine, method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

// Writes through the catalog are served by the very next request: routes are
// rebuilt before Update returns, and each request reads its configuration
// from the current view. No one calls a reload.
func TestEngineServesCatalogWritesWithoutReload(t *testing.T) {
	engine, store := setupTestEngine(t)

	if w := serve(engine, "GET", "/live/items"); w.Code != http.StatusNotFound {
		t.Fatalf("before the spec exists: got %d, want 404", w.Code)
	}

	spec := &models.Spec{ID: "live", Name: "Live", BasePath: "/live", Enabled: true}
	catalogtest.AddSpec(t, store, spec, &models.Operation{Method: "GET", Path: "/items"})
	opID := catalogtest.OpID("live", "GET", "/items")
	cfg := &models.ResponseConfig{ID: "r1", OperationID: opID, Name: "ok", StatusCode: 200, Body: "v1", Enabled: true}
	if err := store.CreateResponseConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if w := serve(engine, "GET", "/live/items"); w.Code != http.StatusOK || w.Body.String() != "v1" {
		t.Fatalf("after create: got %d %q, want 200 \"v1\"", w.Code, w.Body.String())
	}

	cfg.Body = "v2"
	if err := store.UpdateResponseConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if w := serve(engine, "GET", "/live/items"); w.Body.String() != "v2" {
		t.Fatalf("after response update: got %q, want \"v2\"", w.Body.String())
	}

	got, err := store.GetSpec("live")
	if err != nil {
		t.Fatal(err)
	}
	got.BasePath = "/moved"
	if err := store.UpdateSpec(got); err != nil {
		t.Fatal(err)
	}
	if w := serve(engine, "GET", "/live/items"); w.Code != http.StatusNotFound {
		t.Fatalf("old base path after move: got %d, want 404", w.Code)
	}
	if w := serve(engine, "GET", "/moved/items"); w.Body.String() != "v2" {
		t.Fatalf("new base path after move: got %d %q", w.Code, w.Body.String())
	}

	got.Enabled = false
	if err := store.UpdateSpec(got); err != nil {
		t.Fatal(err)
	}
	if w := serve(engine, "GET", "/moved/items"); w.Code != http.StatusNotFound {
		t.Fatalf("after disable: got %d, want 404", w.Code)
	}
	if routes := engine.GetRegisteredRoutes(); len(routes["GET"]) != 0 {
		t.Fatalf("disabled spec still has routes: %v", routes)
	}

	if err := store.DeleteSpec("live"); err != nil {
		t.Fatal(err)
	}
	if w := serve(engine, "GET", "/moved/items"); w.Code != http.StatusNotFound {
		t.Fatalf("after delete: got %d, want 404", w.Code)
	}
}

// A request resolves its matched route against its own view, so a route
// entry the view no longer has serves nothing instead of stale config.
func TestEngineResolvesRouteAgainstRequestView(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	store := catalog.NewLegacyStore(cat)
	engine := NewEngine(cat, stats.NewCollector(), tracing.NewService(10))
	spec := &models.Spec{ID: "s", Name: "S", Enabled: true}
	catalogtest.AddSpec(t, store, spec, &models.Operation{Method: "GET", Path: "/a"})
	opID := catalogtest.OpID("s", "GET", "/a")

	hit, _ := engine.matchRoute("GET", "/a")
	if hit == nil {
		t.Fatal("route not registered")
	}
	// A request that matched this entry just before the spec was deleted.
	if err := cat.Update(t.Context(), func(tx *catalog.Tx) error {
		return tx.Delete(models.KindSpec, "s")
	}); err != nil {
		t.Fatal(err)
	}
	if r := resolveRoute(cat.View(), hit); r != nil {
		t.Fatalf("stale route resolved to %+v", r.operation)
	}
	if _, ok := cat.View().Operation(opID); ok {
		t.Fatal("operation survived its spec")
	}
}

// watchBackend is a memory backend whose Watch delivers the changes sent on
// changes, standing in for another instance writing to shared storage.
type watchBackend struct {
	*storage.MemoryBackend
	changes chan storage.Change
}

func (w *watchBackend) Watch(ctx context.Context, fn func(storage.Change)) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ch := <-w.changes:
			fn(ch)
		}
	}
}

func record(t *testing.T, kind models.Kind, id string, v any) storage.Record {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return storage.Record{Kind: kind, ID: id, Rev: 1, Data: data}
}

// A spec and response written by another instance are served once the
// catalog applies the change, with no reload signal.
func TestEngineServesRemoteChanges(t *testing.T) {
	wb := &watchBackend{MemoryBackend: storage.NewMemoryBackend(), changes: make(chan storage.Change)}
	cat := catalogtest.Open(t, wb)
	engine := NewEngine(cat, stats.NewCollector(), tracing.NewService(10))

	applied := make(chan struct{}, 1)
	cancelListen := cat.OnChange(func(cs catalog.ChangeSet) {
		if cs.Remote {
			applied <- struct{}{}
		}
	})
	defer cancelListen()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = cat.Run(ctx) }()

	op := &models.Operation{Method: "GET", Path: "/remote"}
	spec := models.Spec{ID: "rs", Name: "Remote", Enabled: true, Content: catalogtest.SpecContent(op)}
	opID := catalogtest.OpID("rs", "GET", "/remote")
	cfg := models.ResponseConfig{ID: "rr", OperationID: opID, Name: "r", Tag: models.DefaultTagName, StatusCode: 200, Body: "from elsewhere", Enabled: true}
	wb.changes <- storage.Change{Put: []storage.Record{
		record(t, models.KindSpec, spec.ID, spec),
		record(t, models.KindResponse, cfg.ID, cfg),
	}}
	select {
	case <-applied:
	case <-time.After(3 * time.Second):
		t.Fatal("remote change was not applied")
	}

	if w := serve(engine, "GET", "/remote"); w.Code != http.StatusOK || w.Body.String() != "from elsewhere" {
		t.Fatalf("got %d %q, want 200 \"from elsewhere\"", w.Code, w.Body.String())
	}
}

// Unmatched requests are traced only while an enabled spec has tracing on.
func TestUnmatchedTraceNeedsEnabledTracingSpec(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	store := catalog.NewLegacyStore(cat)
	traces := tracing.NewService(10)
	engine := NewEngine(cat, stats.NewCollector(), traces)

	spec := &models.Spec{ID: "t", Name: "T", Tracing: true, Enabled: false}
	catalogtest.AddSpec(t, store, spec, &models.Operation{Method: "GET", Path: "/x"})
	serve(engine, "GET", "/nowhere")
	if n := len(traces.GetTraces(nil)); n != 0 {
		t.Fatalf("disabled spec with tracing recorded %d unmatched traces", n)
	}

	spec.Enabled = true
	if err := store.UpdateSpec(spec); err != nil {
		t.Fatal(err)
	}
	serve(engine, "GET", "/nowhere")
	if n := len(traces.GetTraces(nil)); n != 1 {
		t.Fatalf("got %d unmatched traces, want 1", n)
	}
}

// Pipeline steps with the same order run scripts, then validations, then
// collections, and ties within a step type run by ID, whatever order the
// caller lists them in.
func TestPipelineTiesRunByID(t *testing.T) {
	engine, store := setupTestEngine(t)
	opID := catalogtest.AddOp(t, store, "p", "GET", "/p")
	src := "def run(req):\n    return {}\n"
	var bindings []*models.ScriptBinding
	for _, id := range []string{"z", "a", "m"} {
		if err := store.CreateScript(&models.Script{ID: "s-" + id, Name: "s-" + id, Source: src, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		bindings = append(bindings, &models.ScriptBinding{ID: id, OperationID: opID, ScriptID: "s-" + id, OutputKey: id, Enabled: true})
	}
	rules := []*models.ValidationRule{{ID: "v", OperationID: opID, Name: "v", Enabled: true}}

	_, _, _, items, _ := engine.runScopePipeline(t.Context(), engine.cat.View(), "operation",
		bindings, rules, nil, &scripting.ScriptInput{}, nil, nil, &condition.RequestData{})
	var got []string
	for _, it := range items {
		switch {
		case it.Script != nil:
			got = append(got, it.Script.BindingID)
		case it.Validation != nil:
			got = append(got, "validation")
		}
	}
	want := []string{"a", "m", "z", "validation"}
	if len(got) != len(want) {
		t.Fatalf("pipeline = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("pipeline = %v, want %v", got, want)
		}
	}
}
