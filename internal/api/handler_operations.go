package api

import (
	"fmt"
	"net/http"
	"sort"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/parser"
	"github.com/prasenjit/go-virtual/internal/proxy"
)

// ListOperations returns all operations for a spec
func (h *Handler) ListOperations(c *gin.Context) {
	view := h.cat.View()
	ops := view.Operations(c.Param("id"))

	// Convert to summaries with response counts
	summaries := make([]models.OperationSummary, len(ops))
	for i, op := range ops {
		responses := view.Responses(op.ID)
		summaries[i] = models.OperationSummary{
			ID:                 op.ID,
			SpecID:             op.SpecID,
			Method:             op.Method,
			Path:               op.Path,
			FullPath:           op.FullPath,
			OperationID:        op.OperationID,
			Summary:            op.Summary,
			ResponseCount:      len(responses),
			HasExampleResponse: op.ExampleResponse != nil,
		}
	}

	c.JSON(http.StatusOK, summaries)
}

// GetOperation returns a single operation
func (h *Handler) GetOperation(c *gin.Context) {
	id := c.Param("id")
	view := h.cat.View()
	shared, ok := view.Operation(id)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Operation not found"})
		return
	}

	// The view's operation is shared: attach the responses to a copy.
	op := *shared
	responses := view.Responses(id)
	op.Responses = make([]models.ResponseConfig, len(responses))
	for i, resp := range responses {
		op.Responses[i] = *resp
	}

	setETag(c, op.Rev)
	c.JSON(http.StatusOK, &op)
}

// GetSignatureConfig returns the signature configuration for an operation
func (h *Handler) GetSignatureConfig(c *gin.Context) {
	view := h.cat.View()
	op, ok := view.Operation(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Operation not found"})
		return
	}
	spec, ok := view.Spec(op.SpecID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Spec not found"})
		return
	}

	setETag(c, op.Rev)
	c.JSON(http.StatusOK, gin.H{
		"rev":             op.Rev,
		"signatureConfig": op.SignatureConfig,
		"defaultSignatureConfig": proxy.ResolveSignatureConfig(spec, &models.Operation{
			DeclaredPathParams:   op.DeclaredPathParams,
			DeclaredQueryParams:  op.DeclaredQueryParams,
			DeclaredHeaderParams: op.DeclaredHeaderParams,
			HasRequestBody:       op.HasRequestBody,
		}),
		"effectiveSignatureConfig": proxy.ResolveSignatureConfig(spec, op),
		"availableInputs": gin.H{
			"pathParams":   op.DeclaredPathParams,
			"queryParams":  op.DeclaredQueryParams,
			"headerParams": op.DeclaredHeaderParams,
			"bodyFields":   op.DeclaredBodyFields,
			"hasBody":      op.HasRequestBody,
		},
	})
}

func (h *Handler) validateModePolicy(spec *models.Spec, policy models.ModePolicy) error {
	policy.Normalize()

	if err := validateConditions(policy.AI.Conditions); err != nil {
		return fmt.Errorf("invalid ai conditions: %w", err)
	}
	if hasSignatureCondition(policy.AI.Conditions) {
		return fmt.Errorf("invalid ai conditions: signature conditions are only supported on operation responses")
	}
	if err := validateConditions(policy.Proxy.Conditions); err != nil {
		return fmt.Errorf("invalid proxy conditions: %w", err)
	}
	if hasSignatureCondition(policy.Proxy.Conditions) {
		return fmt.Errorf("invalid proxy conditions: signature conditions are only supported on operation responses")
	}
	if policy.AI.Enabled && (h.aiGenerator == nil || !h.aiGenerator.IsConfigured()) {
		return h.aiModeConfigurationError()
	}
	if policy.Proxy.Enabled && (spec == nil || spec.BackendURI == "") {
		return fmt.Errorf("backendUri must be set before enabling proxy mode")
	}
	return nil
}

func hasSignatureCondition(conditions []models.Condition) bool {
	for _, cond := range conditions {
		if cond.Source == models.SourceSignature {
			return true
		}
	}
	return false
}

func validateConditions(conditions []models.Condition) error {
	validSources := make(map[string]struct{}, len(models.ValidSources()))
	for _, source := range models.ValidSources() {
		validSources[source] = struct{}{}
	}
	validOperators := make(map[string]struct{}, len(models.ValidOperators()))
	for _, operator := range models.ValidOperators() {
		validOperators[operator] = struct{}{}
	}

	for i, cond := range conditions {
		if _, ok := validSources[cond.Source]; !ok {
			return fmt.Errorf("condition %d has invalid source %q", i, cond.Source)
		}
		if _, ok := validOperators[cond.Operator]; !ok {
			return fmt.Errorf("condition %d has invalid operator %q", i, cond.Operator)
		}
		if cond.Source != models.SourceSignature && cond.Key == "" {
			return fmt.Errorf("condition %d key is required", i)
		}
	}
	return nil
}

// UpdateSignatureConfig updates the signature configuration for an operation
// The signature config is the operation's only stored data: it lives in its
// OperationSettings record, which is removed when the config is cleared.
func (h *Handler) UpdateSignatureConfig(c *gin.Context) {
	id := c.Param("id")

	var input struct {
		SignatureConfig *models.SignatureConfig `json:"signatureConfig"`
		Rev             int64                   `json:"rev,omitempty"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rev, ok := clientRev(c, input.Rev)
	if !ok {
		return
	}
	if input.SignatureConfig != nil {
		input.SignatureConfig.Normalize()
	}

	if !h.update(c, func(tx *catalog.Tx) error {
		op, found := tx.Operation(id)
		if !found {
			return notFoundErr("Operation not found")
		}
		_, hasSettings := tx.OperationSettings(id)
		switch {
		case input.SignatureConfig != nil:
			return tx.Put(&models.OperationSettings{ID: id, SpecID: op.SpecID, SignatureConfig: input.SignatureConfig, Rev: rev})
		case hasSettings:
			if err := tx.CheckRev(models.KindOperationSettings, id, rev); err != nil {
				return err
			}
			return tx.Delete(models.KindOperationSettings, id)
		}
		return nil
	}) {
		return
	}

	view := h.cat.View()
	op, ok := view.Operation(id)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Operation not found"})
		return
	}
	spec, ok := view.Spec(op.SpecID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Spec not found"})
		return
	}

	setETag(c, op.Rev)
	c.JSON(http.StatusOK, gin.H{
		"rev":                      op.Rev,
		"signatureConfig":          op.SignatureConfig,
		"effectiveSignatureConfig": proxy.ResolveSignatureConfig(spec, op),
	})
}

// GetSpecExamples returns all spec-defined response examples for an operation,
// sorted by status code. Used by the UI to prepopulate the response editor.
func (h *Handler) GetSpecExamples(c *gin.Context) {
	view := h.cat.View()
	op, ok := view.Operation(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Operation not found"})
		return
	}

	spec, ok := view.Spec(op.SpecID)
	if !ok || spec.Content == "" {
		c.JSON(http.StatusOK, []parser.SpecResponseDef{})
		return
	}

	p := parser.NewParser()
	defs, err := p.ExtractAllResponses(spec.Content, op.Method, op.Path)
	if err != nil {
		c.JSON(http.StatusOK, []parser.SpecResponseDef{})
		return
	}

	sort.Slice(defs, func(i, j int) bool {
		return defs[i].StatusCode < defs[j].StatusCode
	})

	c.JSON(http.StatusOK, defs)
}
