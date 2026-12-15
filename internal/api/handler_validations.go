package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// Validation rules belong to a spec or an operation. The list and create
// endpoints differ only in that target; get, update and delete work on a
// rule by ID.

// ListSpecValidations returns all validation rules for a spec.
func (h *Handler) ListSpecValidations(c *gin.Context) {
	h.listValidations(c, specTarget(c.Param("id")))
}

// ListOperationValidations returns all validation rules for an operation.
func (h *Handler) ListOperationValidations(c *gin.Context) {
	h.listValidations(c, operationTarget(c.Param("id")))
}

// CreateSpecValidation creates a new validation rule for a spec.
func (h *Handler) CreateSpecValidation(c *gin.Context) {
	h.createValidation(c, specTarget(c.Param("id")))
}

// CreateOperationValidation creates a new validation rule for an operation.
func (h *Handler) CreateOperationValidation(c *gin.Context) {
	h.createValidation(c, operationTarget(c.Param("id")))
}

func (h *Handler) listValidations(c *gin.Context, t scopeTarget) {
	view := h.cat.View()
	if err := t.check(view, ""); err != nil {
		writeStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, view.Validations(t.scope))
}

func (h *Handler) createValidation(c *gin.Context, t scopeTarget) {
	if err := t.check(h.cat.View(), ""); err != nil {
		writeStoreError(c, err)
		return
	}
	var input models.ValidationInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rule, err := h.admin.CreateValidation(c.Request.Context(), t.scope, input)
	if err != nil {
		writeStoreError(c, err)
		return
	}

	setETag(c, rule.Rev)
	c.JSON(http.StatusCreated, rule)
}

// GetValidation retrieves a single validation rule by ID.
func (h *Handler) GetValidation(c *gin.Context) {
	rule, ok := h.cat.View().Validation(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "validation rule not found"})
		return
	}
	setETag(c, rule.Rev)
	c.JSON(http.StatusOK, rule)
}

// UpdateValidation updates a validation rule.
func (h *Handler) UpdateValidation(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.cat.View().Validation(id); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "validation rule not found"})
		return
	}
	var input models.ValidationInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rev, ok := clientRev(c, input.Rev)
	if !ok {
		return
	}
	stored, err := h.admin.UpdateValidation(c.Request.Context(), id, rev, input)
	if err != nil {
		writeStoreError(c, err)
		return
	}

	setETag(c, stored.Rev)
	c.JSON(http.StatusOK, stored)
}

// DeleteValidation deletes a validation rule by ID.
func (h *Handler) DeleteValidation(c *gin.Context) {
	id := c.Param("id")
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	if !h.update(c, func(tx *catalog.Tx) error {
		if _, found := tx.Validation(id); !found {
			return notFoundErr("validation rule not found")
		}
		if err := tx.CheckRev(models.KindValidationRule, id, rev); err != nil {
			return err
		}
		return tx.Delete(models.KindValidationRule, id)
	}) {
		return
	}
	c.Status(http.StatusNoContent)
}
