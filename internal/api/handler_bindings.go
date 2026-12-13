package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// Script bindings attach a script to a spec, an operation or a response
// config. The three sets of endpoints differ only in that target, so they
// share one implementation over a scopeTarget.

const bindingsNoun = "script bindings"

func specBindings(c *gin.Context) scopeTarget      { return specTarget(c.Param("id")) }
func operationBindings(c *gin.Context) scopeTarget { return operationTarget(c.Param("id")) }
func responseBindings(c *gin.Context) scopeTarget  { return responseTarget(c.Param("respId")) }

// listBindings returns the target's bindings in order.
func (h *Handler) listBindings(c *gin.Context, t scopeTarget) {
	view := h.cat.View()
	if err := t.check(view, ""); err != nil {
		writeStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, view.Bindings(t.scope))
}

func (h *Handler) createBinding(c *gin.Context, t scopeTarget) {
	if err := t.check(h.cat.View(), bindingsNoun); err != nil {
		writeStoreError(c, err)
		return
	}

	var input models.ScriptBindingInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if input.ScriptID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "scriptId is required"})
		return
	}
	if input.OutputKey == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "outputKey is required"})
		return
	}

	binding := &models.ScriptBinding{
		ID:               generateID(),
		SpecID:           t.scope.SpecID,
		OperationID:      t.scope.OperationID,
		ResponseConfigID: t.scope.ResponseConfigID,
		ScriptID:         input.ScriptID,
		OutputKey:        input.OutputKey,
		Order:            input.Order,
		Enabled:          input.Enabled,
	}
	if !h.update(c, func(tx *catalog.Tx) error {
		if err := t.check(tx, bindingsNoun); err != nil {
			return err
		}
		script, ok := tx.Script(input.ScriptID)
		if !ok {
			return badRequestErr("script not found: " + input.ScriptID)
		}
		binding.ScriptName = script.Name
		return tx.Insert(binding)
	}) {
		return
	}

	setETag(c, binding.Rev)
	c.JSON(http.StatusCreated, binding)
}

// inScope returns the binding with id if it is attached to scope.
func inScope(r catalog.Reader, scope models.Scope, id string) (*models.ScriptBinding, bool) {
	b, ok := r.Binding(id)
	if !ok || b.Scope() != scope {
		return nil, false
	}
	return b, true
}

// updateBinding updates binding metadata (outputKey, order, enabled).
func (h *Handler) updateBinding(c *gin.Context, t scopeTarget) {
	var input models.ScriptBindingInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rev, ok := clientRev(c, input.Rev)
	if !ok {
		return
	}

	var stored *models.ScriptBinding
	if !h.update(c, func(tx *catalog.Tx) error {
		b, found := inScope(tx, t.scope, c.Param("bindingId"))
		if !found {
			return notFoundErr("script binding not found")
		}
		if input.OutputKey != "" {
			b.OutputKey = input.OutputKey
		}
		b.Order = input.Order
		b.Enabled = input.Enabled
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

func (h *Handler) deleteBinding(c *gin.Context, t scopeTarget) {
	id := c.Param("bindingId")
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	if !h.update(c, func(tx *catalog.Tx) error {
		if _, found := inScope(tx, t.scope, id); !found {
			return notFoundErr("script binding not found")
		}
		if err := tx.CheckRev(models.KindScriptBinding, id, rev); err != nil {
			return err
		}
		return tx.Delete(models.KindScriptBinding, id)
	}) {
		return
	}

	c.Status(http.StatusNoContent)
}

// reorderBindings sets the Order of the listed bindings in one transaction.
// IDs that are not bindings of the target are ignored.
func (h *Handler) reorderBindings(c *gin.Context, t scopeTarget) {
	var input []struct {
		ID    string `json:"id"`
		Order int    `json:"order"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if !h.update(c, func(tx *catalog.Tx) error {
		if err := t.check(tx, ""); err != nil {
			return err
		}
		for _, item := range input {
			b, found := inScope(tx, t.scope, item.ID)
			if !found {
				continue
			}
			b.Order = item.Order
			if err := tx.Put(b); err != nil {
				return err
			}
		}
		return nil
	}) {
		return
	}

	c.JSON(http.StatusOK, h.cat.View().Bindings(t.scope))
}

// ── Operation bindings: /operations/:id/scripts ─────────────────────────────

// ListScriptBindings returns all bindings for an operation.
func (h *Handler) ListScriptBindings(c *gin.Context) { h.listBindings(c, operationBindings(c)) }

// CreateScriptBinding attaches a script to an operation.
func (h *Handler) CreateScriptBinding(c *gin.Context) { h.createBinding(c, operationBindings(c)) }

// UpdateScriptBinding updates an operation binding's metadata.
func (h *Handler) UpdateScriptBinding(c *gin.Context) { h.updateBinding(c, operationBindings(c)) }

// DeleteScriptBinding detaches a script from an operation.
func (h *Handler) DeleteScriptBinding(c *gin.Context) { h.deleteBinding(c, operationBindings(c)) }

// ReorderScriptBindings bulk-updates the Order of bindings for an operation.
func (h *Handler) ReorderScriptBindings(c *gin.Context) { h.reorderBindings(c, operationBindings(c)) }

// ── Spec bindings: /specs/:id/scripts ───────────────────────────────────────

// ListSpecScriptBindings returns all script bindings for a spec.
func (h *Handler) ListSpecScriptBindings(c *gin.Context) { h.listBindings(c, specBindings(c)) }

// CreateSpecScriptBinding attaches a script to a spec.
func (h *Handler) CreateSpecScriptBinding(c *gin.Context) { h.createBinding(c, specBindings(c)) }

// UpdateSpecScriptBinding updates a spec binding's metadata.
func (h *Handler) UpdateSpecScriptBinding(c *gin.Context) { h.updateBinding(c, specBindings(c)) }

// DeleteSpecScriptBinding detaches a script from a spec.
func (h *Handler) DeleteSpecScriptBinding(c *gin.Context) { h.deleteBinding(c, specBindings(c)) }

// ReorderSpecScriptBindings bulk-updates the Order of bindings for a spec.
func (h *Handler) ReorderSpecScriptBindings(c *gin.Context) { h.reorderBindings(c, specBindings(c)) }

// ── Response bindings: /operations/:id/responses/:respId/scripts ────────────

// ListResponseScriptBindings returns all script bindings for a response config.
func (h *Handler) ListResponseScriptBindings(c *gin.Context) {
	h.listBindings(c, responseBindings(c))
}

// CreateResponseScriptBinding attaches a script to a response config.
func (h *Handler) CreateResponseScriptBinding(c *gin.Context) {
	h.createBinding(c, responseBindings(c))
}

// UpdateResponseScriptBinding updates a response binding's metadata.
func (h *Handler) UpdateResponseScriptBinding(c *gin.Context) {
	h.updateBinding(c, responseBindings(c))
}

// DeleteResponseScriptBinding detaches a script from a response config.
func (h *Handler) DeleteResponseScriptBinding(c *gin.Context) {
	h.deleteBinding(c, responseBindings(c))
}

// ReorderResponseScriptBindings bulk-updates the Order of bindings for a response config.
func (h *Handler) ReorderResponseScriptBindings(c *gin.Context) {
	h.reorderBindings(c, responseBindings(c))
}
