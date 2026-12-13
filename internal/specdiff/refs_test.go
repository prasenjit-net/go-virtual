package specdiff

import (
	"slices"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/parser"
)

func pathCond(key string) models.Condition {
	return models.Condition{Source: SourcePath, Key: key, Operator: "eq", Value: "1"}
}

// fullConfig uses the path param "id" in every place FindRefs looks, plus
// the query param "page" and the header "X-Tenant".
func fullConfig() Config {
	tree := &models.ConditionNode{Operator: "AND", Children: []*models.ConditionNode{
		{Condition: &models.Condition{Source: SourcePath, Key: "id", Operator: "exists"}},
		{Condition: &models.Condition{Source: SourceQuery, Key: "page", Operator: "exists"}},
	}}
	return Config{
		Responses: []*models.ResponseConfig{
			{ID: "cond", Name: "By condition", Conditions: []models.Condition{pathCond("id")}},
			{ID: "tree", Name: "By tree", ConditionTree: tree},
			{ID: "body", Name: "By body", Body: `{"id": "{{.Path.id}}", "other": "{{.Path.identity}}"}`},
			{ID: "hdr", Name: "By header", Headers: map[string]string{"Location": `/users/{{path "id"}}`}},
			{ID: "val", Name: "By value", Conditions: []models.Condition{{Source: SourceHeader, Key: "X-Tenant", Operator: "eq", Value: "{{.Path.id}}"}}},
			{ID: "coll", Name: "Collection", Kind: models.ResponseKindCollection, CollectionResponse: &models.CollectionResponseConfig{
				Primary:   models.CollectionQuery{CollectionName: "users", FilterRules: []models.CollectionFilter{{TargetPath: "id", Value: models.ValueBinding{Source: models.ValueSourcePath, Key: "id"}}}},
				Overrides: []models.FieldOverride{{TargetPath: "self", Value: models.ValueBinding{Source: models.ValueSourcePath, Key: "id"}}},
			}},
			{ID: "none", Name: "Unrelated", Body: `{{.Path.other}}`, Conditions: []models.Condition{pathCond("other")}},
		},
		Mappings: []*models.CollectionMapping{
			{ID: "m1", Name: "Find user", OperationID: "op", FilterRules: []models.FieldMappingRule{{TargetField: "id", SourceType: SourcePath, SourceKey: "id"}}},
			{ID: "m2", Name: "Save", ResponseConfigID: "cond", DataRules: []models.FieldMappingRule{{TargetField: "tenant", SourceType: SourceHeader, SourceKey: "x-tenant"}}},
		},
		Validations: []*models.ValidationRule{
			{ID: "v1", Name: "has id", ConditionTree: &models.ConditionNode{Condition: &models.Condition{Source: SourcePath, Key: "id", Operator: "exists"}}},
			{ID: "v2", Name: "outcome", OnFailure: map[string]string{"message": `no user {{index .Path "id"}}`}},
		},
		Settings: &models.OperationSettings{ID: "op", SignatureConfig: &models.SignatureConfig{PathParams: []string{"id"}, QueryParams: []string{"page"}}},
	}
}

func refIDs(refs []ConfigRef) []string {
	var out []string
	for _, r := range refs {
		s := string(r.Type) + ":" + r.ID
		if r.Spec {
			s += ":spec"
		}
		out = append(out, s)
	}
	return out
}

func TestFindRefs(t *testing.T) {
	spec := SpecConfig{
		ModePolicy: models.ModePolicy{AI: models.ConditionalModeConfig{Conditions: []models.Condition{pathCond("id")}}},
		Mappings:   []*models.CollectionMapping{{ID: "sm", SpecID: specID, FilterRules: []models.FieldMappingRule{{SourceType: SourcePath, SourceKey: "id"}}}},
		Validations: []*models.ValidationRule{{ID: "sv", SpecID: specID,
			ConditionTree: &models.ConditionNode{Condition: &models.Condition{Source: SourceQuery, Key: "page", Operator: "exists"}}}},
	}
	tests := []struct {
		source, key string
		want        []string
	}{
		{SourcePath, "id", []string{
			"responseCondition:cond", "responseCondition:tree", "responseTemplate:body", "responseTemplate:hdr",
			"responseCondition:val", "collectionResponse:coll", "collectionMapping:m1", "validationRule:v1",
			"validationRule:v2", "signatureConfig:op", "collectionMapping:sm:spec", "modePolicy:ai:spec",
		}},
		{SourceQuery, "page", []string{"responseCondition:tree", "signatureConfig:op", "validationRule:sv:spec"}},
		{SourceHeader, "x-TENANT", []string{"responseCondition:val", "collectionMapping:m2"}},
		{SourcePath, "missing", nil},
	}
	for _, tt := range tests {
		got := refIDs(FindRefs(fullConfig(), spec, tt.source, tt.key))
		if !slices.Equal(got, tt.want) {
			t.Errorf("FindRefs(%s, %s):\n got %v\nwant %v", tt.source, tt.key, got, tt.want)
		}
	}
}

func TestFindRefsBody(t *testing.T) {
	cfg := Config{Responses: []*models.ResponseConfig{
		{ID: "a", Conditions: []models.Condition{{Source: SourceBody, Key: "user.email"}}},
		{ID: "b", Conditions: []models.Condition{{Source: SourceBody, Key: "$.user"}}},
		{ID: "c", Conditions: []models.Condition{{Source: SourceBody, Key: "username"}}},
	}}
	if got := refIDs(FindRefs(cfg, SpecConfig{}, SourceBody, "user")); !slices.Equal(got, []string{"responseCondition:a", "responseCondition:b"}) {
		t.Errorf("body refs = %v", got)
	}
}

func TestTemplateRefs(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{`{{.Path.id}}`, true},
		{`{{ .Path.id | upper }}`, true},
		{`{{path "id"}}`, true},
		{"{{path `id`}}", true},
		{`{{index .Path "id"}}`, true},
		{`{{path.id}}`, true},
		{`{{.path.id}}`, true},
		{`{{.Path.idx}}`, false},
		{`{{path "idx"}}`, false},
		{`{{.Query.id}}`, false},
		{`{{query "id"}}`, false},
		{`id`, false},
	}
	for _, tt := range tests {
		if got := TemplateRefs(tt.text, "id"); got != tt.want {
			t.Errorf("TemplateRefs(%q) = %v, want %v", tt.text, got, tt.want)
		}
	}
	if TemplateRefs(`{{.Path.id}}`) {
		t.Error("no names should match nothing")
	}
}

func TestRewritePathParams(t *testing.T) {
	cfg := fullConfig()
	changed := RewritePathParams(cfg, map[string]string{"id": "userId"})

	var ids []string
	for _, e := range changed {
		ids = append(ids, string(e.EntityKind())+":"+e.EntityID())
	}
	want := []string{
		"response:cond", "response:tree", "response:body", "response:hdr", "response:val", "response:coll",
		"collection_mapping:m1", "validation_rule:v1", "validation_rule:v2", "operation_settings:op",
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("changed:\n got %v\nwant %v", ids, want)
	}
	if refs := FindRefs(cfg, SpecConfig{}, SourcePath, "id"); len(refs) != 0 {
		t.Errorf("refs to id left after rewrite: %v", refIDs(refs))
	}
	r := cfg.Responses
	if r[0].Conditions[0].Key != "userId" || r[1].ConditionTree.Children[0].Condition.Key != "userId" {
		t.Error("condition keys not rewritten")
	}
	if r[1].ConditionTree.Children[1].Condition.Key != "page" {
		t.Error("query condition changed")
	}
	if r[2].Body != `{"id": "{{.Path.userId}}", "other": "{{.Path.identity}}"}` {
		t.Errorf("body = %s", r[2].Body)
	}
	if r[3].Headers["Location"] != `/users/{{path "userId"}}` {
		t.Errorf("header = %s", r[3].Headers["Location"])
	}
	if r[4].Conditions[0].Value != "{{.Path.userId}}" || r[4].Conditions[0].Key != "X-Tenant" {
		t.Errorf("condition value = %+v", r[4].Conditions[0])
	}
	cr := r[5].CollectionResponse
	if cr.Primary.FilterRules[0].Value.Key != "userId" || cr.Overrides[0].Value.Key != "userId" || cr.Primary.FilterRules[0].TargetPath != "id" {
		t.Errorf("collection response = %+v", cr)
	}
	if r[6].Body != `{{.Path.other}}` {
		t.Error("unrelated response changed")
	}
	if cfg.Mappings[0].FilterRules[0].SourceKey != "userId" || cfg.Mappings[0].FilterRules[0].TargetField != "id" {
		t.Errorf("mapping = %+v", cfg.Mappings[0].FilterRules[0])
	}
	if cfg.Validations[1].OnFailure["message"] != `no user {{index .Path "userId"}}` {
		t.Errorf("outcome = %s", cfg.Validations[1].OnFailure["message"])
	}
	if !slices.Equal(cfg.Settings.SignatureConfig.PathParams, []string{"userId"}) {
		t.Errorf("signature = %v", cfg.Settings.SignatureConfig.PathParams)
	}

	if RewritePathParams(fullConfig(), nil) != nil {
		t.Error("no renames should change nothing")
	}
}

func TestRewritePathParamsSwap(t *testing.T) {
	cfg := Config{Responses: []*models.ResponseConfig{{
		ID:         "r",
		Conditions: []models.Condition{pathCond("a"), pathCond("b")},
		Body:       `{{.Path.a}}/{{.Path.b}}`,
	}}}
	RewritePathParams(cfg, map[string]string{"a": "b", "b": "a"})
	r := cfg.Responses[0]
	if r.Conditions[0].Key != "b" || r.Conditions[1].Key != "a" || r.Body != `{{.Path.b}}/{{.Path.a}}` {
		t.Errorf("swap: %+v %s", r.Conditions, r.Body)
	}
}

func kinds(ws []Warning) []string {
	var out []string
	for _, w := range ws {
		s := string(w.Kind)
		if w.Param != "" {
			s += " " + w.Source + ":" + w.Param
		}
		if w.Operation != "" {
			s += " @" + w.Operation
		}
		out = append(out, s)
	}
	return out
}

func TestWarnings(t *testing.T) {
	oldGet := op("GET", "/users/{id}", "")
	oldGet.DeclaredQueryParams = []string{"page", "size"}
	oldGet.DeclaredHeaderParams = []string{"X-Tenant"}
	oldPost := op("POST", "/users", "createUser")
	oldPost.DeclaredBodyFields = []string{"user", "user.email", "user.name", "age"}

	newGet := op("GET", "/users/{userId}", "")
	newGet.DeclaredQueryParams = []string{"size"}
	newGet.DeclaredHeaderParams = []string{"x-tenant"} // same header, other case
	newPost := op("POST", "/v2/users", "createUser")
	newPost.DeclaredBodyFields = []string{"age"}

	plan := compute(t, []*models.Operation{oldGet, oldPost}, nil, []*models.Operation{newGet, newPost}, Overrides{})

	configs := map[string]Config{
		oldGet.ID: fullConfig(),
		oldPost.ID: {Responses: []*models.ResponseConfig{
			{ID: "email", Conditions: []models.Condition{{Source: SourceBody, Key: "user.email", Operator: "exists"}}},
			{ID: "rec", Name: "Recorded", Recorded: true},
			{ID: "c404", Name: "Not found", StatusCode: 404, Kind: models.ResponseKindCollection, CollectionResponse: &models.CollectionResponseConfig{}},
			{ID: "c201", Name: "Created", StatusCode: 201, Kind: models.ResponseKindCollection, CollectionResponse: &models.CollectionResponseConfig{TemplateRef: "full"}},
			{ID: "m404", Name: "Manual 404", StatusCode: 404},
		}},
	}
	in := WarningInput{
		Config: func(id string) Config { return configs[id] },
		OldResponses: map[string][]parser.DeclaredResponse{
			"POST /users": {{StatusCode: 201, ExampleName: "full"}, {StatusCode: 201, ExampleName: "short"}, {StatusCode: 404}},
		},
		NewResponses: map[string][]parser.DeclaredResponse{
			"POST /v2/users": {{StatusCode: 201, ExampleName: "short"}},
		},
		OldServer: "https://a.example", NewServer: "https://b.example", BackendURI: "https://a.example",
	}
	ws := plan.Warnings(in)
	got := kinds(ws)
	want := []string{
		"staleParamRef path:id @GET /users/{userId}",
		"removedInput query:page @GET /users/{userId}",
		"removedInput body:user @POST /v2/users",
		"recordedPathChanged @POST /v2/users",
		"statusCodeRemoved @POST /v2/users",
		"statusCodeRemoved @POST /v2/users",
		"serverUrlChanged",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("warnings:\n got %v\nwant %v", got, want)
	}
	if ws[0].RenamedTo != "userId" || ws[0].NewID != newGet.ID || len(ws[0].Refs) != 10 {
		t.Errorf("stale warning = %+v", ws[0])
	}
	if !strings.Contains(ws[0].Message, `10 items still use path param "id", now "userId"`) {
		t.Errorf("message = %s", ws[0].Message)
	}
	if !strings.Contains(ws[2].Message, `1 item uses body field "user"`) {
		t.Errorf("message = %s", ws[2].Message)
	}
	if ws[3].Refs[0].ID != "rec" || !strings.Contains(ws[3].Message, "1 recorded response was recorded for POST /users") {
		t.Errorf("recorded = %+v", ws[3])
	}
	if ws[4].Refs[0].ID != "c404" || ws[5].Refs[0].ID != "c201" || !strings.Contains(ws[5].Message, `status 201 with example "full"`) {
		t.Errorf("status = %+v %+v", ws[4], ws[5])
	}
	if !strings.Contains(ws[6].Message, `Backend URI kept as "https://a.example"`) {
		t.Errorf("server = %s", ws[6].Message)
	}
}

func TestWarningsQuiet(t *testing.T) {
	// No config, same server: nothing to warn about, even with renames.
	plan := compute(t, []*models.Operation{op("GET", "/a/{id}", "")}, nil, []*models.Operation{op("GET", "/a/{key}", "")}, Overrides{})
	ws := plan.Warnings(WarningInput{Config: func(string) Config { return Config{} }, OldServer: "x", NewServer: "x"})
	if len(ws) != 0 {
		t.Errorf("warnings = %v", kinds(ws))
	}

	// A path param dropped by a manual rename cannot be rewritten.
	plan = compute(t, []*models.Operation{op("GET", "/a/{id}", "")}, nil, []*models.Operation{op("GET", "/b", "")},
		Overrides{Renames: []Rename{{FromID: op("GET", "/a/{id}", "").ID, ToMethod: "GET", ToPath: "/b"}}})
	cfg := Config{Responses: []*models.ResponseConfig{{ID: "r", Conditions: []models.Condition{pathCond("id")}}}}
	ws = plan.Warnings(WarningInput{Config: func(string) Config { return cfg }})
	if got := kinds(ws); !slices.Equal(got, []string{"removedInput path:id @GET /b"}) {
		t.Errorf("warnings = %v", got)
	}
}

func TestServerWarnings(t *testing.T) {
	plan := compute(t, nil, nil, nil, Overrides{})
	none := func(string) Config { return Config{} }
	for _, tt := range []struct {
		backend string
		want    string
	}{
		{"https://b.example", ""},
		{"", "The backend URI is empty and stays empty."},
		{"https://mine.example", `Backend URI kept as "https://mine.example".`},
	} {
		ws := plan.Warnings(WarningInput{Config: none, OldServer: "https://a.example", NewServer: "https://b.example", BackendURI: tt.backend})
		if tt.want == "" {
			if len(ws) != 0 {
				t.Errorf("backend %q: warnings %v", tt.backend, kinds(ws))
			}
			continue
		}
		if len(ws) != 1 || !strings.HasSuffix(ws[0].Message, tt.want) {
			t.Errorf("backend %q: warnings %+v", tt.backend, ws)
		}
	}
}
