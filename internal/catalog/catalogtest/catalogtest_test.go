package catalogtest

import (
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
)

func TestAddSpecDerivesDescribedOperations(t *testing.T) {
	s := NewLegacyStore(t)
	yes := true
	get := &models.Operation{Method: "GET", Path: "/users/{id}", DeclaredQueryParams: []string{"q"},
		DeclaredHeaderParams: []string{"X-Tenant"}, SignatureConfig: &models.SignatureConfig{IncludeBody: &yes},
		ExampleResponse: &models.ExampleResponse{StatusCode: 201, Headers: map[string]string{"X-Custom": "header"}, Body: `{"users": []}`}}
	post := &models.Operation{Method: "post", Path: "/users", DeclaredBodyFields: []string{"name", "address.city"}}
	AddSpec(t, s, &models.Spec{ID: "spec-1", Name: "t", BasePath: "/api", Enabled: true}, get, post)

	if get.ID != OpID("spec-1", "GET", "/users/{id}") || get.FullPath != "/api/users/{id}" || get.SpecID != "spec-1" {
		t.Errorf("get = %+v", get)
	}
	if len(get.DeclaredPathParams) != 1 || get.DeclaredQueryParams[0] != "q" || get.DeclaredHeaderParams[0] != "X-Tenant" {
		t.Errorf("params = %v %v %v", get.DeclaredPathParams, get.DeclaredQueryParams, get.DeclaredHeaderParams)
	}
	if ex := get.ExampleResponse; ex == nil || ex.StatusCode != 201 || ex.Body != `{"users": []}` || ex.Headers["X-Custom"] != "header" {
		t.Errorf("example = %+v", get.ExampleResponse)
	}
	if get.SignatureConfig == nil || get.SignatureConfig.IncludeBody == nil {
		t.Errorf("signature config not stored: %+v", get.SignatureConfig)
	}
	if post.Method != "POST" || !post.HasRequestBody || post.ID != OpID("spec-1", "POST", "/users") {
		t.Errorf("post = %+v", post)
	}
	ops, _ := s.GetOperationsBySpec("spec-1")
	if len(ops) != 2 {
		t.Errorf("%d operations", len(ops))
	}
}
