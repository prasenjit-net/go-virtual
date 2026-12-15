package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/models"
)

// bindReimport reads a re-import request body; admin checks it.
func bindReimport(c *gin.Context) (admin.ReimportInput, bool) {
	var in admin.ReimportInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return in, false
	}
	return in, true
}

// PreviewReimport shows what replacing a spec's content would do. It
// writes nothing.
func (h *Handler) PreviewReimport(c *gin.Context) {
	in, ok := bindReimport(c)
	if !ok {
		return
	}
	p, err := h.admin.PreviewReimport(c.Param("id"), in)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	setETag(c, p.Rev)
	c.JSON(http.StatusOK, p)
}

// Reimport replaces a spec's content, keeping the configuration of
// operations that stay, moving it with renamed ones, and orphaning or
// deleting it for removed ones, in one change.
func (h *Handler) Reimport(c *gin.Context) {
	in, ok := bindReimport(c)
	if !ok {
		return
	}
	rev, ok := clientRev(c, in.Rev)
	if !ok {
		return
	}
	res, err := h.admin.Reimport(c.Request.Context(), c.Param("id"), rev, in)
	var changed *admin.PlanChangedError
	if errors.As(err, &changed) {
		c.JSON(http.StatusConflict, gin.H{"error": changed.Error(), "kind": "plan", "preview": changed.Preview})
		return
	}
	if err != nil {
		writeStoreError(c, err)
		return
	}
	setETag(c, res.Spec.Rev)
	resp := specResponse(res.Spec, len(h.cat.View().Operations(res.Spec.ID)))
	resp["summary"] = res.Summary
	resp["rewritten"] = res.Rewritten
	c.JSON(http.StatusOK, resp)
}

// GetOrphan returns an orphaned operation and everything attached to it.
func (h *Handler) GetOrphan(c *gin.Context) {
	view := h.cat.View()
	spec, found := view.Spec(c.Param("id"))
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "Spec not found"})
		return
	}
	o, found := admin.SpecOrphan(spec, c.Param("orphanId"))
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "Orphaned operation not found"})
		return
	}
	scope := models.Scope{OperationID: o.ID}
	out := gin.H{
		"orphan":               o,
		"specId":               spec.ID,
		"rev":                  spec.Rev,
		"attached":             admin.CountAttached(view, o.ID),
		"responses":            view.Responses(o.ID),
		"scriptBindings":       view.Bindings(scope),
		"collectionMappings":   view.Mappings(scope),
		"validationRules":      view.Validations(scope),
		"stateMachineBindings": view.StateMachineBindings(scope),
	}
	if set, ok := view.OperationSettings(o.ID); ok {
		out["signatureConfig"] = set.SignatureConfig
	}
	setETag(c, spec.Rev)
	c.JSON(http.StatusOK, out)
}

// ReattachOrphan moves an orphan's configuration onto an operation of the
// spec and removes the orphan. If the operation already has configuration,
// the orphan's is added to it; its operation settings are kept.
func (h *Handler) ReattachOrphan(c *gin.Context) {
	var in struct {
		OperationID string `json:"operationId"`
		Rev         int64  `json:"rev,omitempty"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if in.OperationID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "operationId is required"})
		return
	}
	rev, ok := clientRev(c, in.Rev)
	if !ok {
		return
	}
	stored, err := h.admin.ReattachOrphan(c.Request.Context(), c.Param("id"), c.Param("orphanId"), in.OperationID, rev)
	h.writeOrphanChange(c, stored, err)
}

// DeleteOrphan deletes an orphan's configuration and the orphan.
func (h *Handler) DeleteOrphan(c *gin.Context) {
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	stored, err := h.admin.DeleteOrphan(c.Request.Context(), c.Param("id"), c.Param("orphanId"), rev)
	h.writeOrphanChange(c, stored, err)
}

func (h *Handler) writeOrphanChange(c *gin.Context, stored *models.Spec, err error) {
	if err != nil {
		writeStoreError(c, err)
		return
	}
	setETag(c, stored.Rev)
	c.JSON(http.StatusOK, specResponse(stored, len(h.cat.View().Operations(stored.ID))))
}
