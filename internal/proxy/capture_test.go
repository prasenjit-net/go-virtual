package proxy

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
)

func serveCaptured(e *Engine, method, path string, blockProxy bool) (*httptest.ResponseRecorder, *TraceCapture) {
	r := httptest.NewRequest(method, path, nil)
	ctx, capture := WithTraceCapture(r.Context(), blockProxy)
	w := httptest.NewRecorder()
	e.ServeHTTP(w, r.WithContext(ctx))
	return w, capture
}

// A captured request on an untraced spec gets a trace, with its schema
// check, and the trace list stays empty.
func TestCaptureOnUntracedSpec(t *testing.T) {
	captureLogs(t)
	engine, store := setupTestEngine(t)
	t.Cleanup(engine.Close)
	spec := &models.Spec{ID: "c", Name: "Contract", BasePath: "/c", Enabled: true, Content: contractSpec}
	catalogtest.AddSpec(t, store, spec, &models.Operation{Method: "GET", Path: "/items/{id}"})
	opID := catalogtest.OpID("c", "GET", "/items/{id}")
	if err := store.CreateResponseConfig(&models.ResponseConfig{ID: "r1", OperationID: opID, Name: "ok", StatusCode: 200, Body: `{"name":"x"}`, Enabled: true, Tag: models.DefaultTagName}); err != nil {
		t.Fatal(err)
	}

	w, capture := serveCaptured(engine, "GET", "/c/items/7", false)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	tr := capture.Trace()
	if tr == nil || tr.MatchedConfigID != "r1" || tr.SchemaCheck == nil {
		t.Fatalf("captured trace = %+v", tr)
	}
	if capture.Unmatched() {
		t.Error("matched request reported unmatched")
	}
	if n := len(engine.tracingService.GetTraces(nil)); n != 0 {
		t.Fatalf("untraced spec stored %d traces", n)
	}
}

// On a traced spec the captured trace is stored as well.
func TestCaptureOnTracedSpecIsStored(t *testing.T) {
	captureLogs(t)
	engine, store := setupTestEngine(t)
	t.Cleanup(engine.Close)
	spec := &models.Spec{ID: "c", Name: "Contract", BasePath: "/c", Enabled: true, Tracing: true, UseExampleFallback: true, Content: contractSpec}
	catalogtest.AddSpec(t, store, spec, &models.Operation{Method: "GET", Path: "/items/{id}"})

	_, capture := serveCaptured(engine, "GET", "/c/items/7", false)
	if capture.Trace() == nil {
		t.Fatal("no captured trace")
	}
	if got := onlyTrace(t, engine); got.ID != capture.Trace().ID {
		t.Fatalf("stored trace %s, captured %s", got.ID, capture.Trace().ID)
	}
}

func TestCaptureUnmatched(t *testing.T) {
	engine, _ := setupTestEngine(t)
	t.Cleanup(engine.Close)
	w, capture := serveCaptured(engine, "GET", "/nothing", false)
	if w.Code != http.StatusNotFound || !capture.Unmatched() || capture.Trace() == nil {
		t.Fatalf("status %d unmatched %v trace %v", w.Code, capture.Unmatched(), capture.Trace())
	}
}

// A blocked test request never reaches the backend.
func TestCaptureBlocksProxy(t *testing.T) {
	captureLogs(t)
	var hits atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	engine, store := setupTestEngine(t)
	t.Cleanup(engine.Close)
	spec := &models.Spec{ID: "c", Name: "Contract", BasePath: "/c", Enabled: true,
		ProxyMode: true, BackendURI: backend.URL, Content: contractSpec}
	catalogtest.AddSpec(t, store, spec, &models.Operation{Method: "GET", Path: "/items/{id}"})

	w, capture := serveCaptured(engine, "GET", "/c/items/7", true)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502", w.Code)
	}
	if hits.Load() != 0 {
		t.Fatal("backend was called")
	}
	if tr := capture.Trace(); tr == nil || tr.ProxySkippedReason != ProxyBlockedReason {
		t.Fatalf("trace = %+v", tr)
	}

	// Without blocking, the same request is forwarded.
	if w, _ := serveCaptured(engine, "GET", "/c/items/7", false); w.Code != http.StatusOK || hits.Load() != 1 {
		t.Fatalf("unblocked: status %d hits %d", w.Code, hits.Load())
	}
}
