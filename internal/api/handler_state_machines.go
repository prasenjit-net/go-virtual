package api

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/statemachine"
)

// State machines belong to a spec. Their definitions are catalog records
// with the usual revision rules; lint and simulate work on drafts and store
// nothing.

// stateMachineInput is the body of a create or update. ID and spec come
// from the URL. Enabled defaults to true on create.
type stateMachineInput struct {
	models.StateMachine
	Enabled *bool `json:"enabled"`
}

func bindStateMachine(c *gin.Context) (*stateMachineInput, bool) {
	var in stateMachineInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil, false
	}
	return &in, true
}

// ListSpecStateMachines lists a spec's machines, by name.
func (h *Handler) ListSpecStateMachines(c *gin.Context) {
	view := h.cat.View()
	if _, ok := view.Spec(c.Param("id")); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "spec not found"})
		return
	}
	c.JSON(http.StatusOK, view.StateMachines(c.Param("id")))
}

// CreateStateMachine creates a machine in a spec.
func (h *Handler) CreateStateMachine(c *gin.Context) {
	specID := c.Param("id")
	if _, ok := h.cat.View().Spec(specID); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "spec not found"})
		return
	}
	in, ok := bindStateMachine(c)
	if !ok {
		return
	}
	m, err := h.admin.CreateStateMachine(c.Request.Context(), specID, in.StateMachine, in.Enabled)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	setETag(c, m.Rev)
	c.JSON(http.StatusCreated, m)
}

// GetStateMachine returns a machine.
func (h *Handler) GetStateMachine(c *gin.Context) {
	m, ok := h.cat.View().StateMachine(c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "state machine not found"})
		return
	}
	setETag(c, m.Rev)
	c.JSON(http.StatusOK, m)
}

// UpdateStateMachine replaces a machine's definition. Instances keep their
// state and attributes; see the plan on edits with live instances.
func (h *Handler) UpdateStateMachine(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.cat.View().StateMachine(id); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "state machine not found"})
		return
	}
	in, ok := bindStateMachine(c)
	if !ok {
		return
	}
	rev, ok := clientRev(c, in.Rev)
	if !ok {
		return
	}
	m, err := h.admin.UpdateStateMachine(c.Request.Context(), id, rev, in.StateMachine, in.Enabled)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	setETag(c, m.Rev)
	c.JSON(http.StatusOK, m)
}

// DeleteStateMachine deletes a machine and its bindings; its instances are
// removed after the commit.
func (h *Handler) DeleteStateMachine(c *gin.Context) {
	id := c.Param("id")
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	if !h.update(c, func(tx *catalog.Tx) error {
		if _, found := tx.StateMachine(id); !found {
			return notFoundErr("state machine not found")
		}
		if err := tx.CheckRev(models.KindStateMachine, id, rev); err != nil {
			return err
		}
		return tx.Delete(models.KindStateMachine, id)
	}) {
		return
	}
	c.Status(http.StatusNoContent)
}

// ListMachineBindings lists every binding of a machine, wherever it is
// attached: what deleting the machine would delete.
func (h *Handler) ListMachineBindings(c *gin.Context) {
	view := h.cat.View()
	if _, ok := view.StateMachine(c.Param("id")); !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "state machine not found"})
		return
	}
	c.JSON(http.StatusOK, view.MachineBindings(c.Param("id")))
}

// LintStateMachine checks a draft definition and stores nothing. It answers
// 200 whatever it finds: valid says whether a save would be accepted.
func (h *Handler) LintStateMachine(c *gin.Context) {
	var m models.StateMachine
	if err := c.ShouldBindJSON(&m); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	statemachine.Normalize(&m)
	problems := statemachine.Lint(&m)
	if problems == nil {
		problems = []statemachine.Problem{}
	}
	c.JSON(http.StatusOK, gin.H{
		"valid":    statemachine.Err(problems) == nil,
		"problems": problems,
		"machine":  &m,
	})
}

// SimulateStateMachine sends a list of events to an instance that exists
// only for the request, with the same engine as real requests, and returns
// every step. Nothing is stored.
func (h *Handler) SimulateStateMachine(c *gin.Context) {
	var in admin.SimulateInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	sim, err := h.admin.Simulate(in)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, sim)
}

// resultBody is a result as the API returns it.
func resultBody(r statemachine.Result) map[string]any { return admin.ResultBody(r) }

// instanceView is an instance as the API returns it.
type instanceView = admin.InstanceView

func newInstanceView(m *models.StateMachine, inst *models.StateInstance) *instanceView {
	return admin.NewInstanceView(m, inst)
}

// decodeJSON is a small helper for bodies with optional fields.
func decodeJSON(c *gin.Context, v any) bool {
	dec := json.NewDecoder(c.Request.Body)
	if err := dec.Decode(v); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON body: " + err.Error()})
		return false
	}
	return true
}
