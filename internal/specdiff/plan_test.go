package specdiff

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/parser"
)

const specID = "s1"

// op builds an operation as the parser would, with an explicit OpenAPI
// operationId when opID is not empty.
func op(method, path, opID string) *models.Operation {
	if opID == "" {
		opID = parser.DefaultOperationID(method, path)
	}
	return &models.Operation{
		ID:          parser.OperationID(specID, method, path),
		SpecID:      specID,
		Method:      method,
		Path:        path,
		OperationID: opID,
	}
}

func compute(t *testing.T, old []*models.Operation, orphans []models.OrphanedOperation, next []*models.Operation, ov Overrides) *Plan {
	t.Helper()
	p, err := Compute(old, orphans, next, ov)
	if err != nil {
		t.Fatalf("Compute: %v", err)
	}
	return p
}

// lines renders a plan's entries as "kind how OLD -> NEW", for comparison.
func lines(p *Plan) []string {
	var out []string
	for _, e := range p.Operations {
		s := string(e.Kind)
		if e.How != "" {
			s += " " + string(e.How)
		}
		if e.Old != nil {
			s += " " + e.Old.Method + " " + e.Old.Path
		}
		if e.New != nil {
			s += " -> " + e.New.Method + " " + e.New.Path
		}
		out = append(out, s)
	}
	return out
}

func assertLines(t *testing.T, p *Plan, want ...string) {
	t.Helper()
	got := lines(p)
	if !slices.Equal(got, want) {
		t.Fatalf("plan:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestExactMatch(t *testing.T) {
	old := []*models.Operation{op("GET", "/pets", ""), op("POST", "/pets", "")}
	next := []*models.Operation{op("POST", "/pets", ""), op("GET", "/pets", "")}
	p := compute(t, old, nil, next, Overrides{})
	assertLines(t, p,
		"unchanged exact GET /pets -> GET /pets",
		"unchanged exact POST /pets -> POST /pets",
	)
	if p.Summary.Unchanged != 2 || len(p.Moves()) != 0 || len(p.Removed()) != 0 {
		t.Fatalf("summary %+v, moves %v", p.Summary, p.Moves())
	}
}

func TestModifiedFields(t *testing.T) {
	base := func() *models.Operation {
		o := op("POST", "/pets", "")
		o.Summary, o.Description, o.Tags = "s", "d", []string{"a", "b"}
		o.DeclaredPathParams, o.DeclaredQueryParams = []string{"p"}, []string{"q1", "q2"}
		o.DeclaredHeaderParams, o.DeclaredBodyFields = []string{"h"}, []string{"name"}
		o.HasRequestBody = true
		o.ExampleResponse = &models.ExampleResponse{StatusCode: 201, Body: "{}", Headers: map[string]string{"X": "1"}}
		return o
	}
	cases := []struct {
		field  string
		change func(*models.Operation)
	}{
		{ChangeSummary, func(o *models.Operation) { o.Summary = "other" }},
		{ChangeDescription, func(o *models.Operation) { o.Description = "other" }},
		{ChangeTags, func(o *models.Operation) { o.Tags = []string{"a"} }},
		{ChangeDeclaredPathParams, func(o *models.Operation) { o.DeclaredPathParams = nil }},
		{ChangeDeclaredQueryParams, func(o *models.Operation) { o.DeclaredQueryParams = []string{"q1", "q3"} }},
		{ChangeDeclaredHeaderParams, func(o *models.Operation) { o.DeclaredHeaderParams = []string{"h", "i"} }},
		{ChangeDeclaredBodyFields, func(o *models.Operation) { o.DeclaredBodyFields = []string{"title"} }},
		{ChangeHasRequestBody, func(o *models.Operation) { o.HasRequestBody = false }},
		{ChangeExampleResponse, func(o *models.Operation) { o.ExampleResponse.Headers = map[string]string{"X": "2"} }},
		{ChangeExampleResponse, func(o *models.Operation) { o.ExampleResponse = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.field, func(t *testing.T) {
			n := base()
			tc.change(n)
			p := compute(t, []*models.Operation{base()}, nil, []*models.Operation{n}, Overrides{})
			e := p.Operations[0]
			if e.Kind != KindModified || !slices.Equal(e.Changes, []string{tc.field}) {
				t.Fatalf("entry %+v, want modified with %s", e, tc.field)
			}
		})
	}

	// Order does not matter for lists.
	n := base()
	n.Tags = []string{"b", "a"}
	n.DeclaredQueryParams = []string{"q2", "q1"}
	p := compute(t, []*models.Operation{base()}, nil, []*models.Operation{n}, Overrides{})
	if p.Operations[0].Kind != KindUnchanged {
		t.Fatalf("reordered lists reported as %+v", p.Operations[0])
	}
}

func TestParamRename(t *testing.T) {
	old := []*models.Operation{op("GET", "/users/{id}/posts/{postId}", "")}
	next := []*models.Operation{op("GET", "/users/{userId}/posts/{postId}", "")}
	p := compute(t, old, nil, next, Overrides{})
	assertLines(t, p, "renamed param-rename GET /users/{id}/posts/{postId} -> GET /users/{userId}/posts/{postId}")
	e := p.Operations[0]
	if len(e.ParamRenames) != 1 || e.ParamRenames["id"] != "userId" {
		t.Fatalf("paramRenames = %v", e.ParamRenames)
	}
	if !slices.Contains(e.Changes, ChangePath) {
		t.Errorf("changes = %v, want path", e.Changes)
	}
	if got := p.Moves(); got[old[0].ID] != next[0].ID || len(got) != 1 {
		t.Fatalf("moves = %v", got)
	}
}

func TestOperationIDRename(t *testing.T) {
	old := []*models.Operation{op("GET", "/v1/users", "listUsers")}
	next := []*models.Operation{op("GET", "/v2/users", "listUsers")}
	p := compute(t, old, nil, next, Overrides{})
	assertLines(t, p, "renamed operation-id GET /v1/users -> GET /v2/users")
	if p.Operations[0].ParamRenames != nil {
		t.Error("paramRenames set for a different path")
	}
}

func TestGeneratedOperationIDsAreNotMatched(t *testing.T) {
	// Without an explicit operationId, both get "get_..." IDs built from the
	// path, which would never be equal anyway; an explicit one equal to the
	// generated form of the other path is not trusted either.
	old := []*models.Operation{op("GET", "/v1/users", "get_v2_users")}
	next := []*models.Operation{op("GET", "/v2/users", "")}
	p := compute(t, old, nil, next, Overrides{})
	assertLines(t, p, "removed GET /v1/users", "added -> GET /v2/users")
}

func TestMethodChangeIsNotMatched(t *testing.T) {
	old := []*models.Operation{op("PUT", "/pets/{id}", "updatePet")}
	next := []*models.Operation{op("PATCH", "/pets/{petId}", "updatePet")}
	p := compute(t, old, nil, next, Overrides{})
	assertLines(t, p, "removed PUT /pets/{id}", "added -> PATCH /pets/{petId}")

	// It can be paired by hand.
	p = compute(t, old, nil, next, Overrides{Renames: []Rename{{FromID: old[0].ID, ToMethod: "patch", ToPath: "/pets/{petId}"}}})
	assertLines(t, p, "renamed manual PUT /pets/{id} -> PATCH /pets/{petId}")
	if c := p.Operations[0].Changes; !slices.Contains(c, ChangeMethod) || p.Operations[0].ParamRenames != nil {
		t.Fatalf("entry %+v", p.Operations[0])
	}
}

func TestAmbiguity(t *testing.T) {
	// Two old operations could both be GET /a/{} in the new content.
	t.Run("two to one", func(t *testing.T) {
		old := []*models.Operation{op("GET", "/a/{x}", ""), op("GET", "/a/{y}", "")}
		next := []*models.Operation{op("GET", "/a/{z}", "")}
		p := compute(t, old, nil, next, Overrides{})
		assertLines(t, p, "removed GET /a/{x}", "removed GET /a/{y}", "added -> GET /a/{z}")
		if len(p.Ambiguous) != 1 || p.Ambiguous[0].By != HowParamRename || len(p.Ambiguous[0].Old) != 2 || len(p.Ambiguous[0].New) != 1 {
			t.Fatalf("ambiguous = %+v", p.Ambiguous)
		}
		if p.Summary.Ambiguous != 1 {
			t.Errorf("summary %+v", p.Summary)
		}

		// Pairing one by hand resolves it: the other is simply removed.
		p = compute(t, old, nil, next, Overrides{Renames: []Rename{{FromID: old[1].ID, ToMethod: "GET", ToPath: "/a/{z}"}}})
		assertLines(t, p, "removed GET /a/{x}", "renamed manual GET /a/{y} -> GET /a/{z}")
		if len(p.Ambiguous) != 0 {
			t.Fatalf("ambiguous = %+v", p.Ambiguous)
		}
	})
	t.Run("one to two", func(t *testing.T) {
		old := []*models.Operation{op("GET", "/a", "list")}
		next := []*models.Operation{op("GET", "/b", "list"), op("GET", "/c", "list")}
		p := compute(t, old, nil, next, Overrides{})
		if len(p.Ambiguous) != 1 || p.Ambiguous[0].By != HowOperationID || len(p.Ambiguous[0].New) != 2 {
			t.Fatalf("ambiguous = %+v", p.Ambiguous)
		}
		if p.Summary.Removed != 1 || p.Summary.Added != 2 {
			t.Fatalf("summary %+v", p.Summary)
		}
	})
	t.Run("later pass resolves", func(t *testing.T) {
		// Param-rename cannot choose, but explicit operationIds can.
		old := []*models.Operation{op("GET", "/a/{x}", "one"), op("GET", "/a/{y}", "two")}
		next := []*models.Operation{op("GET", "/a/{p}", "two"), op("GET", "/a/{q}", "one")}
		p := compute(t, old, nil, next, Overrides{})
		assertLines(t, p,
			"renamed operation-id GET /a/{y} -> GET /a/{p}",
			"renamed operation-id GET /a/{x} -> GET /a/{q}",
		)
		if len(p.Ambiguous) != 0 {
			t.Fatalf("ambiguous = %+v", p.Ambiguous)
		}
	})
}

func TestRejectRenames(t *testing.T) {
	old := []*models.Operation{op("GET", "/users/{id}", "")}
	next := []*models.Operation{op("GET", "/users/{userId}", "")}
	p := compute(t, old, nil, next, Overrides{RejectRenames: []string{old[0].ID}})
	assertLines(t, p, "removed GET /users/{id}", "added -> GET /users/{userId}")
}

func TestOverrideErrors(t *testing.T) {
	old := []*models.Operation{op("GET", "/pets", ""), op("GET", "/old", "")}
	next := []*models.Operation{op("GET", "/pets", ""), op("GET", "/new", "")}
	cases := map[string]Overrides{
		"unknown reject":         {RejectRenames: []string{"nope"}},
		"unknown source":         {Renames: []Rename{{FromID: "nope", ToMethod: "GET", ToPath: "/new"}}},
		"source already matched": {Renames: []Rename{{FromID: old[0].ID, ToMethod: "GET", ToPath: "/new"}}},
		"unknown target":         {Renames: []Rename{{FromID: old[1].ID, ToMethod: "GET", ToPath: "/missing"}}},
		"target already matched": {Renames: []Rename{{FromID: old[1].ID, ToMethod: "GET", ToPath: "/pets"}}},
		"target twice": {Renames: []Rename{
			{FromID: old[1].ID, ToMethod: "GET", ToPath: "/new"},
			{FromID: old[1].ID, ToMethod: "GET", ToPath: "/new"},
		}},
	}
	for name, ov := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Compute(old, nil, next, ov); !errors.Is(err, ErrOverride) {
				t.Fatalf("error = %v, want ErrOverride", err)
			}
		})
	}
}

func TestOrphans(t *testing.T) {
	gone := op("DELETE", "/pets/{id}", "deletePet")
	orphans := []models.OrphanedOperation{
		{ID: gone.ID, Method: "delete", Path: "/pets/{id}", OperationID: "deletePet", OrphanedAt: time.Unix(100, 0)},
		{ID: "o-renamed", Method: "GET", Path: "/legacy/{x}"},
		{ID: "o-stays", Method: "GET", Path: "/stays"},
	}
	old := []*models.Operation{op("GET", "/pets", "")}
	next := []*models.Operation{op("GET", "/pets", ""), op("DELETE", "/pets/{id}", "deletePet"), op("GET", "/legacy/{y}", "")}

	p := compute(t, old, orphans, next, Overrides{})
	assertLines(t, p,
		"renamed param-rename GET /legacy/{x} -> GET /legacy/{y}",
		"unchanged exact GET /pets -> GET /pets",
		"restored exact DELETE /pets/{id} -> DELETE /pets/{id}",
	)
	if !p.Operations[0].Old.Orphan || p.Operations[2].Old.Orphan != true {
		t.Error("orphan entries not marked")
	}
	if got := p.Moves(); len(got) != 1 || got["o-renamed"] != next[2].ID {
		t.Fatalf("moves = %v", got)
	}
	if len(p.KeptOrphans) != 1 || p.KeptOrphans[0].ID != "o-stays" {
		t.Fatalf("kept = %+v", p.KeptOrphans)
	}
	if got := p.Orphans(true, time.Now()); len(got) != 1 || got[0].ID != "o-stays" {
		t.Fatalf("orphans after = %+v", got)
	}
}

func TestRemovedBecomeOrphans(t *testing.T) {
	old := []*models.Operation{op("GET", "/pets", ""), op("POST", "/pets", "createPet")}
	old[1].Summary = "Create"
	orphans := []models.OrphanedOperation{{ID: "o1", Method: "GET", Path: "/a"}}
	next := []*models.Operation{op("GET", "/pets", "")}
	p := compute(t, old, orphans, next, Overrides{})
	now := time.Unix(200, 0)

	got := p.Orphans(true, now)
	if len(got) != 2 || got[1].ID != old[1].ID || got[1].Method != "POST" || got[1].OperationID != "createPet" || got[1].Summary != "Create" || !got[1].OrphanedAt.Equal(now) {
		t.Fatalf("orphans = %+v", got)
	}
	if got := p.Orphans(false, now); len(got) != 1 || got[0].ID != "o1" {
		t.Fatalf("orphans without removed = %+v", got)
	}
}

func TestHashIsStable(t *testing.T) {
	a := []*models.Operation{op("GET", "/a", ""), op("GET", "/b/{x}", ""), op("POST", "/c", "")}
	b := []*models.Operation{op("GET", "/b/{y}", ""), op("GET", "/a", ""), op("PUT", "/d", "")}
	extra := map[string]int{"z": 1, "a": 2}

	h1 := compute(t, a, nil, b, Overrides{}).Hash(extra)
	ra, rb := slices.Clone(a), slices.Clone(b)
	slices.Reverse(ra)
	slices.Reverse(rb)
	h2 := compute(t, ra, nil, rb, Overrides{}).Hash(map[string]int{"a": 2, "z": 1})
	if h1 != h2 || !strings.HasPrefix(h1, "sha256:") || len(h1) != len("sha256:")+64 {
		t.Fatalf("hashes %s and %s", h1, h2)
	}
	if h3 := compute(t, a, nil, b, Overrides{}).Hash(map[string]int{"z": 2}); h3 == h1 {
		t.Fatal("extra not part of the hash")
	}
	if h4 := compute(t, a, nil, b, Overrides{RejectRenames: []string{a[1].ID}}).Hash(extra); h4 == h1 {
		t.Fatal("overrides that change the plan do not change the hash")
	}
}

func TestEmptyPlanEncodesLists(t *testing.T) {
	p := compute(t, nil, nil, nil, Overrides{})
	if p.Operations == nil || p.Ambiguous == nil || p.KeptOrphans == nil {
		t.Fatal("nil lists would encode as null")
	}
}

// TestParsedSpecs runs the planner on operations parsed from two versions of
// a document.
func TestParsedSpecs(t *testing.T) {
	v1 := `openapi: 3.0.0
info: {title: Users, version: "1"}
paths:
  /users:
    get:
      operationId: listUsers
      responses: {"200": {description: ok}}
  /users/{id}:
    get:
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      responses: {"200": {description: ok}}
    delete:
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      responses: {"204": {description: gone}}
`
	v2 := `openapi: 3.0.0
info: {title: Users, version: "2"}
paths:
  /v2/users:
    get:
      operationId: listUsers
      parameters: [{name: page, in: query, schema: {type: integer}}]
      responses: {"200": {description: ok}}
  /users/{userId}:
    get:
      parameters: [{name: userId, in: path, required: true, schema: {type: string}}]
      responses: {"200": {description: ok}}
  /users/{userId}/posts:
    get:
      parameters: [{name: userId, in: path, required: true, schema: {type: string}}]
      responses: {"200": {description: ok}}
`
	pr := parser.NewParser()
	old, err := pr.ParseSpecOperations(v1, specID, "")
	if err != nil {
		t.Fatal(err)
	}
	next, err := pr.ParseSpecOperations(v2, specID, "")
	if err != nil {
		t.Fatal(err)
	}
	p := compute(t, old, nil, next, Overrides{})
	assertLines(t, p,
		"removed DELETE /users/{id}",
		"renamed param-rename GET /users/{id} -> GET /users/{userId}",
		"added -> GET /users/{userId}/posts",
		"renamed operation-id GET /users -> GET /v2/users",
	)
	if c := p.Operations[3].Changes; !slices.Contains(c, ChangeDeclaredQueryParams) {
		t.Errorf("listUsers changes = %v, want declaredQueryParams", c)
	}
	if c := p.Operations[1].Changes; !slices.Contains(c, ChangeDeclaredPathParams) {
		t.Errorf("get user changes = %v, want declaredPathParams", c)
	}
}
