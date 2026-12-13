package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/storage"
	"github.com/prasenjit/go-virtual/internal/store"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

// Operation IDs derived from the test specs.
var (
	opUsersID = catalogtest.OpID("spec-1", "GET", "/users")
	opUserID  = catalogtest.OpID("spec-1", "GET", "/users/{id}")
)

const collRespTestSpecContent = `{
  "openapi": "3.0.0",
  "info": {"title": "t", "version": "1.0"},
  "paths": {
    "/users/{id}": {
      "get": {
        "operationId": "getUser",
        "parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}],
        "responses": {
          "200": {
            "description": "ok",
            "content": {
              "application/json": {
                "example": {"id": "placeholder", "name": "placeholder"}
              }
            }
          }
        }
      }
    },
    "/users": {
      "get": {
        "operationId": "listUsers",
        "responses": {
          "200": {
            "description": "ok",
            "content": {
              "application/json": {
                "example": [{"id": "placeholder"}]
              }
            }
          }
        }
      }
    }
  }
}`

// setupCollectionResponseTestHandler wires a collection backend so
// h.collResponseSvc is non-nil, and seeds a spec + two operations.
func setupCollectionResponseTestHandler(t *testing.T) (*Handler, storage.Storage, *gin.Engine, *store.MemoryCollectionBackend) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	s := catalogtest.NewLegacyStore(t)
	collector := stats.NewCollector()
	tracingSvc := tracing.NewService(100)
	proxyEngine := proxy.NewEngine(s.Catalog(), collector, tracingSvc)
	backend := store.NewMemoryCollectionBackend()

	handler := NewHandler(HandlerConfig{
		Catalog:           s.Catalog(),
		StatsCollector:    collector,
		TracingService:    tracingSvc,
		ProxyEngine:       proxyEngine,
		CollectionBackend: backend,
	})

	catalogtest.AddSpec(t, s, &models.Spec{ID: "spec-1", Content: collRespTestSpecContent}, &models.Operation{Method: "GET", Path: "/users/{id}"}, &models.Operation{Method: "GET", Path: "/users"})

	r := gin.New()
	return handler, s, r, backend
}

func validCollectionResponsePayload() map[string]any {
	return map[string]any{
		"name":       "Users",
		"statusCode": 200,
		"kind":       "collection",
		"collectionResponse": map[string]any{
			"primary": map[string]any{
				"collectionName": "users",
				"filterRules": []map[string]any{
					{"targetPath": "_id", "value": map[string]any{"source": "path", "key": "id"}},
				},
			},
		},
	}
}

func TestCreateResponseConfig_Collection_Success(t *testing.T) {
	handler, _, r, _ := setupCollectionResponseTestHandler(t)
	r.POST("/operations/:id/responses", handler.CreateResponseConfig)

	jsonBody, _ := json.Marshal(validCollectionResponsePayload())
	req := httptest.NewRequest("POST", "/operations/"+opUserID+"/responses", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var result models.ResponseConfig
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Kind != models.ResponseKindCollection {
		t.Fatalf("expected kind=collection, got %q", result.Kind)
	}
	if result.CollectionResponse == nil || result.CollectionResponse.Primary.CollectionName != "users" {
		t.Fatalf("collectionResponse not persisted: %#v", result.CollectionResponse)
	}
	if result.Body != "" {
		t.Fatalf("expected empty body, got %q", result.Body)
	}
}

func TestCreateResponseConfig_Collection_MissingConfig(t *testing.T) {
	handler, _, r, _ := setupCollectionResponseTestHandler(t)
	r.POST("/operations/:id/responses", handler.CreateResponseConfig)

	body := map[string]any{"name": "Users", "statusCode": 200, "kind": "collection"}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/operations/"+opUserID+"/responses", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateResponseConfig_Manual_RejectsCollectionResponseField(t *testing.T) {
	handler, _, r, _ := setupCollectionResponseTestHandler(t)
	r.POST("/operations/:id/responses", handler.CreateResponseConfig)

	payload := validCollectionResponsePayload()
	delete(payload, "kind") // defaults to manual
	jsonBody, _ := json.Marshal(payload)
	req := httptest.NewRequest("POST", "/operations/"+opUserID+"/responses", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateResponseConfig_Collection_InvalidFilterSource(t *testing.T) {
	handler, _, r, _ := setupCollectionResponseTestHandler(t)
	r.POST("/operations/:id/responses", handler.CreateResponseConfig)

	payload := map[string]any{
		"name":       "Users",
		"statusCode": 200,
		"kind":       "collection",
		"collectionResponse": map[string]any{
			"primary": map[string]any{
				"collectionName": "users",
				"filterRules": []map[string]any{
					{"targetPath": "_id", "value": map[string]any{"source": "document", "key": "x"}},
				},
			},
		},
	}
	jsonBody, _ := json.Marshal(payload)
	req := httptest.NewRequest("POST", "/operations/"+opUserID+"/responses", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateResponseConfig_Collection_PrimarySourceRejectedForArrayRoot(t *testing.T) {
	handler, _, r, _ := setupCollectionResponseTestHandler(t)
	r.POST("/operations/:id/responses", handler.CreateResponseConfig)

	payload := map[string]any{
		"name":       "Users",
		"statusCode": 200,
		"kind":       "collection",
		"collectionResponse": map[string]any{
			"primary": map[string]any{"collectionName": "users"},
			"additionalMappers": []map[string]any{
				{
					"outputKey":      "plan",
					"mode":           "find-one",
					"collectionName": "plans",
					"filterRules": []map[string]any{
						{"targetPath": "_id", "value": map[string]any{"source": "primary", "key": "planId"}},
					},
				},
			},
		},
	}
	jsonBody, _ := json.Marshal(payload)
	// /users (op-users) has an array-rooted 200 response.
	req := httptest.NewRequest("POST", "/operations/"+opUsersID+"/responses", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestUpdateResponseConfig_CannotAddCollectionResponseToManual(t *testing.T) {
	handler, s, r, _ := setupCollectionResponseTestHandler(t)
	if err := s.CreateResponseConfig(&models.ResponseConfig{ID: "resp-1", OperationID: opUserID, Name: "Manual", StatusCode: 200, Body: "{}"}); err != nil {
		t.Fatal(err)
	}
	r.PUT("/responses/:id", handler.UpdateResponseConfig)

	body := map[string]any{
		"collectionResponse": map[string]any{"primary": map[string]any{"collectionName": "users"}},
	}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest("PUT", "/responses/resp-1", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 (kind is immutable), got %d: %s", w.Code, w.Body.String())
	}
}

func TestCloneResponseConfig_PreservesCollectionKind(t *testing.T) {
	handler, s, r, _ := setupCollectionResponseTestHandler(t)
	src := &models.ResponseConfig{
		ID:          "resp-1",
		OperationID: opUserID,
		Name:        "Users",
		StatusCode:  200,
		Kind:        models.ResponseKindCollection,
		CollectionResponse: &models.CollectionResponseConfig{
			Primary: models.CollectionQuery{CollectionName: "users"},
		},
	}
	if err := s.CreateResponseConfig(src); err != nil {
		t.Fatal(err)
	}
	r.POST("/responses/:id/clone", handler.CloneResponseConfig)

	body := map[string]any{"name": "Users Clone"}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/responses/resp-1/clone", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var clone models.ResponseConfig
	if err := json.Unmarshal(w.Body.Bytes(), &clone); err != nil {
		t.Fatal(err)
	}
	if clone.Kind != models.ResponseKindCollection {
		t.Fatalf("expected cloned kind=collection, got %q", clone.Kind)
	}
	if clone.CollectionResponse == nil || clone.CollectionResponse.Primary.CollectionName != "users" {
		t.Fatalf("clone did not preserve collectionResponse: %#v", clone.CollectionResponse)
	}
}

func TestCreateResponseScriptBinding_RejectedForCollectionResponse(t *testing.T) {
	handler, s, r, _ := setupCollectionResponseTestHandler(t)
	src := &models.ResponseConfig{
		ID:          "resp-1",
		OperationID: opUserID,
		Name:        "Users",
		StatusCode:  200,
		Kind:        models.ResponseKindCollection,
		CollectionResponse: &models.CollectionResponseConfig{
			Primary: models.CollectionQuery{CollectionName: "users"},
		},
	}
	if err := s.CreateResponseConfig(src); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateScript(&models.Script{ID: "script-1", Name: "s", Source: "def main():\n  return {}"}); err != nil {
		t.Fatal(err)
	}
	r.POST("/operations/:id/responses/:respId/scripts", handler.CreateResponseScriptBinding)

	body := map[string]any{"scriptId": "script-1", "outputKey": "out", "enabled": true}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/operations/"+opUserID+"/responses/resp-1/scripts", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateCollectionMapping_RejectedForCollectionResponse(t *testing.T) {
	handler, s, r, _ := setupCollectionResponseTestHandler(t)
	src := &models.ResponseConfig{
		ID:          "resp-1",
		OperationID: opUserID,
		Name:        "Users",
		StatusCode:  200,
		Kind:        models.ResponseKindCollection,
		CollectionResponse: &models.CollectionResponseConfig{
			Primary: models.CollectionQuery{CollectionName: "users"},
		},
	}
	if err := s.CreateResponseConfig(src); err != nil {
		t.Fatal(err)
	}
	r.POST("/operations/:id/responses/:respId/mappings", handler.CreateCollectionMapping)

	body := map[string]any{"collectionName": "orders", "operation": "find-one", "outputKey": "out"}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/operations/"+opUserID+"/responses/resp-1/mappings", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestPreviewCollectionResponse(t *testing.T) {
	handler, _, r, _ := setupCollectionResponseTestHandler(t)
	r.POST("/operations/:id/collection-responses/preview", handler.PreviewCollectionResponse)

	// Seed via the collection backend directly is not exposed here; instead
	// verify the no-match (empty collection) path renders a clean preview.
	payload := map[string]any{
		"statusCode": 200,
		"collectionResponse": map[string]any{
			"primary": map[string]any{
				"collectionName": "users",
				"filterRules": []map[string]any{
					{"targetPath": "_id", "value": map[string]any{"source": "path", "key": "id"}},
				},
			},
		},
		"request": map[string]any{"pathParams": map[string]any{"id": "42"}},
	}
	jsonBody, _ := json.Marshal(payload)
	req := httptest.NewRequest("POST", "/operations/"+opUserID+"/collection-responses/preview", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var result collectionResponsePreviewResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Matched {
		t.Fatal("expected no match against an empty collection")
	}
	if result.RootKind != models.RootKindObject {
		t.Fatalf("expected object root, got %q", result.RootKind)
	}
}

func TestPreviewCollectionResponse_Matched(t *testing.T) {
	handler, _, r, backend := setupCollectionResponseTestHandler(t)
	r.POST("/operations/:id/collection-responses/preview", handler.PreviewCollectionResponse)

	if _, err := backend.SeedInsert("users", map[string]any{"_id": "42", "id": "42", "name": "Alice"}); err != nil {
		t.Fatal(err)
	}

	payload := map[string]any{
		"statusCode": 200,
		"collectionResponse": map[string]any{
			"primary": map[string]any{
				"collectionName": "users",
				"filterRules": []map[string]any{
					{"targetPath": "_id", "value": map[string]any{"source": "path", "key": "id"}},
				},
			},
		},
		"request": map[string]any{"pathParams": map[string]any{"id": "42"}},
	}
	jsonBody, _ := json.Marshal(payload)
	req := httptest.NewRequest("POST", "/operations/"+opUserID+"/collection-responses/preview", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var result collectionResponsePreviewResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Matched || result.RecordCount != 1 {
		t.Fatalf("expected a match with 1 record, got %#v", result)
	}
	if result.Body == "" {
		t.Fatal("expected a rendered body")
	}
}

func TestPreviewCollectionResponse_OperationNotFound(t *testing.T) {
	handler, _, r, _ := setupCollectionResponseTestHandler(t)
	r.POST("/operations/:id/collection-responses/preview", handler.PreviewCollectionResponse)

	req := httptest.NewRequest("POST", "/operations/nonexistent/collection-responses/preview", bytes.NewReader([]byte("{}")))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestPreviewCollectionResponse_NoCollectionBackend(t *testing.T) {
	handler, s, r := setupTestHandler(t)
	op1ID := catalogtest.AddOp(t, s, "spec-1", "GET", "/x")
	r.POST("/operations/:id/collection-responses/preview", handler.PreviewCollectionResponse)

	req := httptest.NewRequest("POST", "/operations/"+op1ID+"/collection-responses/preview", bytes.NewReader([]byte("{}")))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestPreviewCollectionResponse_InvalidJSON(t *testing.T) {
	handler, _, r, _ := setupCollectionResponseTestHandler(t)
	r.POST("/operations/:id/collection-responses/preview", handler.PreviewCollectionResponse)

	req := httptest.NewRequest("POST", "/operations/"+opUserID+"/collection-responses/preview", bytes.NewReader([]byte("{not json")))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestPreviewCollectionResponse_ValidationError(t *testing.T) {
	handler, _, r, _ := setupCollectionResponseTestHandler(t)
	r.POST("/operations/:id/collection-responses/preview", handler.PreviewCollectionResponse)

	payload := map[string]any{"statusCode": 200} // missing collectionResponse
	jsonBody, _ := json.Marshal(payload)
	req := httptest.NewRequest("POST", "/operations/"+opUserID+"/collection-responses/preview", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateResponseConfig_Collection_NoBackendConfigured(t *testing.T) {
	handler, s, r := setupTestHandler(t)
	op1ID := catalogtest.AddOp(t, s, "spec-1", "GET", "/x")
	r.POST("/operations/:id/responses", handler.CreateResponseConfig)

	jsonBody, _ := json.Marshal(validCollectionResponsePayload())
	req := httptest.NewRequest("POST", "/operations/"+op1ID+"/responses", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 (no collection backend configured), got %d: %s", w.Code, w.Body.String())
	}
}

func TestPreviewSession(t *testing.T) {
	s := previewSession{}
	if s.Has("x") {
		t.Fatal("expected Has(x) to be false initially")
	}
	if err := s.Set("x", 1); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if !s.Has("x") {
		t.Fatal("expected Has(x) to be true after Set")
	}
	v, ok := s.Get("x")
	if !ok || v != 1 {
		t.Fatalf("Get(x) = %v, %v", v, ok)
	}
	if keys := s.Keys(); len(keys) != 1 || keys[0] != "x" {
		t.Fatalf("Keys() = %v", keys)
	}
	if snap := s.Snapshot(); snap["x"] != 1 {
		t.Fatalf("Snapshot() = %v", snap)
	}
	if info := s.Info(false); info.ID != "preview" {
		t.Fatalf("Info().ID = %q, want preview", info.ID)
	}
	if err := s.Delete("x"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if s.Has("x") {
		t.Fatal("expected Has(x) to be false after Delete")
	}
}

func TestCollectionResponseOperationsRoundTripAndPreview(t *testing.T) {
	handler, s, r, backend := setupCollectionResponseTestHandler(t)
	r.POST("/operations/:id/responses", handler.CreateResponseConfig)
	r.POST("/responses/:id/clone", handler.CloneResponseConfig)
	r.POST("/operations/:id/collection-responses/preview", handler.PreviewCollectionResponse)
	backend.SeedInsert("users", map[string]any{"_id": "42", "id": "42", "name": "Alice"})
	payload := validCollectionResponsePayload()
	cr := map[string]any{
		"primary":           map[string]any{"mode": "update", "collectionName": "users", "filterRules": []any{map[string]any{"targetPath": "_id", "value": map[string]any{"source": "literal", "value": "42"}}}, "dataRules": []any{map[string]any{"targetPath": "name", "value": map[string]any{"source": "literal", "value": "Updated"}}}},
		"additionalMappers": []any{map[string]any{"mode": "insert", "outputKey": "audit", "collectionName": "audit", "dataRules": []any{map[string]any{"targetPath": "name", "value": map[string]any{"source": "primary", "key": "name"}}}}},
	}
	payload["collectionResponse"] = cr
	request := func(path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	created := request("/operations/"+opUserID+"/responses", payload)
	if created.Code != 201 {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	var cfg models.ResponseConfig
	if err := json.Unmarshal(created.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetResponseConfig(cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.CollectionResponse.Primary.Mode != models.ColOpUpdate || len(stored.CollectionResponse.Primary.DataRules) != 1 || stored.CollectionResponse.AdditionalMappers[0].Mode != models.ColOpInsert || len(stored.CollectionResponse.AdditionalMappers[0].DataRules) != 1 {
		t.Fatal("operation fields lost during persistence")
	}
	clone := request("/responses/"+cfg.ID+"/clone", map[string]any{"name": "clone"})
	if clone.Code != 201 {
		t.Fatalf("clone: %s", clone.Body.String())
	}
	var cloned models.ResponseConfig
	json.Unmarshal(clone.Body.Bytes(), &cloned)
	left, _ := json.Marshal(cfg.CollectionResponse)
	right, _ := json.Marshal(cloned.CollectionResponse)
	if !bytes.Equal(left, right) {
		t.Fatalf("clone lost configuration: %s != %s", left, right)
	}
	preview := request("/operations/"+opUserID+"/collection-responses/preview", map[string]any{"statusCode": 200, "collectionResponse": cr})
	if preview.Code != 200 {
		t.Fatalf("preview: %s", preview.Body.String())
	}
	var result collectionResponsePreviewResult
	json.Unmarshal(preview.Body.Bytes(), &result)
	if !bytes.Contains([]byte(result.Body), []byte("Alice")) || len(result.Warnings) != 2 {
		t.Fatalf("preview should skip writes: %+v", result)
	}
	base, _ := backend.GetAll("users")
	audits, _ := backend.GetAll("audit")
	if base[0]["name"] != "Alice" || len(audits) != 0 {
		t.Fatal("preview or save mutated collections")
	}
}

func TestCreateCollectionResponseWholeMapperOutput(t *testing.T) {
	handler, _, r, _ := setupCollectionResponseTestHandler(t)
	r.POST("/operations/:id/responses", handler.CreateResponseConfig)
	payload := validCollectionResponsePayload()
	cr := payload["collectionResponse"].(map[string]any)
	cr["additionalMappers"] = []any{map[string]any{"outputKey": "addresses", "mode": "find-many", "collectionName": "address"}}
	cr["overrides"] = []any{map[string]any{"targetPath": "addresses", "value": map[string]any{"source": "mapper", "key": "addresses"}}}
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest("POST", "/operations/"+opUserID+"/responses", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("whole-output override rejected: %d %s", w.Code, w.Body.String())
	}
	var saved models.ResponseConfig
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.CollectionResponse.Overrides[0].Value.Key != "addresses" {
		t.Fatal("whole-output reference lost")
	}
}
