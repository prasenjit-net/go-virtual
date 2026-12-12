package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
)

// ── ListOperations ────────────────────────────────────────────────────────────

func TestListOperations(t *testing.T) {
	handler, store, r := setupTestHandler(t)

	catalogtest.AddSpec(t, store, &models.Spec{ID: "spec-1", Name: "API 1"}, &models.Operation{Method: "GET", Path: "/users"}, &models.Operation{Method: "POST", Path: "/users"})

	r.GET("/specs/:id/operations", handler.ListOperations)
	req := httptest.NewRequest("GET", "/specs/spec-1/operations", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", w.Code)
	}
	var result []models.Operation
	json.Unmarshal(w.Body.Bytes(), &result)
	if len(result) != 2 {
		t.Errorf("Expected 2 operations, got %d", len(result))
	}
}

// ── GetOperation ──────────────────────────────────────────────────────────────

func TestGetOperation(t *testing.T) {
	op1ID := catalogtest.OpID("spec-1", "GET", "/users")
	handler, store, r := setupTestHandler(t)

	catalogtest.AddSpec(t, store, &models.Spec{ID: "spec-1", Name: "API 1"}, &models.Operation{Method: "GET", Path: "/users", Summary: "List users"})

	r.GET("/operations/:id", handler.GetOperation)
	req := httptest.NewRequest("GET", "/operations/"+op1ID, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", w.Code)
	}
	var result models.Operation
	json.Unmarshal(w.Body.Bytes(), &result)
	if result.ID != op1ID {
		t.Errorf("Expected id '"+op1ID+"', got %q", result.ID)
	}
	if result.Summary != "List users" {
		t.Errorf("Expected summary 'List users', got %q", result.Summary)
	}
}

func TestGetOperation_NotFound(t *testing.T) {
	handler, _, r := setupTestHandler(t)
	r.GET("/operations/:id", handler.GetOperation)

	req := httptest.NewRequest("GET", "/operations/nonexistent", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("Expected status 404, got %d", w.Code)
	}
}

// ── GetSignatureConfig ────────────────────────────────────────────────────────

func TestGetSignatureConfig_Default(t *testing.T) {
	op1ID := catalogtest.OpID("spec-1", "GET", "/op-1")
	handler, store, r := setupTestHandler(t)

	catalogtest.AddSpec(t, store, &models.Spec{ID: "spec-1", Name: "API", SignatureHeaders: []string{"X-Tenant"}}, &models.Operation{
		ID:                   op1ID,
		SpecID:               "spec-1",
		DeclaredPathParams:   []string{"id"},
		DeclaredQueryParams:  []string{"status"},
		DeclaredHeaderParams: []string{"X-Request-Id"},
		HasRequestBody:       true, Method: "GET", Path: "/op-1"})
	r.GET("/operations/:id/signature", handler.GetSignatureConfig)

	req := httptest.NewRequest("GET", "/operations/"+op1ID+"/signature", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
	var result map[string]any
	json.Unmarshal(w.Body.Bytes(), &result)
	if result["signatureConfig"] != nil {
		t.Error("expected raw signatureConfig to be nil for defaults")
	}
	if result["effectiveSignatureConfig"] == nil {
		t.Error("expected effective signature config to be present")
	}
}

func TestGetSignatureConfig_WithConfig(t *testing.T) {
	op1ID := catalogtest.OpID("spec-1", "GET", "/op-1")
	handler, store, r := setupTestHandler(t)
	includeBody := false
	catalogtest.AddSpec(t, store, &models.Spec{ID: "spec-1", Name: "API", SignatureHeaders: []string{"X-Tenant"}}, &models.Operation{
		ID:                   op1ID,
		SpecID:               "spec-1",
		DeclaredPathParams:   []string{"id"},
		DeclaredHeaderParams: []string{"X-Request-Id"},
		SignatureConfig: &models.SignatureConfig{
			PathParams:        []string{"id"},
			HeadersConfigured: true,
			Headers:           []string{"X-Custom"},
			IncludeBody:       &includeBody,
		}, Method: "GET", Path: "/op-1"})
	r.GET("/operations/:id/signature", handler.GetSignatureConfig)

	req := httptest.NewRequest("GET", "/operations/"+op1ID+"/signature", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
	var result map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &result)
	if result["signatureConfig"] == nil {
		t.Error("expected signatureConfig to be present")
	}
	if result["effectiveSignatureConfig"] == nil {
		t.Error("expected effectiveSignatureConfig to be present")
	}
}

func TestGetSignatureConfig_NotFound(t *testing.T) {
	handler, _, r := setupTestHandler(t)
	r.GET("/operations/:id/signature", handler.GetSignatureConfig)

	req := httptest.NewRequest("GET", "/operations/missing/signature", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

// ── UpdateSignatureConfig ─────────────────────────────────────────────────────

func TestUpdateSignatureConfig(t *testing.T) {
	op1ID := catalogtest.OpID("spec-1", "GET", "/op-1")
	handler, store, r := setupTestHandler(t)

	catalogtest.AddSpec(t, store, &models.Spec{ID: "spec-1", Name: "API"}, &models.Operation{Method: "GET", Path: "/op-1"})
	r.PUT("/operations/:id/signature", handler.UpdateSignatureConfig)

	body := map[string]interface{}{
		"signatureConfig": map[string]interface{}{
			"pathParams":        []string{"id"},
			"queryParams":       []string{},
			"headersConfigured": true,
			"headers":           []string{"X-Tenant"},
			"includeBody":       false,
			"bodyJsonPaths":     []string{},
		},
	}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest("PUT", "/operations/"+op1ID+"/signature", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	updated, _ := store.GetOperation(op1ID)
	if updated.SignatureConfig == nil {
		t.Fatal("expected SignatureConfig to be set")
	}
	if len(updated.SignatureConfig.PathParams) != 1 || updated.SignatureConfig.PathParams[0] != "id" {
		t.Errorf("unexpected PathParams: %v", updated.SignatureConfig.PathParams)
	}
	if !updated.SignatureConfig.HeadersConfigured {
		t.Error("expected HeadersConfigured to be set")
	}
}

func TestUpdateSignatureConfig_ClearConfig(t *testing.T) {
	op1ID := catalogtest.OpID("spec-1", "GET", "/op-1")
	handler, store, r := setupTestHandler(t)

	catalogtest.AddSpec(t, store, &models.Spec{ID: "spec-1", Name: "API"}, &models.Operation{
		ID:     op1ID,
		SpecID: "spec-1",
		SignatureConfig: &models.SignatureConfig{
			PathParams: []string{"id"},
		}, Method: "GET", Path: "/op-1"})
	r.PUT("/operations/:id/signature", handler.UpdateSignatureConfig)

	body := map[string]interface{}{"signatureConfig": nil}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest("PUT", "/operations/"+op1ID+"/signature", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
	updated, _ := store.GetOperation(op1ID)
	if updated.SignatureConfig != nil {
		t.Error("expected SignatureConfig to be cleared")
	}
}

func TestUpdateSignatureConfig_NotFound(t *testing.T) {
	handler, _, r := setupTestHandler(t)
	r.PUT("/operations/:id/signature", handler.UpdateSignatureConfig)

	body := map[string]interface{}{"signatureConfig": nil}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest("PUT", "/operations/missing/signature", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestUpdateSignatureConfig_InvalidJSON(t *testing.T) {
	op1ID := catalogtest.OpID("spec-1", "GET", "/op-1")
	handler, store, r := setupTestHandler(t)
	catalogtest.AddSpec(t, store, &models.Spec{ID: "spec-1", Name: "API"}, &models.Operation{Method: "GET", Path: "/op-1"})
	r.PUT("/operations/:id/signature", handler.UpdateSignatureConfig)

	req := httptest.NewRequest("PUT", "/operations/"+op1ID+"/signature", bytes.NewReader([]byte("not-json")))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}
