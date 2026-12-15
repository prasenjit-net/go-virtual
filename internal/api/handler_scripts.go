package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/scripting"
	"github.com/prasenjit/go-virtual/internal/statemachine"
	"github.com/prasenjit/go-virtual/internal/store"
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

	if input.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name is required"})
		return
	}

	// Validate source
	if input.Source != "" {
		if err := h.scriptEngine.CompileAndValidate("validate", input.Source); err != nil {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
			return
		}
	}

	now := time.Now()
	script := &models.Script{
		ID:          generateID(),
		Name:        input.Name,
		Description: input.Description,
		Source:      input.Source,
		Timeout:     input.Timeout,
		Enabled:     input.Enabled,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	if !h.update(c, func(tx *catalog.Tx) error { return tx.Insert(script) }) {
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

	var stored *models.Script
	if !h.update(c, func(tx *catalog.Tx) error {
		existing, found := tx.Script(id)
		if !found {
			return notFoundErr("script not found")
		}

		// Validate source if provided
		source := input.Source
		if source == "" {
			source = existing.Source
		}
		if source != "" {
			if err := h.scriptEngine.CompileAndValidate(id, source); err != nil {
				return &httpError{http.StatusUnprocessableEntity, err.Error()}
			}
		}

		// Update fields
		if input.Name != "" {
			existing.Name = input.Name
		}
		existing.Description = input.Description
		existing.Source = source
		if input.Timeout >= 0 {
			existing.Timeout = input.Timeout
		}
		existing.Enabled = input.Enabled
		existing.UpdatedAt = time.Now()
		existing.Rev = rev
		if err := tx.Put(existing); err != nil {
			return err
		}
		stored = existing
		return nil
	}) {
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

	input := body.Input
	if input == nil {
		input = &scripting.ScriptInput{
			Path:   map[string]string{},
			Query:  map[string]string{},
			Header: map[string]string{},
			Body:   nil,
		}
	}

	if !h.attachTestMachines(c, input, body.SpecID) {
		return
	}

	// Use RunSource — bypasses the cache so every call compiles fresh from the provided source
	output, logs, durationMs, execErr := h.scriptEngine.RunSource(c.Request.Context(), body.Source, body.Timeout, input)

	resp := gin.H{
		"output":     output,
		"durationMs": durationMs,
		"logs":       logs,
		"error":      nil,
	}
	if execErr != nil {
		resp["error"] = execErr.Error()
		resp["output"] = nil
	}

	c.JSON(http.StatusOK, resp)
}

// TestScript executes a saved script with a mock input.
func (h *Handler) TestScript(c *gin.Context) {
	script, ok := h.cat.View().Script(c.Param("id"))
	if !ok {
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

	input := body.Input
	if input == nil {
		input = &scripting.ScriptInput{
			Path:   map[string]string{},
			Query:  map[string]string{},
			Header: map[string]string{},
			Body:   nil,
		}
	}

	if !h.attachTestMachines(c, input, body.SpecID) {
		return
	}

	output, logs, durationMs, execErr := h.scriptEngine.TestScript(c.Request.Context(), script, input)

	resp := gin.H{
		"output":     output,
		"durationMs": durationMs,
		"logs":       logs,
		"error":      nil,
	}
	if execErr != nil {
		resp["error"] = execErr.Error()
		resp["output"] = nil
	}

	c.JSON(http.StatusOK, resp)
}

// testSessionID is the session a script test runs in, for session machines.
const testSessionID = "script-test"

// attachTestMachines gives a script test the state machines of spec specID
// (none when it is empty). Instances live only for the test, starting from
// none, and nothing it sends is stored. It answers 400 for an unknown spec.
func (h *Handler) attachTestMachines(c *gin.Context, input *scripting.ScriptInput, specID string) bool {
	if specID == "" {
		return true
	}
	view := h.cat.View()
	if _, ok := view.Spec(specID); !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "specId: spec not found"})
		return false
	}
	input.Machines = &statemachine.ScriptMachines{
		Service: statemachine.NewService(store.NewMemoryStateBackend(), statemachine.ServiceOptions{}),
		Lookup:  func(name string) (*models.StateMachine, bool) { return view.StateMachineByName(specID, name) },
		Session: func() string { return testSessionID },
	}
	return true
}
