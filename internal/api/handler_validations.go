package api

import (
	"net/http"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// Validation rules belong to a spec or an operation. The list and create
// endpoints differ only in that target; get, update and delete work on a
// rule by ID.

var validationNameRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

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

// bindValidationInput reads and checks a create or update body. On failure
// it writes a 400 and returns false.
func bindValidationInput(c *gin.Context) (*models.ValidationInput, bool) {
	var input models.ValidationInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil, false
	}
	if input.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name is required"})
		return nil, false
	}
	if !validationNameRe.MatchString(input.Name) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name must match ^[a-zA-Z_][a-zA-Z0-9_]*$"})
		return nil, false
	}
	return &input, true
}

// applyValidationInput copies the editable fields of input onto rule.
func applyValidationInput(rule *models.ValidationRule, input *models.ValidationInput) {
	rule.Name = input.Name
	rule.Description = input.Description
	rule.Order = input.Order
	rule.Enabled = input.Enabled
	rule.ConditionTree = input.ConditionTree
	rule.OnSuccess = input.OnSuccess
	rule.OnFailure = input.OnFailure
	rule.UpdatedAt = time.Now()
}

func (h *Handler) createValidation(c *gin.Context, t scopeTarget) {
	if err := t.check(h.cat.View(), ""); err != nil {
		writeStoreError(c, err)
		return
	}
	input, ok := bindValidationInput(c)
	if !ok {
		return
	}

	rule := &models.ValidationRule{
		ID:          generateID(),
		SpecID:      t.scope.SpecID,
		OperationID: t.scope.OperationID,
	}
	applyValidationInput(rule, input)
	rule.CreatedAt = rule.UpdatedAt
	if !h.update(c, func(tx *catalog.Tx) error {
		if err := t.check(tx, ""); err != nil {
			return err
		}
		return tx.Insert(rule)
	}) {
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
	input, ok := bindValidationInput(c)
	if !ok {
		return
	}
	rev, ok := clientRev(c, input.Rev)
	if !ok {
		return
	}

	var stored *models.ValidationRule
	if !h.update(c, func(tx *catalog.Tx) error {
		rule, found := tx.Validation(id)
		if !found {
			return notFoundErr("validation rule not found")
		}
		applyValidationInput(rule, input)
		rule.Rev = rev
		if err := tx.Put(rule); err != nil {
			return err
		}
		stored = rule
		return nil
	}) {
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
