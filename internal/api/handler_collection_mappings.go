package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// Collection mappings attach a collection operation to a spec, an operation
// or a response config. The list and create endpoints differ only in that
// target; get, update and delete work on a mapping by ID.

const mappingsNoun = "collection mappings"

// ListSpecCollectionMappings returns all collection mappings for a spec.
// GET /_api/specs/:id/mappings
func (h *Handler) ListSpecCollectionMappings(c *gin.Context) {
	h.listMappings(c, specTarget(c.Param("id")))
}

// CreateSpecCollectionMapping attaches a new collection mapping to a spec.
// POST /_api/specs/:id/mappings
func (h *Handler) CreateSpecCollectionMapping(c *gin.Context) {
	h.createMapping(c, specTarget(c.Param("id")))
}

// ListOperationCollectionMappings returns all collection mappings for an operation.
// GET /_api/operations/:id/mappings
func (h *Handler) ListOperationCollectionMappings(c *gin.Context) {
	h.listMappings(c, operationTarget(c.Param("id")))
}

// CreateOperationCollectionMapping attaches a new collection mapping to an operation.
// POST /_api/operations/:id/mappings
func (h *Handler) CreateOperationCollectionMapping(c *gin.Context) {
	h.createMapping(c, operationTarget(c.Param("id")))
}

// ListCollectionMappings returns all collection mappings for a response config.
// GET /_api/operations/:id/responses/:respId/mappings
func (h *Handler) ListCollectionMappings(c *gin.Context) {
	h.listMappings(c, responseTarget(c.Param("respId")))
}

// CreateCollectionMapping attaches a new collection mapping to a response config.
// POST /_api/operations/:id/responses/:respId/mappings
func (h *Handler) CreateCollectionMapping(c *gin.Context) {
	h.createMapping(c, responseTarget(c.Param("respId")))
}

func (h *Handler) listMappings(c *gin.Context, t scopeTarget) {
	view := h.cat.View()
	if err := t.check(view, ""); err != nil {
		writeStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, view.Mappings(t.scope))
}

func (h *Handler) createMapping(c *gin.Context, t scopeTarget) {
	if err := t.check(h.cat.View(), mappingsNoun); err != nil {
		writeStoreError(c, err)
		return
	}

	var input models.CollectionMappingInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	switch {
	case input.CollectionName == "":
		c.JSON(http.StatusBadRequest, gin.H{"error": "collectionName is required"})
		return
	case input.OutputKey == "":
		c.JSON(http.StatusBadRequest, gin.H{"error": "outputKey is required"})
		return
	case input.Operation == "":
		c.JSON(http.StatusBadRequest, gin.H{"error": "operation is required"})
		return
	}

	cm := &models.CollectionMapping{
		ID:               generateID(),
		SpecID:           t.scope.SpecID,
		OperationID:      t.scope.OperationID,
		ResponseConfigID: t.scope.ResponseConfigID,
	}
	applyMappingInput(cm, &input)
	if !h.update(c, func(tx *catalog.Tx) error {
		if err := t.check(tx, mappingsNoun); err != nil {
			return err
		}
		return tx.Insert(cm)
	}) {
		return
	}

	setETag(c, cm.Rev)
	c.JSON(http.StatusCreated, cm)
}

// applyMappingInput copies the editable fields of input onto cm.
func applyMappingInput(cm *models.CollectionMapping, input *models.CollectionMappingInput) {
	cm.CollectionName = input.CollectionName
	cm.Name = input.Name
	cm.Operation = input.Operation
	cm.FilterRules = input.FilterRules
	cm.DataRules = input.DataRules
	cm.OutputKey = input.OutputKey
	cm.Order = input.Order
	cm.Enabled = input.Enabled
	if cm.FilterRules == nil {
		cm.FilterRules = []models.FieldMappingRule{}
	}
	if cm.DataRules == nil {
		cm.DataRules = []models.FieldMappingRule{}
	}
}

// GetCollectionMapping returns a single collection mapping by ID.
// GET /_api/mappings/:mappingId
func (h *Handler) GetCollectionMapping(c *gin.Context) {
	cm, ok := h.cat.View().Mapping(c.Param("mappingId"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "collection mapping not found"})
		return
	}
	setETag(c, cm.Rev)
	c.JSON(http.StatusOK, cm)
}

// UpdateCollectionMapping replaces a collection mapping's configuration.
// PUT /_api/mappings/:mappingId
func (h *Handler) UpdateCollectionMapping(c *gin.Context) {
	if _, ok := h.cat.View().Mapping(c.Param("mappingId")); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "collection mapping not found"})
		return
	}
	var input models.CollectionMappingInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rev, ok := clientRev(c, input.Rev)
	if !ok {
		return
	}

	var stored *models.CollectionMapping
	if !h.update(c, func(tx *catalog.Tx) error {
		cm, found := tx.Mapping(c.Param("mappingId"))
		if !found {
			return notFoundErr("collection mapping not found")
		}
		applyMappingInput(cm, &input)
		cm.Rev = rev
		if err := tx.Put(cm); err != nil {
			return err
		}
		stored = cm
		return nil
	}) {
		return
	}

	setETag(c, stored.Rev)
	c.JSON(http.StatusOK, stored)
}

// DeleteCollectionMapping removes a collection mapping.
// DELETE /_api/mappings/:mappingId
func (h *Handler) DeleteCollectionMapping(c *gin.Context) {
	id := c.Param("mappingId")
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	if !h.update(c, func(tx *catalog.Tx) error {
		if _, found := tx.Mapping(id); !found {
			return notFoundErr("collection mapping not found")
		}
		if err := tx.CheckRev(models.KindCollectionMapping, id, rev); err != nil {
			return err
		}
		return tx.Delete(models.KindCollectionMapping, id)
	}) {
		return
	}
	c.Status(http.StatusNoContent)
}
