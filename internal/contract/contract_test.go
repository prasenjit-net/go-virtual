package contract

import (
	"context"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/parser"
)

// petstore loads test/petstore.yaml mounted at /p.
func petstore(t *testing.T) (*models.Spec, map[string]*models.Operation) {
	t.Helper()
	data, err := os.ReadFile("../../test/petstore.yaml")
	if err != nil {
		t.Fatal(err)
	}
	spec := &models.Spec{ID: "pets", Content: string(data), BasePath: "/p", Rev: 1}
	ops, err := parser.NewParser().ParseSpecOperations(spec.Content, spec.ID, spec.BasePath)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]*models.Operation{}
	for _, op := range ops {
		byKey[op.Method+" "+op.Path] = op
	}
	return spec, byKey
}

// trace builds a trace of method target (path and query, base path
// included) answered with status and a JSON body.
func trace(method, target string, headers map[string]string, body string, status int, respBody string) *models.Trace {
	u, _ := url.Parse(target)
	h := map[string][]string{}
	for k, v := range headers {
		h[k] = []string{v}
	}
	if body != "" {
		h["Content-Type"] = []string{"application/json"}
	}
	return &models.Trace{
		Request:  models.TraceRequest{Method: method, URL: target, Path: u.Path, Query: u.Query(), Headers: h, Body: body},
		Response: models.TraceResponse{StatusCode: status, Headers: map[string][]string{"Content-Type": {"application/json"}}, Body: respBody},
	}
}

func issueLines(c *models.SchemaCheck) []string {
	var out []string
	for _, i := range c.Issues {
		out = append(out, i.In+" "+i.Location)
	}
	return out
}

const okPet = `{"id":"pet-1","name":"Rex","status":"available"}`

func TestCheck(t *testing.T) {
	spec, ops := petstore(t)
	c := NewChecker()
	tests := []struct {
		name  string
		op    string
		tr    *models.Trace
		check bool
		want  []string
	}{
		{"valid list", "GET /pets", trace("GET", "/p/pets?limit=5&status=sold", nil, "", 200, "["+okPet+"]"), true, nil},
		{"limit not a number", "GET /pets", trace("GET", "/p/pets?limit=many", nil, "", 200, "[]"), true, []string{"request query.limit"}},
		{"limit too big and bad status", "GET /pets", trace("GET", "/p/pets?limit=500&status=lost", nil, "", 200, "[]"), true,
			[]string{"request query.limit", "request query.status"}},
		{"valid create", "POST /pets", trace("POST", "/p/pets", nil, `{"name":"Rex"}`, 201, okPet), true, nil},
		{"create without name", "POST /pets", trace("POST", "/p/pets", nil, `{"category":"dog"}`, 201, okPet), true, []string{"request body/name"}},
		{"create with wrong types", "POST /pets", trace("POST", "/p/pets", nil, `{"name":7,"tags":"x"}`, 201, okPet), true,
			[]string{"request body/name", "request body/tags"}},
		{"response missing and mistyped fields", "GET /pets/{petId}", trace("GET", "/p/pets/pet-1", nil, "", 200, `{"id":5,"status":"lost"}`), true,
			[]string{"response body/id", "response body/name", "response body/status"}},
		{"undeclared status", "GET /pets/{petId}", trace("GET", "/p/pets/pet-1", nil, "", 418, `{}`), true, []string{"response status"}},
		{"response not checked", "GET /pets/{petId}", trace("GET", "/p/pets/pet-1", nil, "", 418, `{}`), false, nil},
		{"missing required header", "GET /users/{userId}", trace("GET", "/p/users/u1", nil, "", 200, `{"id":"u1","username":"jo"}`), true,
			[]string{"request header.Authorization"}},
		{"with the header", "GET /users/{userId}", trace("GET", "/p/users/u1", map[string]string{"Authorization": "Bearer x"}, "", 200, `{"id":"u1","username":"jo"}`), true, nil},
	}
	for _, tt := range tests {
		op := ops[tt.op]
		if op == nil {
			t.Fatalf("%s: no operation %s", tt.name, tt.op)
		}
		got := c.Check(context.Background(), spec, op, tt.tr, tt.check)
		if got.Error != "" {
			t.Errorf("%s: error %s", tt.name, got.Error)
			continue
		}
		if !got.Request || got.Response != tt.check {
			t.Errorf("%s: checked request %v, response %v", tt.name, got.Request, got.Response)
		}
		if lines := issueLines(got); !slices.Equal(lines, tt.want) {
			t.Errorf("%s: issues\n got %v\nwant %v\n%+v", tt.name, lines, tt.want, got.Issues)
		}
		for _, i := range got.Issues {
			if i.Message == "" || strings.Count(i.Message, ": ") > 0 && strings.HasSuffix(i.Message, ": "+i.Message[:strings.Index(i.Message, ": ")]) {
				t.Errorf("%s: empty or repeated message: %+v", tt.name, i)
			}
		}
	}
}

// Messages say what is wrong without repeating the value, so they are safe
// to log.
func TestCheckMessagesLeaveValuesOut(t *testing.T) {
	spec, ops := petstore(t)
	got := NewChecker().Check(context.Background(), spec, ops["POST /pets"],
		trace("POST", "/p/pets", nil, `{"name":"SECRET-VALUE-123","status":"SECRET-STATUS"}`, 201, okPet), true)
	if len(got.Issues) == 0 {
		t.Fatal("want an issue for the bad status")
	}
	// Parameters that do not parse, or are not allowed.
	params := NewChecker().Check(context.Background(), spec, ops["GET /pets"],
		trace("GET", "/p/pets?limit=SECRET-LIMIT&status=SECRET-STATUS", nil, "", 200, "[]"), true)
	if len(params.Issues) != 2 {
		t.Fatalf("want 2 parameter issues, got %+v", params.Issues)
	}
	for _, i := range append(got.Issues, params.Issues...) {
		if i.Message == "" || strings.Contains(i.Message, "SECRET") {
			t.Errorf("message repeats the value: %s", i.Message)
		}
	}
}

func TestCheckUnusableSpec(t *testing.T) {
	spec, ops := petstore(t)
	c := NewChecker()
	op := ops["GET /pets"]

	broken := *spec
	broken.Content, broken.Rev = "not: [valid", 2
	if got := c.Check(context.Background(), &broken, op, trace("GET", "/p/pets", nil, "", 200, "[]"), true); got.Error == "" {
		t.Error("a spec that does not load should set Error")
	}

	// The operation is not in this content.
	other := *spec
	other.Content = `{"openapi":"3.0.3","info":{"title":"x","version":"1"},"paths":{}}`
	other.Rev = 3
	if got := c.Check(context.Background(), &other, op, trace("GET", "/p/pets", nil, "", 200, "[]"), true); !strings.Contains(got.Error, "no path /pets") {
		t.Errorf("error = %q", got.Error)
	}

	// Back at a good revision, the check works again.
	spec.Rev = 4
	if got := c.Check(context.Background(), spec, op, trace("GET", "/p/pets", nil, "", 200, "[]"), true); got.Error != "" || len(got.Issues) != 0 {
		t.Errorf("after reload: %+v", got)
	}
}

func TestCheckerCachesByRevision(t *testing.T) {
	spec, _ := petstore(t)
	c := NewChecker()
	d1, _ := c.document(spec)
	d2, _ := c.document(spec)
	if d1 != d2 {
		t.Error("same revision should reuse the document")
	}
	spec.Rev++
	if d3, _ := c.document(spec); d3 == d1 {
		t.Error("a new revision should reload the document")
	}
	c.Forget(map[string]bool{})
	if len(c.docs) != 0 {
		t.Error("Forget kept a document")
	}
}

func TestCheckCapsIssues(t *testing.T) {
	spec, ops := petstore(t)
	// Every item breaks three rules: id and status types, missing name.
	items := make([]string, 40)
	for i := range items {
		items[i] = `{"id":1,"status":2}`
	}
	got := NewChecker().Check(context.Background(), spec, ops["GET /pets"], trace("GET", "/p/pets", nil, "", 200, "["+strings.Join(items, ",")+"]"), true)
	if len(got.Issues) != MaxIssues+1 || !strings.HasPrefix(got.Issues[MaxIssues].Message, "and ") {
		t.Fatalf("issues = %d, last %+v", len(got.Issues), got.Issues[len(got.Issues)-1])
	}
}

func TestPathParams(t *testing.T) {
	if got := pathParams("/p/users/{userId}/orders/{id}", "/p/users/u1/orders/7"); got["userId"] != "u1" || got["id"] != "7" {
		t.Errorf("got %v", got)
	}
	if got := pathParams("/p/users/{userId}", "/p/other"); len(got) != 0 {
		t.Errorf("mismatch should give nothing, got %v", got)
	}
}
