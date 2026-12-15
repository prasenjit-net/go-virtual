package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// ListResponseConfigs returns all response configs for an operation
func (h *Handler) ListResponseConfigs(c *gin.Context) {
	c.JSON(http.StatusOK, h.cat.View().Responses(c.Param("id")))
}

// CreateResponseConfig creates a new response config
func (h *Handler) CreateResponseConfig(c *gin.Context) {
	opID := c.Param("id")
	if _, ok := h.cat.View().Operation(opID); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Operation not found"})
		return
	}

	var input models.ResponseConfigInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	cfg, err := h.admin.CreateResponse(c.Request.Context(), opID, input)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	setETag(c, cfg.Rev)
	c.JSON(http.StatusCreated, cfg)
}

// GetResponseConfig returns a single response config
func (h *Handler) GetResponseConfig(c *gin.Context) {
	cfg, ok := h.cat.View().Response(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Response config not found"})
		return
	}

	setETag(c, cfg.Rev)
	c.JSON(http.StatusOK, cfg)
}

// changeResponse changes the response config named by the :id parameter
// through admin.ChangeResponse, checked against the revision the client
// sent (If-Match, else bodyRev). On success it returns the stored config;
// otherwise it has written the error.
func (h *Handler) changeResponse(c *gin.Context, bodyRev int64, apply func(tx *catalog.Tx, cfg *models.ResponseConfig) error) (*models.ResponseConfig, bool) {
	rev, ok := clientRev(c, bodyRev)
	if !ok {
		return nil, false
	}
	stored, err := h.admin.ChangeResponse(c.Request.Context(), c.Param("id"), rev, apply)
	if err != nil {
		writeStoreError(c, err)
		return nil, false
	}
	setETag(c, stored.Rev)
	return stored, true
}

// UpdateResponseConfig updates a response config
func (h *Handler) UpdateResponseConfig(c *gin.Context) {
	var update models.ResponseConfigUpdate
	if err := c.ShouldBindJSON(&update); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rev, ok := clientRev(c, update.Rev)
	if !ok {
		return
	}
	cfg, err := h.admin.UpdateResponse(c.Request.Context(), c.Param("id"), rev, update)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	setETag(c, cfg.Rev)
	c.JSON(http.StatusOK, cfg)
}

// DeleteResponseConfig deletes a response config with its script bindings
// and collection mappings.
func (h *Handler) DeleteResponseConfig(c *gin.Context) {
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	if err := h.admin.DeleteResponse(c.Request.Context(), c.Param("id"), rev); err != nil {
		writeStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Response config deleted"})
}

// CloneResponseConfig deep-copies a response config as a new manual response,
// together with its script bindings and collection mappings, in one
// transaction. The clone has origin="manual", recorded=false, and signature
// conditions stripped.
func (h *Handler) CloneResponseConfig(c *gin.Context) {
	var input struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		input.Name = ""
	}
	clone, err := h.admin.CloneResponse(c.Request.Context(), c.Param("id"), input.Name)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	setETag(c, clone.Rev)
	c.JSON(http.StatusCreated, clone)
}

func (h *Handler) UpdateResponsePriority(c *gin.Context) {
	var input struct {
		Priority int   `json:"priority"`
		Rev      int64 `json:"rev,omitempty"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	cfg, ok := h.changeResponse(c, input.Rev, func(_ *catalog.Tx, cfg *models.ResponseConfig) error {
		cfg.Priority = input.Priority
		return nil
	})
	if ok {
		c.JSON(http.StatusOK, cfg)
	}
}
