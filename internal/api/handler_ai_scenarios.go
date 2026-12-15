package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// AI scenarios are global. Names are unique, ignoring case; the catalog
// rejects a duplicate.

// ListAIScenarios returns all global AI scenarios.
func (h *Handler) ListAIScenarios(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"scenarios": h.cat.View().AIScenarios()})
}

// CreateAIScenario creates a global AI scenario.
func (h *Handler) CreateAIScenario(c *gin.Context) {
	var input struct {
		Scenario models.AIScenario `json:"scenario"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	scenario, err := h.admin.CreateAIScenario(c.Request.Context(), input.Scenario)
	if err != nil {
		writeStoreError(c, err)
		return
	}

	setETag(c, scenario.Rev)
	c.JSON(http.StatusCreated, gin.H{"scenario": scenario})
}

// UpdateAIScenario updates an existing global AI scenario.
func (h *Handler) UpdateAIScenario(c *gin.Context) {
	id := c.Param("scenarioId")
	if _, ok := h.cat.View().AIScenario(id); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Scenario not found"})
		return
	}

	var input struct {
		Scenario models.AIScenario `json:"scenario"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := admin.NormalizeAIScenario(&input.Scenario); err != nil {
		writeStoreError(c, err)
		return
	}
	rev, ok := clientRev(c, input.Scenario.Rev)
	if !ok {
		return
	}
	updated, err := h.admin.UpdateAIScenario(c.Request.Context(), id, rev, input.Scenario)
	if err != nil {
		writeStoreError(c, err)
		return
	}

	setETag(c, updated.Rev)
	c.JSON(http.StatusOK, gin.H{"scenario": updated})
}

// DeleteAIScenario removes a global AI scenario.
func (h *Handler) DeleteAIScenario(c *gin.Context) {
	id := c.Param("scenarioId")
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	if !h.update(c, func(tx *catalog.Tx) error {
		if _, found := tx.AIScenario(id); !found {
			return notFoundErr("Scenario not found")
		}
		if err := tx.CheckRev(models.KindAIScenario, id, rev); err != nil {
			return err
		}
		return tx.Delete(models.KindAIScenario, id)
	}) {
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Scenario deleted"})
}
