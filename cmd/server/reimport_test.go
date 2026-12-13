package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/api"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

const cliPetsV1 = `{"openapi":"3.0.3","info":{"title":"Pets","version":"1"},"paths":{
"/pets/{id}":{
  "get":{"parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"string"}}],"responses":{"200":{"description":"ok"}}},
  "delete":{"parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"string"}}],"responses":{"204":{"description":"gone"}}}}}}`

// cliPetsV2 renames {id} to {petId} on GET and removes DELETE.
const cliPetsV2 = `{"openapi":"3.0.3","info":{"title":"Pets","version":"2"},"paths":{
"/pets/{petId}":{
  "get":{"parameters":[{"name":"petId","in":"path","required":true,"schema":{"type":"string"}}],"responses":{"200":{"description":"ok"}}}}}}`

// cliPetsV3 only renames {id} to {petId}: nothing is removed.
const cliPetsV3 = `{"openapi":"3.0.3","info":{"title":"Pets","version":"3"},"paths":{
"/pets/{petId}":{
  "get":{"parameters":[{"name":"petId","in":"path","required":true,"schema":{"type":"string"}}],"responses":{"200":{"description":"ok"}}},
  "delete":{"parameters":[{"name":"petId","in":"path","required":true,"schema":{"type":"string"}}],"responses":{"204":{"description":"gone"}}}}}}`

type cliEnv struct {
	t      *testing.T
	cat    *catalog.Catalog
	srv    *httptest.Server
	specID string
	dir    string
	files  int
}

// newCLIEnv runs the admin API with a "Pets" spec with a response on each
// operation.
func newCLIEnv(t *testing.T) *cliEnv {
	t.Helper()
	cat := catalogtest.NewCatalog(t)
	collector, traces := stats.NewCollector(), tracing.NewService(10)
	engine := proxy.NewEngine(cat, collector, traces)
	t.Cleanup(engine.Close)
	router := api.NewRouter(api.RouterConfig{Catalog: cat, StatsCollector: collector, TracingService: traces, ProxyEngine: engine})
	srv := httptest.NewServer(router.Handler())
	t.Cleanup(srv.Close)
	e := &cliEnv{t: t, cat: cat, srv: srv, dir: t.TempDir()}

	var spec struct {
		ID string `json:"id"`
	}
	e.post("/specs", map[string]string{"content": cliPetsV1, "basePath": "/p"}, &spec)
	e.specID = spec.ID
	e.post("/operations/"+catalogtest.OpID(spec.ID, "GET", "/pets/{id}")+"/responses",
		map[string]any{"name": "pet", "statusCode": 200, "enabled": true, "body": "pet",
			"conditions": []map[string]string{{"source": "path", "key": "id", "operator": "eq", "value": "7"}}}, nil)
	e.post("/operations/"+catalogtest.OpID(spec.ID, "DELETE", "/pets/{id}")+"/responses",
		map[string]any{"name": "gone", "statusCode": 204, "enabled": true}, nil)
	return e
}

func (e *cliEnv) post(path string, body, out any) {
	e.t.Helper()
	data, _ := json.Marshal(body)
	resp, err := http.Post(e.srv.URL+"/_api"+path, "application/json", bytes.NewReader(data))
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		e.t.Fatalf("POST %s: %d", path, resp.StatusCode)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *cliEnv) file(content string) string {
	e.t.Helper()
	e.files++
	p := filepath.Join(e.dir, fmt.Sprintf("openapi-%d.json", e.files))
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
	return p
}

// run runs the command with opts; answers, when not nil, makes it
// interactive and are its replies.
func (e *cliEnv) run(opts reimportOptions, answers []string) (string, error) {
	e.t.Helper()
	opts.server = e.srv.URL
	if opts.removedPolicy == "" {
		opts.removedPolicy = "orphan"
	}
	var out bytes.Buffer
	r := &reimporter{
		opts:   opts,
		client: e.srv.Client(),
		out:    &out,
		prompt: newPrompterFromReader(strings.NewReader(strings.Join(answers, "\n")+"\n"), &out, answers != nil),
		stdin:  strings.NewReader(""),
	}
	err := r.run()
	return out.String(), err
}

func (e *cliEnv) content() string {
	spec, _ := e.cat.View().Spec(e.specID)
	return spec.Content
}

func TestReimportCLIDryRun(t *testing.T) {
	e := newCLIEnv(t)
	out, err := e.run(reimportOptions{spec: e.specID, file: e.file(cliPetsV2), dryRun: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`Spec "Pets"`, "version 1 -> 2", "0 unchanged, 0 modified, 1 renamed, 0 restored, 0 added, 1 removed",
		"renamed   GET /pets/{id} -> GET /pets/{petId}  (param-rename; 1 response(s))",
		"removed   DELETE /pets/{id}", "Dry run: nothing applied.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if e.content() != cliPetsV1 {
		t.Fatal("dry run changed the spec")
	}
}

func TestReimportCLIRefusals(t *testing.T) {
	e := newCLIEnv(t)
	tests := []struct {
		name    string
		opts    reimportOptions
		answers []string
		want    string
	}{
		{"no spec", reimportOptions{file: "x"}, nil, "--spec is required"},
		{"no file", reimportOptions{spec: e.specID}, nil, "exactly one of --file and --undo"},
		{"bad policy", reimportOptions{spec: e.specID, file: "x", removedPolicy: "drop"}, nil, "--removed-policy"},
		{"stdin needs yes", reimportOptions{spec: e.specID, file: "-"}, nil, "add --yes or --dry-run"},
		{"unknown spec", reimportOptions{spec: "nope", file: e.file(cliPetsV2)}, nil, `no spec has the ID or name "nope"`},
		{"no undo yet", reimportOptions{spec: e.specID, undo: true}, nil, "no previous content"},
		{"removals need the flag", reimportOptions{spec: e.specID, file: e.file(cliPetsV2), yes: true}, nil, "rerun with --allow-removals"},
		{"not a terminal", reimportOptions{spec: e.specID, file: e.file(cliPetsV3)}, nil, "pass --yes"},
		{"answered no", reimportOptions{spec: e.specID, file: e.file(cliPetsV3)}, []string{"n"}, "not applied"},
		{"bad content", reimportOptions{spec: e.specID, file: e.file(`{"openapi":"3.0.3"}`), yes: true}, nil, "server answered 400"},
	}
	for _, tt := range tests {
		_, err := e.run(tt.opts, tt.answers)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want %q", tt.name, err, tt.want)
		}
	}
	if e.content() != cliPetsV1 {
		t.Fatal("a refused run changed the spec")
	}
}

func TestReimportCLIApplyAndUndo(t *testing.T) {
	e := newCLIEnv(t)

	// By name, interactively: confirm the removal, then the apply.
	out, err := e.run(reimportOptions{spec: "Pets", file: e.file(cliPetsV2), rewritePathParams: true}, []string{"y", "y"})
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if !strings.Contains(out, "The plan removes operations") || !strings.Contains(out, "Apply these changes?") {
		t.Fatalf("prompts missing:\n%s", out)
	}
	if !strings.Contains(out, "Applied: 1 renamed, 0 modified, 0 added, 1 removed, 0 restored.") || e.content() != cliPetsV2 {
		t.Fatalf("apply: %s", out)
	}
	if list := e.cat.View().Responses(catalogtest.OpID(e.specID, "GET", "/pets/{petId}")); len(list) != 1 || list[0].Conditions[0].Key != "petId" {
		t.Fatalf("response did not move and get rewritten: %v", list)
	}
	if !strings.Contains(out, "Path parameter references updated in 1 item(s).") {
		t.Fatalf("no rewrite reported:\n%s", out)
	}

	// Same content again: nothing to do.
	if out, err := e.run(reimportOptions{spec: e.specID, file: e.file(cliPetsV2), yes: true}, nil); err != nil || !strings.Contains(out, "No changes.") {
		t.Fatalf("same content: %v %s", err, out)
	}

	// Undo: nothing is removed, so --yes is enough.
	out, err = e.run(reimportOptions{spec: e.specID, undo: true, yes: true}, nil)
	if err != nil {
		t.Fatalf("undo: %v\n%s", err, out)
	}
	if !strings.Contains(out, "restored  DELETE /pets/{id}") || e.content() != cliPetsV1 {
		t.Fatalf("undo: %s", out)
	}
	// Undo rewrites path params back by default.
	if list := e.cat.View().Responses(catalogtest.OpID(e.specID, "GET", "/pets/{id}")); len(list) != 1 || list[0].Conditions[0].Key != "id" {
		t.Fatalf("response did not move back and get rewritten: %v", list)
	}

	// Asked not to, undo leaves references alone.
	if _, err := e.run(reimportOptions{spec: e.specID, undo: true, yes: true, allowRemovals: true, rewritePathParamsSet: true}, nil); err != nil {
		t.Fatal(err)
	}
	if list := e.cat.View().Responses(catalogtest.OpID(e.specID, "GET", "/pets/{petId}")); len(list) != 1 || list[0].Conditions[0].Key != "id" {
		t.Fatalf("undo without rewrite: %v", list)
	}
}

func TestReimportCLIAmbiguousName(t *testing.T) {
	e := newCLIEnv(t)
	e.post("/specs", map[string]string{"content": cliPetsV1, "basePath": "/q"}, nil)
	if _, err := e.run(reimportOptions{spec: "Pets", file: e.file(cliPetsV2), dryRun: true}, nil); err == nil || !strings.Contains(err.Error(), "2 specs are named") {
		t.Fatalf("err = %v", err)
	}
}

func TestDefaultServerURL(t *testing.T) {
	if got := defaultServerURL(); !strings.HasPrefix(got, "http://127.0.0.1:") {
		t.Fatalf("defaultServerURL = %s", got)
	}
}
