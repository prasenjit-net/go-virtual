package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/scripting"
)

// ListScripts returns all scripts (metadata only, no source).
func (h *Handler) ListScripts(c *gin.Context) {
	scripts := h.cat.View().Scripts()
	result := make([]map[string]any, len(scripts))
	for i, s := range scripts {
		result[i] = map[string]any{
			"id":          s.ID,
			"name":        s.Name,
			"description": s.Description,
			"timeout":     s.Timeout,
			"enabled":     s.Enabled,
			"createdAt":   s.CreatedAt,
			"updatedAt":   s.UpdatedAt,
			"rev":         s.Rev,
		}
	}
	c.JSON(http.StatusOK, result)
}

// CreateScript creates a new Starlark script.
func (h *Handler) CreateScript(c *gin.Context) {
	var input models.ScriptInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	script, err := h.admin.CreateScript(c.Request.Context(), input)
	if err != nil {
		writeStoreError(c, err)
		return
	}

	setETag(c, script.Rev)
	c.JSON(http.StatusCreated, script)
}

// GetScript retrieves a script by ID (includes source).
func (h *Handler) GetScript(c *gin.Context) {
	script, ok := h.cat.View().Script(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "script not found"})
		return
	}
	setETag(c, script.Rev)
	c.JSON(http.StatusOK, script)
}

// UpdateScript updates an existing script.
func (h *Handler) UpdateScript(c *gin.Context) {
	id := c.Param("id")

	var input models.ScriptInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rev, ok := clientRev(c, input.Rev)
	if !ok {
		return
	}

	stored, err := h.admin.UpdateScript(c.Request.Context(), id, rev, input)
	if err != nil {
		writeStoreError(c, err)
		return
	}

	setETag(c, stored.Rev)
	c.JSON(http.StatusOK, stored)
}

// DeleteScript deletes a script and all its bindings.
func (h *Handler) DeleteScript(c *gin.Context) {
	id := c.Param("id")
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	if !h.update(c, func(tx *catalog.Tx) error {
		if _, found := tx.Script(id); !found {
			return notFoundErr("script not found")
		}
		if err := tx.CheckRev(models.KindScript, id, rev); err != nil {
			return err
		}
		return tx.Delete(models.KindScript, id) // its bindings go with it
	}) {
		return
	}

	c.Status(http.StatusNoContent)
}

// ValidateScript validates Starlark source without saving.
func (h *Handler) ValidateScript(c *gin.Context) {
	var input struct {
		Source string `json:"source"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if err := h.scriptEngine.CompileAndValidate("validate", input.Source); err != nil {
		c.JSON(http.StatusOK, gin.H{"valid": false, "error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"valid": true, "error": nil})
}

// TestScriptSource compiles and executes raw Starlark source without saving.
// Used when the user wants to run the script before it has been persisted.
func (h *Handler) TestScriptSource(c *gin.Context) {
	var body struct {
		Source  string                 `json:"source"`
		Timeout int                    `json:"timeout"`
		Input   *scripting.ScriptInput `json:"input"`
		// SpecID, when set, gives the script that spec's state machines.
		SpecID string `json:"specId"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if body.Source == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "source is required"})
		return
	}

	h.runScriptTest(c, admin.ScriptTest{Source: body.Source, Timeout: body.Timeout, Input: body.Input, SpecID: body.SpecID})
}

// TestScript executes a saved script with a mock input.
func (h *Handler) TestScript(c *gin.Context) {
	if _, ok := h.cat.View().Script(c.Param("id")); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "script not found"})
		return
	}

	var body struct {
		Input *scripting.ScriptInput `json:"input"`
		// SpecID, when set, gives the script that spec's state machines.
		SpecID string `json:"specId"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	h.runScriptTest(c, admin.ScriptTest{ScriptID: c.Param("id"), Input: body.Input, SpecID: body.SpecID})
}

// runScriptTest runs t and answers 200 with what it returned, whether the
// script failed or not.
func (h *Handler) runScriptTest(c *gin.Context, t admin.ScriptTest) {
	res, err := h.admin.TestScript(c.Request.Context(), t)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}
