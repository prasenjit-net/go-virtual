// Package catalogtest builds catalogs for tests.
package catalogtest

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/parser"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// NewCatalog returns a catalog on a fresh in-memory backend.
func NewCatalog(t testing.TB) *catalog.Catalog {
	t.Helper()
	return Open(t, storage.NewMemoryBackend())
}

// Open returns a catalog on b, closed when the test ends.
func Open(t testing.TB, b storage.Backend) *catalog.Catalog {
	t.Helper()
	c, err := catalog.Open(t.Context(), b, catalog.Options{})
	if err != nil {
		t.Fatalf("catalog.Open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// NewLegacyStore returns a LegacyStore on a fresh in-memory catalog.
func NewLegacyStore(t testing.TB) *catalog.LegacyStore {
	t.Helper()
	return catalog.NewLegacyStore(NewCatalog(t))
}

// OpenLegacyStore returns a LegacyStore on a catalog over b.
func OpenLegacyStore(t testing.TB, b storage.Backend) *catalog.LegacyStore {
	t.Helper()
	return catalog.NewLegacyStore(Open(t, b))
}

// OpID returns the ID of the operation a spec defines for method and path.
func OpID(specID, method, path string) string { return parser.OperationID(specID, method, path) }

// AddSpec stores spec, together with the operations ops describe. Unless
// spec.Content is set, it is generated from ops (see SpecContent). Each op
// is then replaced, in place, by the operation the catalog derived, so its
// ID and FullPath are the real ones; a SignatureConfig set on an op is
// stored as that operation's settings.
func AddSpec(t testing.TB, s storage.Storage, spec *models.Spec, ops ...*models.Operation) {
	t.Helper()
	if spec.Content == "" {
		spec.Content = SpecContent(ops...)
	}
	if err := s.CreateSpec(spec); err != nil {
		t.Fatalf("AddSpec %s: %v", spec.ID, err)
	}
	for _, op := range ops {
		id := OpID(spec.ID, op.Method, op.Path)
		if op.SignatureConfig != nil {
			settings := *op
			settings.ID, settings.SpecID = id, spec.ID
			if err := s.UpdateOperation(&settings); err != nil {
				t.Fatalf("AddSpec %s: settings for %s %s: %v", spec.ID, op.Method, op.Path, err)
			}
		}
		derived, err := s.GetOperation(id)
		if err != nil {
			t.Fatalf("AddSpec %s: %s %s was not derived: %v", spec.ID, op.Method, op.Path, err)
		}
		*op = *derived
	}
}

// AddOp makes sure spec specID defines method and path, and returns the
// operation's ID. The spec is created (enabled, no base path) if it does not
// exist; otherwise the operation is added to its generated content. Use it in
// tests that need an operation to attach responses, bindings or mappings to.
func AddOp(t testing.TB, s storage.Storage, specID, method, path string) string {
	t.Helper()
	op := &models.Operation{Method: strings.ToUpper(method), Path: path}
	spec, err := s.GetSpec(specID)
	if err != nil {
		AddSpec(t, s, &models.Spec{ID: specID, Name: specID, Enabled: true}, op)
		return op.ID
	}
	existing, _ := s.GetOperationsBySpec(specID)
	for _, e := range existing {
		if e.Method == op.Method && e.Path == path {
			return e.ID
		}
	}
	spec.Content = SpecContent(append(existing, op)...)
	if err := s.UpdateSpec(spec); err != nil {
		t.Fatalf("AddOp %s %s %s: %v", specID, method, path, err)
	}
	return OpID(specID, method, path)
}

var pathParam = regexp.MustCompile(`\{([^}/]+)\}`)

// SpecContent returns OpenAPI 3 JSON defining one operation per op, from its
// Method and Path. Path parameters come from the path template; query and
// header parameters from DeclaredQueryParams and DeclaredHeaderParams; a JSON
// request body when HasRequestBody or DeclaredBodyFields is set; and a
// response with the op's ExampleResponse (body as a string example, so it is
// returned verbatim), or a plain 200.
func SpecContent(ops ...*models.Operation) string {
	paths := map[string]map[string]any{}
	for _, op := range ops {
		item := paths[op.Path]
		if item == nil {
			item = map[string]any{}
			paths[op.Path] = item
		}
		item[strings.ToLower(op.Method)] = operationDoc(op)
	}
	doc := map[string]any{
		"openapi": "3.0.3",
		"info":    map[string]any{"title": "test", "version": "1.0.0"},
		"paths":   paths,
	}
	b, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func operationDoc(op *models.Operation) map[string]any {
	str := map[string]any{"type": "string"}
	var params []any
	for _, m := range pathParam.FindAllStringSubmatch(op.Path, -1) {
		params = append(params, map[string]any{"name": m[1], "in": "path", "required": true, "schema": str})
	}
	for _, q := range op.DeclaredQueryParams {
		params = append(params, map[string]any{"name": q, "in": "query", "schema": str})
	}
	for _, h := range op.DeclaredHeaderParams {
		params = append(params, map[string]any{"name": h, "in": "header", "schema": str})
	}
	out := map[string]any{"responses": responsesDoc(op.ExampleResponse)}
	if op.OperationID != "" {
		out["operationId"] = op.OperationID
	}
	if op.Summary != "" {
		out["summary"] = op.Summary
	}
	if len(op.Tags) > 0 {
		out["tags"] = op.Tags
	}
	if len(params) > 0 {
		out["parameters"] = params
	}
	if op.HasRequestBody || len(op.DeclaredBodyFields) > 0 {
		props := map[string]any{}
		for _, f := range op.DeclaredBodyFields {
			props[strings.SplitN(f, ".", 2)[0]] = map[string]any{}
		}
		schema := map[string]any{"type": "object"}
		if len(props) > 0 {
			schema["properties"] = props
		}
		out["requestBody"] = map[string]any{
			"content": map[string]any{"application/json": map[string]any{"schema": schema}},
		}
	}
	return out
}

func responsesDoc(ex *models.ExampleResponse) map[string]any {
	if ex == nil {
		return map[string]any{"200": map[string]any{"description": "ok"}}
	}
	resp := map[string]any{"description": "example"}
	if len(ex.Headers) > 0 {
		names := make([]string, 0, len(ex.Headers))
		for n := range ex.Headers {
			names = append(names, n)
		}
		sort.Strings(names)
		headers := map[string]any{}
		for _, n := range names {
			headers[n] = map[string]any{"schema": map[string]any{"type": "string"}, "example": ex.Headers[n]}
		}
		resp["headers"] = headers
	}
	if ex.Body != "" {
		resp["content"] = map[string]any{"application/json": map[string]any{"example": ex.Body}}
	}
	code := ex.StatusCode
	if code == 0 {
		code = 200
	}
	return map[string]any{strconv.Itoa(code): resp}
}
