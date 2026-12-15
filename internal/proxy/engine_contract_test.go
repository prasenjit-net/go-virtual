package proxy

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
)

const contractSpec = `
openapi: 3.0.3
info: {title: Contract, version: "1"}
paths:
  /items/{id}:
    get:
      parameters:
        - {name: id, in: path, required: true, schema: {type: integer}}
        - {name: limit, in: query, schema: {type: integer, maximum: 10}}
      responses:
        '200':
          description: ok
          content:
            application/json:
              schema:
                type: object
                required: [name]
                properties: {name: {type: string}}
              example: {name: widget}
`

// contractEngine serves contractSpec at /c, traced unless tracing is false,
// with responses on GET /items/{id}.
func contractEngine(t *testing.T, tracing, exampleFallback bool, responses ...*models.ResponseConfig) *Engine {
	t.Helper()
	engine, store := setupTestEngine(t)
	t.Cleanup(engine.Close)
	spec := &models.Spec{ID: "c", Name: "Contract", BasePath: "/c", Enabled: true, Tracing: tracing, UseExampleFallback: exampleFallback, Content: contractSpec}
	op := &models.Operation{Method: "GET", Path: "/items/{id}"}
	catalogtest.AddSpec(t, store, spec, op)
	for _, r := range responses {
		r.OperationID = op.ID
		if err := store.CreateResponseConfig(r); err != nil {
			t.Fatal(err)
		}
	}
	return engine
}

func onlyTrace(t *testing.T, e *Engine) *models.Trace {
	t.Helper()
	traces := e.tracingService.GetTraces(nil)
	if len(traces) != 1 {
		t.Fatalf("want 1 trace, got %d", len(traces))
	}
	return traces[0]
}

func issueKeys(c *models.SchemaCheck) []string {
	var out []string
	for _, i := range c.Issues {
		out = append(out, i.In+" "+i.Location)
	}
	return out
}

// captureLogs sends the default logger to a buffer for the test.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func schemaLogLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && strings.HasPrefix(m["event"].(string), "schema_validation") {
			out = append(out, m)
		}
	}
	return out
}

// A mock that breaks the schema is still served as configured; the issues
// go on the trace and in one warning.
func TestSchemaCheckRecordsIssuesWithoutChangingTheResponse(t *testing.T) {
	logs := captureLogs(t)
	engine := contractEngine(t, true, false, &models.ResponseConfig{
		ID: "r1", Name: "wrong shape", StatusCode: 200, Enabled: true,
		Headers: map[string]string{"Content-Type": "application/json"}, Body: `{"title":"x"}`,
	})

	w := serve(engine, "GET", "/c/items/abc?limit=50")
	if w.Code != http.StatusOK || w.Body.String() != `{"title":"x"}` {
		t.Fatalf("response changed: %d %q", w.Code, w.Body.String())
	}
	tr := onlyTrace(t, engine)
	check := tr.SchemaCheck
	if check == nil || !check.Request || !check.Response || check.Error != "" {
		t.Fatalf("schema check = %+v", check)
	}
	want := []string{"request path.id", "request query.limit", "response body/name"}
	if got := issueKeys(check); !slices.Equal(got, want) {
		t.Fatalf("issues\n got %v\nwant %v", got, want)
	}

	lines := schemaLogLines(t, logs)
	if len(lines) != 1 {
		t.Fatalf("want 1 schema log line, got %d:\n%s", len(lines), logs)
	}
	l := lines[0]
	if l["level"] != "WARN" || l["event"] != "schema_validation_issues" || l["trace_id"] != tr.ID || l["spec_id"] != "c" ||
		l["operation"] != "GET /items/{id}" || l["request_issues"] != float64(2) || l["response_issues"] != float64(1) ||
		!strings.Contains(l["issues"].(string), "request query.limit: ") {
		t.Fatalf("log line = %v", l)
	}
}

func TestSchemaCheckCleanRequestLogsNothing(t *testing.T) {
	logs := captureLogs(t)
	engine := contractEngine(t, true, false, &models.ResponseConfig{
		ID: "r1", Name: "right shape", StatusCode: 200, Enabled: true,
		Headers: map[string]string{"Content-Type": "application/json"}, Body: `{"name":"widget"}`,
	})
	serve(engine, "GET", "/c/items/7?limit=5")
	if check := onlyTrace(t, engine).SchemaCheck; check == nil || len(check.Issues) != 0 || !check.Response {
		t.Fatalf("schema check = %+v", check)
	}
	if lines := schemaLogLines(t, logs); len(lines) != 0 {
		t.Fatalf("clean request logged: %v", lines)
	}
}

func TestSchemaCheckOnlyWhenTraced(t *testing.T) {
	logs := captureLogs(t)
	engine := contractEngine(t, false, false, &models.ResponseConfig{
		ID: "r1", Name: "wrong shape", StatusCode: 200, Enabled: true, Body: `{"title":"x"}`,
	})
	if w := serve(engine, "GET", "/c/items/abc?limit=50"); w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if traces := engine.tracingService.GetTraces(nil); len(traces) != 0 {
		t.Fatalf("untraced spec recorded %d traces", len(traces))
	}
	if lines := schemaLogLines(t, logs); len(lines) != 0 {
		t.Fatalf("untraced request logged: %v", lines)
	}
}

// go-virtual's own 404 is not the API's answer: only the request is checked.
func TestSchemaCheckSkipsOwnErrorResponses(t *testing.T) {
	captureLogs(t)
	engine := contractEngine(t, true, false)
	if w := serve(engine, "GET", "/c/items/abc"); w.Code != http.StatusNotFound {
		t.Fatalf("status %d", w.Code)
	}
	check := onlyTrace(t, engine).SchemaCheck
	if check == nil || !check.Request || check.Response {
		t.Fatalf("schema check = %+v", check)
	}
	if got := issueKeys(check); !slices.Equal(got, []string{"request path.id"}) {
		t.Fatalf("issues = %v", got)
	}
}

// The spec's own example is checked too, and passes.
func TestSchemaCheckExampleFallback(t *testing.T) {
	captureLogs(t)
	engine := contractEngine(t, true, true)
	w := serve(engine, "GET", "/c/items/7")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "widget") {
		t.Fatalf("example fallback: %d %q", w.Code, w.Body.String())
	}
	tr := onlyTrace(t, engine)
	if tr.ResponseSource != models.TraceResponseSourceExample || tr.SchemaCheck == nil || !tr.SchemaCheck.Response || len(tr.SchemaCheck.Issues) != 0 {
		t.Fatalf("trace source %s, check %+v", tr.ResponseSource, tr.SchemaCheck)
	}
}

// A proxied backend's answer is checked against the spec as well.
func TestSchemaCheckProxiedResponse(t *testing.T) {
	captureLogs(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"name":42}`))
	}))
	defer backend.Close()

	engine, store := setupTestEngine(t)
	t.Cleanup(engine.Close)
	spec := &models.Spec{ID: "c", Name: "Contract", BasePath: "/c", Enabled: true, Tracing: true,
		ProxyMode: true, BackendURI: backend.URL, Content: contractSpec}
	catalogtest.AddSpec(t, store, spec, &models.Operation{Method: "GET", Path: "/items/{id}"})

	w := serve(engine, "GET", "/c/items/7")
	if w.Code != http.StatusOK || w.Body.String() != `{"name":42}` {
		t.Fatalf("proxied response changed: %d %q", w.Code, w.Body.String())
	}
	check := onlyTrace(t, engine).SchemaCheck
	if check == nil || !check.Response {
		t.Fatalf("schema check = %+v", check)
	}
	if got := issueKeys(check); !slices.Equal(got, []string{"response body/name"}) {
		t.Fatalf("issues = %v", got)
	}
}
