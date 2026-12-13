package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/condition"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/version"
)

const statsStreamInterval = time.Second

// HealthCheck returns health status
func (h *Handler) HealthCheck(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status":    "healthy",
		"timestamp": time.Now().Format(time.RFC3339),
	})
}

// Version returns version metadata for the running binary
func (h *Handler) Version(c *gin.Context) {
	info := version.Get()
	c.JSON(http.StatusOK, info)
}

// GetIntegrity reports the stored records that could not be loaded when the
// server started (with storage.allowInvalidOnLoad), and whether the
// configuration is read-only. Records listed here are not served.
func (h *Handler) GetIntegrity(c *gin.Context) {
	problems := []gin.H{}
	for _, p := range h.cat.LoadProblems() {
		problems = append(problems, gin.H{"kind": p.Ref.Kind, "id": p.Ref.ID, "error": p.Error})
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":       len(problems) == 0,
		"problems": problems,
		"readOnly": h.cat.ReadOnly(),
	})
}

// GetBranding returns the UI branding configuration (app title, subtitle).
func (h *Handler) GetBranding(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"appTitle":    h.branding.AppTitle,
		"appSubtitle": h.branding.AppSubtitle,
	})
}

// GetRoutes returns registered routes
func (h *Handler) GetRoutes(c *gin.Context) {
	routes := h.proxyEngine.GetRegisteredRoutes()
	c.JSON(http.StatusOK, routes)
}

// ValidateTemplate validates a body template using the current helper set.
func (h *Handler) ValidateTemplate(c *gin.Context) {
	var input struct {
		Body string `json:"body"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if err := h.templateEngine.ValidateBodyTemplate(input.Body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"valid": true})
}

// ── Statistics ────────────────────────────────────────────────────────────────

// GetGlobalStats returns global statistics
func (h *Handler) GetGlobalStats(c *gin.Context) {
	c.JSON(http.StatusOK, h.globalStatsSnapshot())
}

// StreamGlobalStats streams global statistics over SSE.
func (h *Handler) StreamGlobalStats(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	c.Writer.Flush()

	writeSnapshot := func() error {
		payload, err := json.Marshal(h.globalStatsSnapshot())
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(c.Writer, "event: stats\ndata: %s\n\n", payload); err != nil {
			return err
		}
		c.Writer.Flush()
		return nil
	}

	if err := writeSnapshot(); err != nil {
		return
	}

	ticker := time.NewTicker(statsStreamInterval)
	defer ticker.Stop()

	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-ticker.C:
			if err := writeSnapshot(); err != nil {
				return
			}
		}
	}
}

// GetSpecStats returns statistics for a spec
func (h *Handler) GetSpecStats(c *gin.Context) {
	id := c.Param("id")

	spec, ok := h.cat.View().Spec(id)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Spec not found"})
		return
	}

	stats := h.statsCollector.GetSpecStats(id, spec.Name)
	c.JSON(http.StatusOK, stats)
}

// GetOperationStats returns statistics for an operation
func (h *Handler) GetOperationStats(c *gin.Context) {
	id := c.Param("id")

	stats := h.statsCollector.GetOperationStats(id)
	if stats == nil {
		c.JSON(http.StatusOK, gin.H{"message": "No statistics available"})
		return
	}

	c.JSON(http.StatusOK, stats)
}

// ResetStats resets all statistics
func (h *Handler) ResetStats(c *gin.Context) {
	h.statsCollector.Reset()
	c.JSON(http.StatusOK, gin.H{"message": "Statistics reset"})
}

func (h *Handler) globalStatsSnapshot() *models.GlobalStats {
	view := h.cat.View()
	enabled, ops := 0, 0
	for _, spec := range view.Specs() {
		if spec.Enabled {
			enabled++
		}
		ops += len(view.Operations(spec.ID))
	}
	return h.statsCollector.GetGlobalStats(enabled, ops)
}

// ── Tracing ───────────────────────────────────────────────────────────────────

// ListTraces returns traces
func (h *Handler) ListTraces(c *gin.Context) {
	filter := &models.TraceFilter{
		Limit: 100, // Default limit
	}

	// Parse query params
	if specID := c.Query("specId"); specID != "" {
		filter.SpecID = specID
	}
	if opID := c.Query("operationId"); opID != "" {
		filter.OperationID = opID
	}
	if method := c.Query("method"); method != "" {
		filter.Method = method
	}

	traces := h.tracingService.GetTraces(filter)
	c.JSON(http.StatusOK, traces)
}

// GetTrace returns a single trace
func (h *Handler) GetTrace(c *gin.Context) {
	id := c.Param("id")

	trace := h.tracingService.GetTrace(id)
	if trace == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trace not found"})
		return
	}

	c.JSON(http.StatusOK, trace)
}

// ClearTraces clears all traces
func (h *Handler) ClearTraces(c *gin.Context) {
	specID := c.Query("specId")
	if specID != "" {
		h.tracingService.ClearTracesBySpec(specID)
	} else {
		h.tracingService.ClearTraces()
	}
	c.JSON(http.StatusOK, gin.H{"message": "Traces cleared"})
}

// ── Tags ──────────────────────────────────────────────────────────────────────

// ListTags returns all tags
func (h *Handler) ListTags(c *gin.Context) {
	c.JSON(http.StatusOK, h.cat.View().Tags())
}

// CreateTag creates a new tag
func (h *Handler) CreateTag(c *gin.Context) {
	var input models.Tag
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	input.Name = normalizeTag(input.Name)
	if input.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "tag name is required"})
		return
	}
	if input.Name == models.DefaultTagName {
		c.JSON(http.StatusBadRequest, gin.H{"error": "default tag cannot be created"})
		return
	}

	now := time.Now()
	input.CreatedAt = now
	input.UpdatedAt = now
	input.Rev = 0
	if !h.update(c, func(tx *catalog.Tx) error {
		if _, exists := tx.Tag(input.Name); exists {
			return badRequestErr("tag " + input.Name + " already exists")
		}
		return tx.Insert(&input)
	}) {
		return
	}

	setETag(c, input.Rev)
	c.JSON(http.StatusCreated, input)
}

// UpdateTag updates a tag (description only; name changes are not supported)
func (h *Handler) UpdateTag(c *gin.Context) {
	name := normalizeTag(c.Param("name"))
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "tag name is required"})
		return
	}
	if _, ok := h.cat.View().Tag(name); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "tag not found"})
		return
	}

	var input models.Tag
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if newName := normalizeTag(input.Name); newName != "" && newName != name {
		c.JSON(http.StatusBadRequest, gin.H{"error": "tag name cannot be changed"})
		return
	}
	rev, ok := clientRev(c, input.Rev)
	if !ok {
		return
	}

	var stored *models.Tag
	if !h.update(c, func(tx *catalog.Tx) error {
		tag, found := tx.Tag(name)
		if !found {
			return notFoundErr("tag not found")
		}
		tag.Description = input.Description
		tag.UpdatedAt = time.Now()
		tag.Rev = rev
		if err := tx.Put(tag); err != nil {
			return err
		}
		stored = tag
		return nil
	}) {
		return
	}

	setETag(c, stored.Rev)
	c.JSON(http.StatusOK, stored)
}

// DeleteTag deletes a tag. In the same transaction, responses using it move
// to the default tag and it is removed from every spec's enabled tags.
func (h *Handler) DeleteTag(c *gin.Context) {
	name := normalizeTag(c.Param("name"))
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "tag name is required"})
		return
	}
	if name == models.DefaultTagName {
		c.JSON(http.StatusBadRequest, gin.H{"error": "default tag cannot be deleted"})
		return
	}
	rev, ok := deleteRev(c)
	if !ok {
		return
	}

	if !h.update(c, func(tx *catalog.Tx) error {
		if _, found := tx.Tag(name); !found {
			return notFoundErr("tag not found")
		}
		if err := tx.CheckRev(models.KindTag, name, rev); err != nil {
			return err
		}
		return tx.Delete(models.KindTag, name)
	}) {
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "tag deleted"})
}

// ListRegexPatterns returns the named regex pattern catalogue for use with the regex condition operator.
func (h *Handler) ListRegexPatterns(c *gin.Context) {
c.JSON(http.StatusOK, condition.PatternCatalogue())
}
