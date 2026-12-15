package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/models"
)

func specResponse(spec *models.Spec, operationCount int) map[string]any {
	orphans := spec.OrphanedOperations
	if orphans == nil {
		orphans = []models.OrphanedOperation{}
	}
	return map[string]any{
		"id":                 spec.ID,
		"name":               spec.Name,
		"version":            spec.Version,
		"description":        spec.Description,
		"content":            spec.Content,
		"basePath":           spec.BasePath,
		"enabled":            spec.Enabled,
		"tracing":            spec.Tracing,
		"useExampleFallback": spec.UseExampleFallback,
		"enabledTags":        spec.EnabledTags,
		"signatureHeaders":   spec.SignatureHeaders,
		"mode":               spec.Mode,
		"backendUri":         spec.BackendURI,
		"proxyMode":          spec.ProxyMode,
		"modePolicy":         spec.EffectiveModePolicy(),
		"createdAt":          spec.CreatedAt,
		"updatedAt":          spec.UpdatedAt,
		"operationCount":     operationCount,
		"orphanedOperations": orphans,
		"previousContent":    spec.PreviousContent,
		"previousContentAt":  spec.PreviousContentAt,
		"rev":                spec.Rev,
	}
}

// ListSpecs returns all specs
func (h *Handler) ListSpecs(c *gin.Context) {
	view := h.cat.View()
	specs := view.Specs()

	// Don't include full content in list
	result := make([]map[string]interface{}, len(specs))
	for i, spec := range specs {
		result[i] = specResponse(spec, len(view.Operations(spec.ID)))
		delete(result[i], "content")
		delete(result[i], "previousContent")
	}

	c.JSON(http.StatusOK, result)
}

// CreateSpec creates a new spec. Its operations are derived from the
// content, so storing the spec is the whole write.
func (h *Handler) CreateSpec(c *gin.Context) {
	var input models.SpecInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	spec, err := h.admin.CreateSpec(c.Request.Context(), input)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	setETag(c, spec.Rev)
	c.JSON(http.StatusCreated, specResponse(spec, len(h.cat.View().Operations(spec.ID))))
}

// GetSpec returns a single spec
func (h *Handler) GetSpec(c *gin.Context) {
	view := h.cat.View()
	spec, ok := view.Spec(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Spec not found"})
		return
	}

	setETag(c, spec.Rev)
	c.JSON(http.StatusOK, specResponse(spec, len(view.Operations(spec.ID))))
}

// changeSpec changes the spec named by the :id parameter through
// admin.ChangeSpec, checked against the revision the client sent (If-Match,
// else bodyRev). On success it returns the stored spec; otherwise it has
// written the error.
func (h *Handler) changeSpec(c *gin.Context, bodyRev int64, apply func(spec *models.Spec) error) (*models.Spec, bool) {
	rev, ok := clientRev(c, bodyRev)
	if !ok {
		return nil, false
	}
	stored, err := h.admin.ChangeSpec(c.Request.Context(), c.Param("id"), rev, apply)
	if err != nil {
		writeStoreError(c, err)
		return nil, false
	}
	setETag(c, stored.Rev)
	return stored, true
}

// UpdateSpec updates a spec
func (h *Handler) UpdateSpec(c *gin.Context) {
	var update models.SpecUpdate
	if err := c.ShouldBindJSON(&update); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rev, ok := clientRev(c, update.Rev)
	if !ok {
		return
	}
	spec, err := h.admin.UpdateSpec(c.Request.Context(), c.Param("id"), rev, update)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	setETag(c, spec.Rev)
	c.JSON(http.StatusOK, specResponse(spec, len(h.cat.View().Operations(spec.ID))))
}

// DeleteSpec deletes a spec together with everything attached to it: its
// operations' settings and responses, and the bindings, mappings and
// validations on the spec, its operations and its responses.
func (h *Handler) DeleteSpec(c *gin.Context) {
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	if err := h.admin.DeleteSpec(c.Request.Context(), c.Param("id"), rev); err != nil {
		writeStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Spec deleted"})
}

// EnableSpec enables a spec
func (h *Handler) EnableSpec(c *gin.Context) {
	if _, ok := h.changeSpec(c, 0, func(spec *models.Spec) error {
		spec.Enabled = true
		return nil
	}); ok {
		c.JSON(http.StatusOK, gin.H{"message": "Spec enabled"})
	}
}

// DisableSpec disables a spec
func (h *Handler) DisableSpec(c *gin.Context) {
	if _, ok := h.changeSpec(c, 0, func(spec *models.Spec) error {
		spec.Enabled = false
		return nil
	}); ok {
		c.JSON(http.StatusOK, gin.H{"message": "Spec disabled"})
	}
}

// toggleInput is the body of the toggle endpoints. Without a JSON body the
// value flips; toggle reports that.
type toggleInput struct {
	Enabled bool  `json:"enabled"`
	Rev     int64 `json:"rev,omitempty"`
	toggle  bool
}

func bindToggle(c *gin.Context) toggleInput {
	var input toggleInput
	if err := c.ShouldBindJSON(&input); err != nil {
		input.toggle = true
	}
	return input
}

// ToggleTracing toggles tracing for a spec
func (h *Handler) ToggleTracing(c *gin.Context) {
	input := bindToggle(c)
	spec, ok := h.changeSpec(c, input.Rev, func(spec *models.Spec) error {
		if input.toggle {
			spec.Tracing = !spec.Tracing
		} else {
			spec.Tracing = input.Enabled
		}
		return nil
	})
	if ok {
		c.JSON(http.StatusOK, gin.H{"tracing": spec.Tracing})
	}
}

// ToggleExampleFallback toggles example fallback responses for a spec
func (h *Handler) ToggleExampleFallback(c *gin.Context) {
	input := bindToggle(c)
	spec, ok := h.changeSpec(c, input.Rev, func(spec *models.Spec) error {
		if input.toggle {
			spec.UseExampleFallback = !spec.UseExampleFallback
		} else {
			spec.UseExampleFallback = input.Enabled
		}
		return nil
	})
	if ok {
		c.JSON(http.StatusOK, gin.H{"useExampleFallback": spec.UseExampleFallback})
	}
}

// SetBackendURI sets or clears the backend URI for a spec
func (h *Handler) SetBackendURI(c *gin.Context) {
	var input struct {
		BackendURI string `json:"backendUri"`
		Rev        int64  `json:"rev,omitempty"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	spec, ok := h.changeSpec(c, input.Rev, func(spec *models.Spec) error {
		return h.admin.SetBackendURI(spec, input.BackendURI)
	})
	if ok {
		c.JSON(http.StatusOK, gin.H{"backendUri": spec.BackendURI, "proxyMode": spec.ProxyMode})
	}
}

// SetSpecMode sets the execution mode for a spec.
func (h *Handler) SetSpecMode(c *gin.Context) {
	var input struct {
		Mode string `json:"mode"`
		Rev  int64  `json:"rev,omitempty"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	spec, ok := h.changeSpec(c, input.Rev, func(spec *models.Spec) error {
		return h.admin.ApplySpecMode(spec, input.Mode)
	})
	if ok {
		c.JSON(http.StatusOK, gin.H{"mode": spec.Mode, "proxyMode": spec.ProxyMode})
	}
}

// ToggleProxyMode enables or disables proxy recording mode for a spec
func (h *Handler) ToggleProxyMode(c *gin.Context) {
	input := bindToggle(c)
	spec, ok := h.changeSpec(c, input.Rev, func(spec *models.Spec) error {
		enabled := input.Enabled
		if input.toggle {
			enabled = !spec.ProxyMode
		}
		return h.admin.SetProxyMode(spec, enabled)
	})
	if ok {
		c.JSON(http.StatusOK, gin.H{"proxyMode": spec.ProxyMode})
	}
}

// GetSpecModePolicy returns the spec-scoped fallback mode policy.
func (h *Handler) GetSpecModePolicy(c *gin.Context) {
	spec, ok := h.cat.View().Spec(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Spec not found"})
		return
	}

	setETag(c, spec.Rev)
	c.JSON(http.StatusOK, gin.H{"modePolicy": spec.EffectiveModePolicy()})
}

// UpdateSpecModePolicy updates the spec-scoped fallback mode policy.
func (h *Handler) UpdateSpecModePolicy(c *gin.Context) {
	var input struct {
		ModePolicy models.ModePolicy `json:"modePolicy"`
		Rev        int64             `json:"rev,omitempty"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	spec, ok := h.changeSpec(c, input.Rev, func(spec *models.Spec) error {
		return h.admin.SetModePolicy(spec, input.ModePolicy)
	})
	if ok {
		c.JSON(http.StatusOK, gin.H{"modePolicy": spec.ModePolicy})
	}
}

// GetSpecTags returns enabled tags for a spec
func (h *Handler) GetSpecTags(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "spec id is required"})
		return
	}

	spec, ok := h.cat.View().Spec(id)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Spec not found"})
		return
	}

	setETag(c, spec.Rev)
	c.JSON(http.StatusOK, gin.H{"enabledTags": spec.EnabledTags})
}

// UpdateSpecTags updates enabled tags for a spec
func (h *Handler) UpdateSpecTags(c *gin.Context) {
	if c.Param("id") == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "spec id is required"})
		return
	}

	var input struct {
		Tags []string `json:"tags"`
		Rev  int64    `json:"rev,omitempty"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	spec, ok := h.changeSpec(c, input.Rev, func(spec *models.Spec) error {
		validated, err := h.admin.ValidateTagList(input.Tags)
		if err != nil {
			return err
		}
		spec.EnabledTags = validated
		return nil
	})
	if ok {
		c.JSON(http.StatusOK, gin.H{"enabledTags": spec.EnabledTags})
	}
}
