package api

import (
	"net/http"
	"sort"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// A pipeline is the scripts, validation rules and collection mappings of one
// scope, run in Order. Response scopes have no validation rules.

// pipelineTarget is the scope a pipeline endpoint works on.
type pipelineTarget struct {
	scope       models.Scope
	validations bool   // whether the scope has validation rules
	missing     string // the 404 message when the target does not exist
}

func (t pipelineTarget) exists(r catalog.Reader) bool {
	id := t.scope.TargetID()
	switch t.scope.Kind() {
	case models.ScopeSpec:
		_, ok := r.Spec(id)
		return ok
	case models.ScopeOperation:
		_, ok := r.Operation(id)
		return ok
	case models.ScopeResponse:
		_, ok := r.Response(id)
		return ok
	}
	return false
}

func specPipeline(c *gin.Context) pipelineTarget {
	return pipelineTarget{models.SpecScope(c.Param("id")), true, "spec not found"}
}

func operationPipeline(c *gin.Context) pipelineTarget {
	return pipelineTarget{models.OperationScope(c.Param("id")), true, "operation not found"}
}

func responsePipeline(c *gin.Context) pipelineTarget {
	return pipelineTarget{models.ResponseScope(c.Param("id")), false, "response config not found"}
}

// ListSpecPipeline returns all pipeline steps for a spec scope, sorted by Order.
func (h *Handler) ListSpecPipeline(c *gin.Context) { h.listPipeline(c, specPipeline(c)) }

// ReorderSpecPipeline reassigns Order values across all step types for a spec scope.
func (h *Handler) ReorderSpecPipeline(c *gin.Context) { h.reorderPipeline(c, specPipeline(c)) }

// ListOperationPipeline returns all pipeline steps for an operation scope, sorted by Order.
func (h *Handler) ListOperationPipeline(c *gin.Context) { h.listPipeline(c, operationPipeline(c)) }

// ReorderOperationPipeline reassigns Order values across all step types for an operation scope.
func (h *Handler) ReorderOperationPipeline(c *gin.Context) {
	h.reorderPipeline(c, operationPipeline(c))
}

// ListResponsePipeline returns all pipeline steps for a response scope (scripts + collections only).
func (h *Handler) ListResponsePipeline(c *gin.Context) { h.listPipeline(c, responsePipeline(c)) }

// ReorderResponsePipeline reassigns Order values across step types for a response scope.
func (h *Handler) ReorderResponsePipeline(c *gin.Context) { h.reorderPipeline(c, responsePipeline(c)) }

func (h *Handler) listPipeline(c *gin.Context, t pipelineTarget) {
	view := h.cat.View()
	if !t.exists(view) {
		c.JSON(http.StatusNotFound, gin.H{"error": t.missing})
		return
	}
	c.JSON(http.StatusOK, gin.H{"steps": buildPipelineSteps(view, t)})
}

// buildPipelineSteps merges the scope's bindings, rules and mappings in the
// order the proxy runs them: by Order, then scripts, validations,
// collections, then by ID.
func buildPipelineSteps(r catalog.Reader, t pipelineTarget) []models.PipelineStep {
	steps := []models.PipelineStep{}
	for _, b := range r.Bindings(t.scope) {
		steps = append(steps, models.PipelineStep{Type: models.PipelineStepScript, Order: b.Order, Script: b})
	}
	if t.validations {
		for _, v := range r.Validations(t.scope) {
			steps = append(steps, models.PipelineStep{Type: models.PipelineStepValidation, Order: v.Order, Validation: v})
		}
	}
	for _, m := range r.Mappings(t.scope) {
		steps = append(steps, models.PipelineStep{Type: models.PipelineStepCollection, Order: m.Order, Collection: m})
	}
	sort.SliceStable(steps, func(i, j int) bool {
		if steps[i].Order != steps[j].Order {
			return steps[i].Order < steps[j].Order
		}
		if ri, rj := pipelineTypeRank(steps[i].Type), pipelineTypeRank(steps[j].Type); ri != rj {
			return ri < rj
		}
		return stepID(steps[i]) < stepID(steps[j])
	})
	return steps
}

func stepID(s models.PipelineStep) string {
	switch {
	case s.Script != nil:
		return s.Script.ID
	case s.Validation != nil:
		return s.Validation.ID
	case s.Collection != nil:
		return s.Collection.ID
	}
	return ""
}

func pipelineTypeRank(t models.PipelineStepType) int {
	switch t {
	case models.PipelineStepScript:
		return 0
	case models.PipelineStepValidation:
		return 1
	default:
		return 2
	}
}

// reorderPipeline reads a []PipelineReorderItem from the request body and
// assigns Order = index * 10 to each referenced step, all in one
// transaction: if any item is unknown, nothing changes.
func (h *Handler) reorderPipeline(c *gin.Context, t pipelineTarget) {
	var items []models.PipelineReorderItem
	if err := c.ShouldBindJSON(&items); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if !h.update(c, func(tx *catalog.Tx) error {
		if !t.exists(tx) {
			return notFoundErr(t.missing)
		}
		for i, item := range items {
			order := i * 10
			switch item.Type {
			case models.PipelineStepScript:
				b, ok := tx.Binding(item.ID)
				if !ok || b.Scope() != t.scope {
					return notFoundErr("script binding not found: " + item.ID)
				}
				b.Order = order
				if err := tx.Put(b); err != nil {
					return err
				}
			case models.PipelineStepValidation:
				v, ok := tx.Validation(item.ID)
				if !t.validations || !ok || v.Scope() != t.scope {
					return notFoundErr("validation rule not found: " + item.ID)
				}
				v.Order = order
				if err := tx.Put(v); err != nil {
					return err
				}
			case models.PipelineStepCollection:
				m, ok := tx.Mapping(item.ID)
				if !ok || m.Scope() != t.scope {
					return notFoundErr("collection mapping not found: " + item.ID)
				}
				m.Order = order
				if err := tx.Put(m); err != nil {
					return err
				}
			default:
				return badRequestErr("unknown step type: " + string(item.Type))
			}
		}
		return nil
	}) {
		return
	}

	c.JSON(http.StatusOK, gin.H{"reordered": len(items)})
}
