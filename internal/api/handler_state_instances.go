package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/statemachine"
	"github.com/prasenjit/go-virtual/internal/store"
)

// Instances are runtime data, read and changed through the state machine
// service. A machine is addressed by ID (/state-machines/:id/...) or, within
// a spec, by ID or name (/specs/:id/state-machines/:machine/...). The
// session query parameter selects a session machine's scope, and seed=true
// its seeds.

// instanceMachine resolves the machine of an instance route and checks that
// instances are available. On failure it writes the response.
func (h *Handler) instanceMachine(c *gin.Context) (*models.StateMachine, bool) {
	if h.stateService == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "state machine instances are not available on this server"})
		return nil, false
	}
	view := h.cat.View()
	if ref := c.Param("machine"); ref != "" {
		specID := c.Param("id")
		if m, ok := view.StateMachine(ref); ok && m.SpecID == specID {
			return m, true
		}
		if m, ok := view.StateMachineByName(specID, ref); ok {
			return m, true
		}
	} else if m, ok := view.StateMachine(c.Param("id")); ok {
		return m, true
	}
	c.JSON(http.StatusNotFound, gin.H{"error": "state machine not found"})
	return nil, false
}

// instanceScope returns the scope the session and seed parameters select. A
// global machine takes neither. A session machine needs one when required;
// otherwise "" means every session and the seeds.
func instanceScope(c *gin.Context, m *models.StateMachine, required bool) (string, bool) {
	session := c.Query("session")
	seed := false
	if v := c.Query("seed"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "seed must be true or false"})
			return "", false
		}
		seed = b
	}
	if m.Visibility == models.StateMachineGlobal {
		if session != "" || seed {
			c.JSON(http.StatusBadRequest, gin.H{"error": "this machine is global: its instances have no session and no seeds"})
			return "", false
		}
		return models.StateScopeGlobal, true
	}
	if seed {
		if session != "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "give either session or seed, not both"})
			return "", false
		}
		return models.StateScopeSeed, true
	}
	if session == "" {
		if required {
			c.JSON(http.StatusBadRequest, gin.H{"error": "this machine keeps instances per session: give the session parameter, or seed=true"})
			return "", false
		}
		return "", true
	}
	return models.SessionStateScope(session), true
}

// ListStateInstances lists a machine's instances, filtered by state, key
// prefix and session, a page at a time.
func (h *Handler) ListStateInstances(c *gin.Context) {
	m, ok := h.instanceMachine(c)
	if !ok {
		return
	}
	scope, ok := instanceScope(c, m, false)
	if !ok {
		return
	}
	limit := 0
	if l := c.Query("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "limit must be a positive number"})
			return
		}
		limit = n
	}
	filter := store.StateFilter{Scope: scope, State: c.Query("state"), KeyPrefix: c.Query("prefix")}
	list, next, err := h.stateService.Backend().List(m.ID, filter, c.Query("cursor"), limit)
	if errors.Is(err, store.ErrBadCursor) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		writeStoreError(c, err)
		return
	}
	// The list shows instances as they are now, with timed transitions that
	// fell due taken, but stores nothing: reading one instance stores it.
	now := time.Now()
	views := make([]*instanceView, 0, len(list))
	for _, inst := range list {
		inst, _ = statemachine.Advance(m, inst, now)
		views = append(views, newInstanceView(m, inst))
	}
	c.JSON(http.StatusOK, gin.H{"instances": views, "nextCursor": next})
}

// StateInstanceSummary counts a machine's instances per state.
func (h *Handler) StateInstanceSummary(c *gin.Context) {
	m, ok := h.instanceMachine(c)
	if !ok {
		return
	}
	scope, ok := instanceScope(c, m, false)
	if !ok {
		return
	}
	counts, err := h.stateService.Backend().CountByState(m.ID, scope)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	total := 0
	for _, n := range counts {
		total += n
	}
	c.JSON(http.StatusOK, gin.H{"counts": counts, "total": total})
}

// GetStateInstance returns one instance. Its ETag is the instance version.
func (h *Handler) GetStateInstance(c *gin.Context) {
	m, ok := h.instanceMachine(c)
	if !ok {
		return
	}
	scope, ok := instanceScope(c, m, true)
	if !ok {
		return
	}
	// Timed transitions that fell due are taken and stored, so the version
	// sent back is one a PUT can match.
	inst, found, err := h.stateService.Current(m, scope, c.Param("key"))
	if err != nil {
		writeStoreError(c, err)
		return
	}
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "instance not found"})
		return
	}
	setETag(c, inst.Version)
	c.JSON(http.StatusOK, newInstanceView(m, inst))
}

type stateEventInput struct {
	Event          string         `json:"event"`
	Attributes     map[string]any `json:"attributes"`
	IdempotencyKey string         `json:"idempotencyKey"`
}

// SendStateEvent sends an event to an instance, exactly as a binding would.
// Applied and duplicate events answer 200, rejections 422, and a disabled
// machine or spec 409.
func (h *Handler) SendStateEvent(c *gin.Context) {
	m, ok := h.instanceMachine(c)
	if !ok {
		return
	}
	scope, ok := instanceScope(c, m, true)
	if !ok {
		return
	}
	var in stateEventInput
	if !decodeJSON(c, &in) {
		return
	}
	if spec, ok := h.cat.View().Spec(m.SpecID); !ok || !spec.Enabled || !m.Enabled {
		c.JSON(http.StatusConflict, gin.H{"error": "the state machine or its spec is disabled"})
		return
	}
	res, _, err := h.stateService.Send(m, scope, c.Param("key"),
		statemachine.Event{Name: in.Event, Attributes: in.Attributes, IdempotencyKey: in.IdempotencyKey})
	if err != nil {
		writeStoreError(c, err)
		return
	}
	status := http.StatusOK
	switch res.Status {
	case statemachine.StatusRejected:
		status = http.StatusUnprocessableEntity
	case statemachine.StatusError:
		status = http.StatusConflict
	}
	if res.Version > 0 {
		setETag(c, res.Version)
	}
	c.JSON(status, resultBody(res))
}

type stateInstanceInput struct {
	State string `json:"state"`
	// Attributes replace the stored ones; leave them out to keep them.
	Attributes map[string]any `json:"attributes"`
	// Version is the version the write is based on, when If-Match is not
	// sent. 0 means any.
	Version int64 `json:"version"`
}

// PutStateInstance sets an instance's state and attributes directly, for
// seeding and repair. If-Match takes the instance version.
func (h *Handler) PutStateInstance(c *gin.Context) {
	m, ok := h.instanceMachine(c)
	if !ok {
		return
	}
	scope, ok := instanceScope(c, m, true)
	if !ok {
		return
	}
	var in stateInstanceInput
	if !decodeJSON(c, &in) {
		return
	}
	expected, ok := clientRev(c, in.Version)
	if !ok {
		return
	}
	if expected == 0 {
		expected = statemachine.AnyVersion
	}
	inst, err := h.stateService.Set(m, scope, c.Param("key"), in.State, in.Attributes, expected)
	switch {
	case errors.Is(err, statemachine.ErrInvalidInstance):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	case errors.Is(err, store.ErrVersionConflict):
		body := gin.H{"error": "the instance was changed by someone else"}
		if cur, found, _ := h.stateService.Backend().Get(m.ID, scope, c.Param("key")); found {
			body["version"] = cur.Version
		}
		c.JSON(http.StatusConflict, body)
		return
	case err != nil:
		writeStoreError(c, err)
		return
	}
	setETag(c, inst.Version)
	c.JSON(http.StatusOK, newInstanceView(m, inst))
}

// DeleteStateInstance deletes one instance.
func (h *Handler) DeleteStateInstance(c *gin.Context) {
	m, ok := h.instanceMachine(c)
	if !ok {
		return
	}
	scope, ok := instanceScope(c, m, true)
	if !ok {
		return
	}
	if err := h.stateService.Backend().Delete(m.ID, scope, c.Param("key")); err != nil {
		writeStoreError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// DeleteStateInstances deletes every instance in the scope: a reset between
// tests.
func (h *Handler) DeleteStateInstances(c *gin.Context) {
	m, ok := h.instanceMachine(c)
	if !ok {
		return
	}
	scope, ok := instanceScope(c, m, true)
	if !ok {
		return
	}
	n, err := h.stateService.DeleteAll(m, scope)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": n})
}
