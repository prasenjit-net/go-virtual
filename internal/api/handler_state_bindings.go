package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// State machine bindings attach a machine to a spec, an operation or a
// response config. The list and create endpoints differ only in that
// target; get, update and delete work on a binding by ID.

const stateBindingsNoun = "state machine bindings"

// stateBindingInput is the editable part of a binding. Enabled defaults to
// true on create.
type stateBindingInput struct {
	Name           string                    `json:"name"`
	MachineID      string                    `json:"machineId"`
	OutputKey      string                    `json:"outputKey"`
	Mode           string                    `json:"mode"`
	Event          *models.FieldMappingRule  `json:"event"`
	InstanceKey    models.FieldMappingRule   `json:"instanceKey"`
	IdempotencyKey *models.FieldMappingRule  `json:"idempotencyKey"`
	Attributes     []models.FieldMappingRule `json:"attributes"`
	When           *models.ConditionNode     `json:"when"`
	Order          int                       `json:"order"`
	Enabled        *bool                     `json:"enabled"`
	Rev            int64                     `json:"rev"`
}

func (in *stateBindingInput) apply(b *models.StateMachineBinding) {
	b.Name, b.MachineID, b.OutputKey, b.Mode = in.Name, in.MachineID, in.OutputKey, in.Mode
	b.Event, b.InstanceKey, b.IdempotencyKey = in.Event, in.InstanceKey, in.IdempotencyKey
	b.Attributes, b.When, b.Order = in.Attributes, in.When, in.Order
	if in.Enabled != nil {
		b.Enabled = *in.Enabled
	}
}

// ListSpecStateBindings lists a spec's bindings.
func (h *Handler) ListSpecStateBindings(c *gin.Context) {
	h.listStateBindings(c, specTarget(c.Param("id")))
}

// ListOperationStateBindings lists an operation's bindings.
func (h *Handler) ListOperationStateBindings(c *gin.Context) {
	h.listStateBindings(c, operationTarget(c.Param("id")))
}

// ListResponseStateBindings lists a response config's bindings.
func (h *Handler) ListResponseStateBindings(c *gin.Context) {
	h.listStateBindings(c, responseTarget(c.Param("respId")))
}

// CreateSpecStateBinding binds a machine to a spec: it runs for every
// request to the spec.
func (h *Handler) CreateSpecStateBinding(c *gin.Context) {
	h.createStateBinding(c, specTarget(c.Param("id")))
}

// CreateOperationStateBinding binds a machine to an operation.
func (h *Handler) CreateOperationStateBinding(c *gin.Context) {
	h.createStateBinding(c, operationTarget(c.Param("id")))
}

// CreateResponseStateBinding binds a machine to a response config: it runs
// only when that response is chosen.
func (h *Handler) CreateResponseStateBinding(c *gin.Context) {
	h.createStateBinding(c, responseTarget(c.Param("respId")))
}

func (h *Handler) listStateBindings(c *gin.Context, t scopeTarget) {
	view := h.cat.View()
	if err := t.check(view, ""); err != nil {
		writeStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, view.StateMachineBindings(t.scope))
}

func (h *Handler) createStateBinding(c *gin.Context, t scopeTarget) {
	if err := t.check(h.cat.View(), stateBindingsNoun); err != nil {
		writeStoreError(c, err)
		return
	}
	var in stateBindingInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	b := &models.StateMachineBinding{
		ID: generateID(), SpecID: t.scope.SpecID, OperationID: t.scope.OperationID,
		ResponseConfigID: t.scope.ResponseConfigID, Enabled: true,
	}
	in.apply(b)
	if !h.update(c, func(tx *catalog.Tx) error {
		if err := t.check(tx, stateBindingsNoun); err != nil {
			return err
		}
		return tx.Insert(b)
	}) {
		return
	}
	setETag(c, b.Rev)
	c.JSON(http.StatusCreated, b)
}

// GetStateBinding returns a binding.
func (h *Handler) GetStateBinding(c *gin.Context) {
	b, ok := h.cat.View().StateMachineBinding(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "state machine binding not found"})
		return
	}
	setETag(c, b.Rev)
	c.JSON(http.StatusOK, b)
}

// UpdateStateBinding updates a binding. It stays where it is attached.
func (h *Handler) UpdateStateBinding(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.cat.View().StateMachineBinding(id); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "state machine binding not found"})
		return
	}
	var in stateBindingInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rev, ok := clientRev(c, in.Rev)
	if !ok {
		return
	}
	var stored *models.StateMachineBinding
	if !h.update(c, func(tx *catalog.Tx) error {
		b, found := tx.StateMachineBinding(id)
		if !found {
			return notFoundErr("state machine binding not found")
		}
		in.apply(b)
		b.Rev = rev
		if err := tx.Put(b); err != nil {
			return err
		}
		stored = b
		return nil
	}) {
		return
	}
	setETag(c, stored.Rev)
	c.JSON(http.StatusOK, stored)
}

// DeleteStateBinding deletes a binding.
func (h *Handler) DeleteStateBinding(c *gin.Context) {
	id := c.Param("id")
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	if !h.update(c, func(tx *catalog.Tx) error {
		if _, found := tx.StateMachineBinding(id); !found {
			return notFoundErr("state machine binding not found")
		}
		if err := tx.CheckRev(models.KindStateMachineBinding, id, rev); err != nil {
			return err
		}
		return tx.Delete(models.KindStateMachineBinding, id)
	}) {
		return
	}
	c.Status(http.StatusNoContent)
}
