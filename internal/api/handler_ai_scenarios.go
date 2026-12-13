package api

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// AI scenarios are global. Names are unique, ignoring case; the catalog
// rejects a duplicate.

// ListAIScenarios returns all global AI scenarios.
func (h *Handler) ListAIScenarios(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"scenarios": h.cat.View().AIScenarios()})
}

// normalizeAIScenario trims a scenario's text fields, normalises its kind
// and checks its numbers.
func normalizeAIScenario(s *models.AIScenario) error {
	s.Name = strings.TrimSpace(s.Name)
	s.Description = strings.TrimSpace(s.Description)
	s.Instructions = strings.TrimSpace(s.Instructions)
	s.ResponseKind = models.NormalizeAIScenarioKind(s.ResponseKind)
	switch {
	case s.Name == "":
		return fmt.Errorf("scenario name is required")
	case s.StatusCode < 0 || s.StatusCode > 999:
		return fmt.Errorf("scenario %q has invalid status code %d", s.Name, s.StatusCode)
	case s.Count < 0:
		return fmt.Errorf("scenario %q count must be zero or greater", s.Name)
	}
	return nil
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

	scenario := input.Scenario
	if err := normalizeAIScenario(&scenario); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	now := time.Now()
	scenario.ID = uuid.NewString()
	scenario.CreatedAt = now
	scenario.UpdatedAt = now
	scenario.Rev = 0
	if !h.update(c, func(tx *catalog.Tx) error { return tx.Insert(&scenario) }) {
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
	updated := input.Scenario
	if err := normalizeAIScenario(&updated); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rev, ok := clientRev(c, updated.Rev)
	if !ok {
		return
	}

	if !h.update(c, func(tx *catalog.Tx) error {
		current, found := tx.AIScenario(id)
		if !found {
			return notFoundErr("Scenario not found")
		}
		updated.ID = current.ID
		updated.CreatedAt = current.CreatedAt
		updated.UpdatedAt = time.Now()
		updated.Rev = rev
		return tx.Put(&updated)
	}) {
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
