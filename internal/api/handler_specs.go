package api

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

func specResponse(spec *models.Spec, operationCount int) map[string]any {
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

	// Parse the OpenAPI spec
	parseResult, err := h.parser.Parse(input.Content, input.BasePath)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid OpenAPI spec: " + err.Error()})
		return
	}

	spec := parseResult.Spec
	if input.Name != "" {
		spec.Name = input.Name
	}
	if input.Description != "" {
		spec.Description = input.Description
	}
	spec.EnabledTags = []string{}

	if !h.update(c, func(tx *catalog.Tx) error { return tx.Insert(spec) }) {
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

// changeSpec loads the spec named by the :id parameter in a transaction,
// lets apply change it, and stores it, checked against the revision the
// client sent (If-Match, else bodyRev). An error from apply is a 400. On
// success it returns the stored spec; otherwise it has written the error.
func (h *Handler) changeSpec(c *gin.Context, bodyRev int64, apply func(spec *models.Spec) error) (*models.Spec, bool) {
	rev, ok := clientRev(c, bodyRev)
	if !ok {
		return nil, false
	}
	var stored *models.Spec
	ok = h.update(c, func(tx *catalog.Tx) error {
		spec, found := tx.Spec(c.Param("id"))
		if !found {
			return notFoundErr("Spec not found")
		}
		if err := apply(spec); err != nil {
			return badRequestErr(err.Error())
		}
		spec.UpdatedAt = time.Now()
		spec.Rev = rev
		if err := tx.Put(spec); err != nil {
			return err
		}
		stored = spec
		return nil
	})
	if ok {
		setETag(c, stored.Rev)
	}
	return stored, ok
}

// UpdateSpec updates a spec
func (h *Handler) UpdateSpec(c *gin.Context) {
	var update models.SpecUpdate
	if err := c.ShouldBindJSON(&update); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	spec, ok := h.changeSpec(c, update.Rev, func(spec *models.Spec) error {
		if update.Name != nil {
			spec.Name = *update.Name
		}
		if update.BasePath != nil {
			// Operation paths follow: they are derived from the spec.
			spec.BasePath = *update.BasePath
		}
		if update.Description != nil {
			spec.Description = *update.Description
		}
		if update.Enabled != nil {
			spec.Enabled = *update.Enabled
		}
		if update.Tracing != nil {
			spec.Tracing = *update.Tracing
		}
		if update.UseExampleFallback != nil {
			spec.UseExampleFallback = *update.UseExampleFallback
		}
		if update.SignatureHeaders != nil {
			spec.SignatureHeaders = append([]string{}, (*update.SignatureHeaders)...)
		}
		if update.BackendURI != nil {
			spec.BackendURI = *update.BackendURI
			if spec.BackendURI == "" {
				policy := spec.EffectiveModePolicy()
				policy.Proxy.Enabled = false
				if err := h.setSpecModePolicy(spec, policy); err != nil {
					return err
				}
			}
		}
		if update.Mode != nil {
			if err := h.applySpecMode(spec, *update.Mode); err != nil {
				return err
			}
		}
		if update.ProxyMode != nil {
			targetMode := spec.EffectiveMode()
			if *update.ProxyMode {
				targetMode = models.SpecModeProxy
			} else if spec.EffectiveMode() == models.SpecModeProxy {
				targetMode = models.SpecModeStandard
			}
			if err := h.applySpecMode(spec, targetMode); err != nil {
				return err
			}
		}
		if update.ModePolicy != nil {
			if err := h.setSpecModePolicy(spec, *update.ModePolicy); err != nil {
				return err
			}
		}
		return nil
	})
	if !ok {
		return
	}
	c.JSON(http.StatusOK, specResponse(spec, len(h.cat.View().Operations(spec.ID))))
}

// DeleteSpec deletes a spec together with everything attached to it: its
// operations' settings and responses, and the bindings, mappings and
// validations on the spec, its operations and its responses.
func (h *Handler) DeleteSpec(c *gin.Context) {
	id := c.Param("id")
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	if !h.update(c, func(tx *catalog.Tx) error {
		if _, found := tx.Spec(id); !found {
			return notFoundErr("Spec not found")
		}
		if err := tx.CheckRev(models.KindSpec, id, rev); err != nil {
			return err
		}
		return tx.Delete(models.KindSpec, id)
	}) {
		return
	}

	// Clear traces for this spec
	h.tracingService.ClearTracesBySpec(id)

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
		spec.BackendURI = input.BackendURI
		if spec.BackendURI == "" {
			policy := spec.EffectiveModePolicy()
			policy.Proxy.Enabled = false
			return h.setSpecModePolicy(spec, policy)
		}
		return nil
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
		return h.applySpecMode(spec, input.Mode)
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
		targetMode := spec.EffectiveMode()
		if enabled {
			targetMode = models.SpecModeProxy
		} else if spec.EffectiveMode() == models.SpecModeProxy {
			targetMode = models.SpecModeStandard
		}
		return h.applySpecMode(spec, targetMode)
	})
	if ok {
		c.JSON(http.StatusOK, gin.H{"proxyMode": spec.ProxyMode})
	}
}

func (h *Handler) applySpecMode(spec *models.Spec, mode string) error {
	mode = models.NormalizeSpecMode(mode)
	policy := spec.EffectiveModePolicy()
	switch mode {
	case models.SpecModeProxy:
		if spec.BackendURI == "" {
			return fmt.Errorf("backendUri must be set before enabling proxy mode")
		}
		policy.Configured = true
		policy.AI.Enabled = false
		policy.Proxy.Enabled = true
	case models.SpecModeAI:
		if h.aiGenerator == nil || !h.aiGenerator.IsConfigured() {
			return h.aiModeConfigurationError()
		}
		policy.Configured = true
		policy.AI.Enabled = true
		policy.Proxy.Enabled = false
	default:
		policy.Configured = true
		policy.AI.Enabled = false
		policy.Proxy.Enabled = false
	}
	return h.setSpecModePolicy(spec, policy)
}

func (h *Handler) setSpecModePolicy(spec *models.Spec, policy models.ModePolicy) error {
	policy.Normalize()
	if err := h.validateModePolicy(spec, policy); err != nil {
		return err
	}
	policy.Configured = true
	spec.ModePolicy = policy
	spec.NormalizeMode()
	return nil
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
		return h.setSpecModePolicy(spec, input.ModePolicy)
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
		validated, err := h.validateTagList(input.Tags)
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

// ── Tag helpers ───────────────────────────────────────────────────────────────

func (h *Handler) validateTagList(tags []string) ([]string, error) {
	seen := make(map[string]struct{})
	result := make([]string, 0, len(tags))
	for _, tag := range tags {
		normalized := normalizeTag(tag)
		if normalized == "" || normalized == models.DefaultTagName {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		if _, ok := h.cat.View().Tag(normalized); !ok {
			return nil, fmt.Errorf("tag %q not found", normalized)
		}
		seen[normalized] = struct{}{}
		result = append(result, normalized)
	}

	sort.Strings(result)
	return result, nil
}

func validateAIScenarios(scenarios []models.AIScenario) error {
	seenNames := make(map[string]struct{}, len(scenarios))
	for i := range scenarios {
		scenario := scenarios[i]
		name := strings.TrimSpace(scenario.Name)
		if name == "" {
			return fmt.Errorf("scenario %d name is required", i)
		}
		key := strings.ToLower(name)
		if _, exists := seenNames[key]; exists {
			return fmt.Errorf("scenario name %q already exists", name)
		}
		seenNames[key] = struct{}{}

		if scenario.StatusCode < 0 || scenario.StatusCode > 999 {
			return fmt.Errorf("scenario %q has invalid status code %d", name, scenario.StatusCode)
		}
		if scenario.Count < 0 {
			return fmt.Errorf("scenario %q count must be zero or greater", name)
		}
	}
	return nil
}

func (h *Handler) replaceTagWithDefault(tag string) {
	ops, _ := h.store.GetAllOperations()
	for _, op := range ops {
		cfgs, _ := h.store.GetResponseConfigsByOperation(op.ID)
		for _, cfg := range cfgs {
			if normalizeTag(cfg.Tag) == tag {
				cfg.Tag = models.DefaultTagName
				h.store.UpdateResponseConfig(cfg)
			}
		}
	}

	specs, _ := h.store.GetAllSpecs()
	for _, spec := range specs {
		updated := make([]string, 0, len(spec.EnabledTags))
		for _, enabled := range spec.EnabledTags {
			if normalizeTag(enabled) != tag {
				updated = append(updated, normalizeTag(enabled))
			}
		}
		spec.EnabledTags = updated
		h.store.UpdateSpec(spec)
	}
}
