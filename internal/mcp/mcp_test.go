package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/scripting"
	"github.com/prasenjit/go-virtual/internal/statemachine"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/store"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

const petsSpec = `openapi: 3.0.0
info: {title: Pets, version: "1"}
paths:
  /pets/{id}:
    get:
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
      responses:
        "200":
          description: ok
          content:
            application/json:
              example: {"id": "1", "name": "Rex"}
        "404":
          description: missing
`

type fixture struct {
	t       *testing.T
	session *sdk.ClientSession
	srv     *sdk.Server
	tracing *tracing.Service
}

func newFixture(t *testing.T, opts Options) *fixture {
	t.Helper()
	cat := catalogtest.NewCatalog(t)
	tr := tracing.NewService(100)
	engine := proxy.NewEngine(cat, stats.NewCollector(), tr)
	t.Cleanup(engine.Close)
	engine.SetSessionManager(store.NewSessionManager(context.Background(), nil, config.SessionConfig{}), "X-Session-Id")
	engine.SetCollectionBackend(store.NewMemoryCollectionBackend())
	engine.SetStateService(statemachine.NewService(store.NewMemoryStateBackend(), statemachine.ServiceOptions{}))
	opts.Admin = admin.New(admin.Config{Catalog: cat, Tracing: tr, Proxy: engine, Scripts: scripting.NewScriptEngine(100)})
	opts.Tracing = tr
	if opts.Docs == nil {
		opts.Docs = os.DirFS("../../docs")
	}
	srv := NewServer(opts)
	return &fixture{t: t, srv: srv, tracing: tr, session: connect(t, srv)}
}

func connect(t *testing.T, srv *sdk.Server) *sdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := sdk.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// call runs a tool and returns its text; a tool error fails the test.
func (f *fixture) call(name string, args any) string {
	f.t.Helper()
	text, isErr := f.try(name, args)
	if isErr {
		f.t.Fatalf("%s: tool error: %s", name, text)
	}
	return text
}

// try runs a tool and returns its text and whether it is a tool error.
func (f *fixture) try(name string, args any) (string, bool) {
	f.t.Helper()
	res, err := f.session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		f.t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// callJSON runs a tool and decodes its JSON result into out.
func (f *fixture) callJSON(name string, args any, out any) {
	f.t.Helper()
	if err := json.Unmarshal([]byte(f.call(name, args)), out); err != nil {
		f.t.Fatalf("%s: decode: %v", name, err)
	}
}

type specResult struct {
	Record struct {
		ID         string `json:"id"`
		Rev        int64  `json:"rev"`
		Operations []struct {
			ID       string `json:"id"`
			FullPath string `json:"fullPath"`
		} `json:"operations"`
	} `json:"record"`
	Warnings []string `json:"warnings"`
}

type responseResult struct {
	Record struct {
		ID  string `json:"id"`
		Rev int64  `json:"rev"`
	} `json:"record"`
	Warnings []string `json:"warnings"`
}

type testResult struct {
	Status  int    `json:"status"`
	Body    string `json:"body"`
	Matched bool   `json:"matched"`
	Trace   *struct {
		MatchedConfigID string `json:"matchedConfigId"`
	} `json:"trace"`
	Notes []string `json:"notes"`
}

func (f *fixture) createPets() (specID, opID string) {
	var spec specResult
	f.callJSON("create_spec", map[string]any{"content": petsSpec, "basePath": "/petstore"}, &spec)
	if len(spec.Record.Operations) != 1 || spec.Record.Operations[0].FullPath != "/petstore/pets/{id}" {
		f.t.Fatalf("operations = %+v", spec.Record.Operations)
	}
	return spec.Record.ID, spec.Record.Operations[0].ID
}

func TestTools(t *testing.T) {
	f := newFixture(t, Options{})
	res, err := f.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if strings.HasPrefix(tool.Name, "get_") && !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", tool.Name)
		}
		if tool.Description == "" {
			t.Errorf("%s has no description", tool.Name)
		}
	}
	for _, want := range []string{"get_overview", "get_spec", "get_operation", "get_pipeline", "list_traces", "get_trace", "get_guide",
		"create_spec", "configure_spec", "upsert_response", "clone_response", "send_test_request",
		"get_config", "upsert_script_binding", "upsert_validation_rule", "upsert_collection_mapping", "upsert_state_binding",
		"reorder_pipeline", "upsert_script", "test_script", "upsert_state_machine", "simulate_state_machine",
		"upsert_ai_scenario", "delete_config", "preview_spec_update", "apply_spec_update"} {
		if !slices.Contains(names, want) {
			t.Errorf("missing tool %s (have %v)", want, names)
		}
	}
	if f.session.InitializeResult().Instructions == "" {
		t.Error("no server instructions")
	}
}

func TestReadOnlyRegistersNoWrites(t *testing.T) {
	f := newFixture(t, Options{ReadOnly: true})
	res, err := f.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if !tool.Annotations.ReadOnlyHint && tool.Name != "send_test_request" {
			t.Errorf("read-only server registered %s", tool.Name)
		}
	}
	if !strings.Contains(f.session.InitializeResult().Instructions, "read-only") {
		t.Error("instructions do not say the server is read-only")
	}
}

func TestConditionSchemaHasEnums(t *testing.T) {
	f := newFixture(t, Options{})
	res, err := f.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if tool.Name != "upsert_response" {
			continue
		}
		raw, _ := json.Marshal(tool.InputSchema)
		for _, want := range []string{`"dateBetween"`, `"collection"`, `"manual"`} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("upsert_response schema lacks %s", want)
			}
		}
		if strings.Contains(string(raw), `"required":["source"`) {
			t.Error("nested required list kept")
		}
		return
	}
	t.Fatal("no upsert_response")
}

// The plan's first eval task, end to end: mock GET /pets/{id} with 404 for
// id 0 and check both cases with test requests.
func TestMockFlow(t *testing.T) {
	f := newFixture(t, Options{})
	_, opID := f.createPets()

	var missing, found responseResult
	f.callJSON("upsert_response", map[string]any{
		"operationId": opID, "name": "missing", "priority": 0, "statusCode": 404,
		"conditions": []map[string]any{{"source": "path", "key": "id", "operator": "eq", "value": "0"}},
		"body":       `{"error": "pet {{.Path.id}} not found"}`,
	}, &missing)
	f.callJSON("upsert_response", map[string]any{
		"operationId": opID, "name": "found", "priority": 10, "statusCode": 200,
		"body": `{"id": "{{.Path.id}}"}`,
	}, &found)
	if len(missing.Warnings)+len(found.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v %v", missing.Warnings, found.Warnings)
	}

	var r0, r7 testResult
	f.callJSON("send_test_request", map[string]any{"path": "/petstore/pets/0"}, &r0)
	f.callJSON("send_test_request", map[string]any{"method": "get", "path": "/petstore/pets/7"}, &r7)
	if r0.Status != 404 || r0.Trace == nil || r0.Trace.MatchedConfigID != missing.Record.ID || !strings.Contains(r0.Body, "pet 0 not found") {
		t.Errorf("id 0: %+v", r0)
	}
	if r7.Status != 200 || r7.Trace == nil || r7.Trace.MatchedConfigID != found.Record.ID || r7.Body != `{"id": "7"}` {
		t.Errorf("id 7: %+v", r7)
	}
	// The spec is untraced: test requests stay out of the trace list.
	if n := len(f.tracing.GetTraces(nil)); n != 0 {
		t.Errorf("trace list has %d entries", n)
	}

	// Update only the status.
	var upd responseResult
	f.callJSON("upsert_response", map[string]any{"responseId": found.Record.ID, "rev": found.Record.Rev, "statusCode": 202}, &upd)
	f.callJSON("send_test_request", map[string]any{"path": "/petstore/pets/7"}, &r7)
	if r7.Status != 202 || r7.Body != `{"id": "7"}` {
		t.Errorf("after update: %+v", r7)
	}

	// The old rev is now stale.
	text, isErr := f.try("upsert_response", map[string]any{"responseId": found.Record.ID, "rev": found.Record.Rev, "statusCode": 200})
	if !isErr || !strings.Contains(text, "current rev") {
		t.Errorf("stale rev: %v %q", isErr, text)
	}
}

func TestUnmatchedNote(t *testing.T) {
	f := newFixture(t, Options{})
	f.createPets()
	var r testResult
	f.callJSON("send_test_request", map[string]any{"path": "/pets/1"}, &r)
	if r.Matched || len(r.Notes) == 0 || !strings.Contains(r.Notes[0], "/petstore") {
		t.Errorf("unmatched: %+v", r)
	}
	if text, isErr := f.try("send_test_request", map[string]any{"path": "/_api/specs"}); !isErr || !strings.Contains(text, "system path") {
		t.Errorf("system path: %v %q", isErr, text)
	}
}

func TestWarnings(t *testing.T) {
	f := newFixture(t, Options{})
	_, opID := f.createPets()
	var res responseResult
	f.callJSON("upsert_response", map[string]any{
		"operationId": opID, "name": "w",
		"conditions": []map[string]any{{"source": "script", "key": "auth.ok", "operator": "eq", "value": "true"}},
		"body":       `{{if}}`,
	}, &res)
	joined := strings.Join(res.Warnings, "\n")
	for _, want := range []string{"does not parse", `no script binding with outputKey "auth"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings lack %q:\n%s", want, joined)
		}
	}
}

func TestConfigureSpec(t *testing.T) {
	f := newFixture(t, Options{})
	specID, _ := f.createPets()

	text, isErr := f.try("configure_spec", map[string]any{"specId": specID, "proxy": map[string]any{"enabled": true}})
	if !isErr || !strings.Contains(text, "backendUri must be set") {
		t.Fatalf("proxy without backend: %v %q", isErr, text)
	}

	var spec struct {
		Record struct {
			ModePolicy struct {
				Proxy struct {
					Enabled bool `json:"enabled"`
				} `json:"proxy"`
			} `json:"modePolicy"`
			Tracing bool `json:"tracing"`
		} `json:"record"`
		Warnings []string `json:"warnings"`
	}
	f.callJSON("configure_spec", map[string]any{
		"specId": specID, "backendUri": "http://backend.invalid", "proxy": map[string]any{"enabled": true},
		"tracing": true, "enabled": false,
	}, &spec)
	if !spec.Record.ModePolicy.Proxy.Enabled || !spec.Record.Tracing {
		t.Errorf("record = %+v", spec.Record)
	}
	if len(spec.Warnings) == 0 || !strings.Contains(spec.Warnings[0], "disabled") {
		t.Errorf("warnings = %v", spec.Warnings)
	}

	// Proxied test requests are not forwarded by default.
	f.call("configure_spec", map[string]any{"specId": specID, "enabled": true})
	var r testResult
	f.callJSON("send_test_request", map[string]any{"path": "/petstore/pets/1"}, &r)
	if r.Status != http.StatusBadGateway || len(r.Notes) == 0 || !strings.Contains(r.Notes[0], "allowProxyRequests") {
		t.Errorf("proxied test request: %+v", r)
	}
}

func TestNotFoundError(t *testing.T) {
	f := newFixture(t, Options{})
	text, isErr := f.try("get_spec", map[string]any{"specId": "nope"})
	if !isErr || !strings.Contains(text, "get_overview") {
		t.Errorf("%v %q", isErr, text)
	}
	f.createPets()
	var ov admin.Overview
	f.callJSON("get_overview", map[string]any{}, &ov)
	text, isErr = f.try("get_operation", map[string]any{"specId": ov.Specs[0].ID, "method": "POST", "path": "/pets/{id}"})
	if !isErr || !strings.Contains(text, "GET /pets/{id}") {
		t.Errorf("unknown operation: %v %q", isErr, text)
	}
	var op admin.OperationView
	f.callJSON("get_operation", map[string]any{"specId": ov.Specs[0].ID, "method": "get", "path": "/petstore/pets/{id}"}, &op)
	if len(op.Parameters) != 1 || len(op.SpecResponses) != 2 {
		t.Errorf("operation view = %+v", op)
	}
}

func TestGuides(t *testing.T) {
	f := newFixture(t, Options{})
	if text := f.call("get_guide", map[string]any{}); !strings.Contains(text, "state-machines") {
		t.Errorf("topic list: %s", text)
	}
	tmpl := f.call("get_guide", map[string]any{"topic": "templating"})
	for _, want := range []string{"faker", "{{.Path.id}}", "| --- |"} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("templating guide lacks %q", want)
		}
	}
	if strings.Contains(tmpl, "On this page") {
		t.Error("table of contents not removed")
	}
	cond := f.call("get_guide", map[string]any{"topic": "conditions"})
	if !strings.Contains(cond, "## Condition Operators") || strings.Contains(cond, "## Faker") {
		t.Errorf("conditions guide sections wrong:\n%.400s", cond)
	}
	if text := f.call("get_guide", map[string]any{"topic": "templating", "section": "faker"}); !strings.HasPrefix(text, "## Faker") {
		t.Errorf("section: %.100s", text)
	}
	if _, isErr := f.try("get_guide", map[string]any{"topic": "templating", "section": "nope"}); !isErr {
		t.Error("unknown section accepted")
	}
	for _, topic := range topics {
		if text := f.call("get_guide", map[string]any{"topic": topic.name}); len(text) < 200 {
			t.Errorf("guide %s is only %d bytes", topic.name, len(text))
		}
	}

	ops := f.call("get_guide", map[string]any{"topic": "reference", "section": "condition operators"})
	for _, want := range []string{"| `dateBetween` |", "| `exists` |"} {
		if !strings.Contains(ops, want) {
			t.Errorf("reference operators lack %q:\n%s", want, ops)
		}
	}
	if ref := f.call("get_guide", map[string]any{"topic": "reference"}); !strings.Contains(ref, "`validate.is_email`") || !strings.Contains(ref, "`.Validation`") {
		t.Errorf("reference lacks builtins or data:\n%.300s", ref)
	}

	res, err := f.session.ReadResource(context.Background(), &sdk.ReadResourceParams{URI: "govirtual://guides/workflow"})
	if err != nil || len(res.Contents) != 1 || !strings.Contains(res.Contents[0].Text, "send_test_request") {
		t.Errorf("resource: %v %+v", err, res)
	}
}

func TestHTTPGuards(t *testing.T) {
	f := newFixture(t, Options{})
	h := Handler(f.srv, HTTPOptions{Token: "secret", AllowedOrigins: []string{"https://ok.example"}})
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	do := func(token, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://localhost/_mcp", strings.NewReader(init))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := do("", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d", w.Code)
	}
	if w := do("wrong", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", w.Code)
	}
	if w := do("secret", "https://evil.example"); w.Code != http.StatusForbidden {
		t.Errorf("foreign origin: %d", w.Code)
	}
	for _, origin := range []string{"", "https://ok.example", "http://localhost"} {
		if w := do("secret", origin); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "go-virtual") {
			t.Errorf("origin %q: %d %s", origin, w.Code, w.Body.String())
		}
	}
}
