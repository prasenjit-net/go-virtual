package admin

import (
	"sort"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// CheckTarget returns a *NotFoundError unless scope's target exists. When
// adding is not empty, it names what is being attached ("script
// bindings"), and the target must accept it: a collection response takes
// no attachments.
func CheckTarget(r catalog.Reader, scope models.Scope, adding string) error {
	id := scope.TargetID()
	switch scope.Kind() {
	case models.ScopeSpec:
		if _, ok := r.Spec(id); !ok {
			return NotFound("spec not found")
		}
	case models.ScopeOperation:
		if _, ok := r.Operation(id); !ok {
			return NotFound("operation not found")
		}
	case models.ScopeResponse:
		cfg, ok := r.Response(id)
		if !ok {
			return NotFound("response config not found")
		}
		if adding != "" && cfg.IsCollectionResponse() {
			return Invalid("response-level " + adding + " are not supported for a collection response")
		}
	default:
		return NotFound("scope not found")
	}
	return nil
}

// HasValidations reports whether scope can have validation rules: response
// scopes cannot.
func HasValidations(scope models.Scope) bool { return scope.Kind() != models.ScopeResponse }

// PipelineSteps merges scope's script bindings, validation rules,
// collection mappings and state machine bindings in the order the proxy
// runs them: by Order, then models.PipelineStepRank, then by ID.
func PipelineSteps(r catalog.Reader, scope models.Scope) []models.PipelineStep {
	steps := []models.PipelineStep{}
	for _, b := range r.Bindings(scope) {
		steps = append(steps, models.PipelineStep{Type: models.PipelineStepScript, Order: b.Order, Script: b})
	}
	if HasValidations(scope) {
		for _, v := range r.Validations(scope) {
			steps = append(steps, models.PipelineStep{Type: models.PipelineStepValidation, Order: v.Order, Validation: v})
		}
	}
	for _, m := range r.Mappings(scope) {
		steps = append(steps, models.PipelineStep{Type: models.PipelineStepCollection, Order: m.Order, Collection: m})
	}
	for _, b := range r.StateMachineBindings(scope) {
		steps = append(steps, models.PipelineStep{Type: models.PipelineStepState, Order: b.Order, State: b})
	}
	sort.SliceStable(steps, func(i, j int) bool {
		if steps[i].Order != steps[j].Order {
			return steps[i].Order < steps[j].Order
		}
		if ri, rj := models.PipelineStepRank(steps[i].Type), models.PipelineStepRank(steps[j].Type); ri != rj {
			return ri < rj
		}
		return StepID(steps[i]) < StepID(steps[j])
	})
	return steps
}

// StepID returns the ID of the record a pipeline step holds.
func StepID(s models.PipelineStep) string {
	switch {
	case s.Script != nil:
		return s.Script.ID
	case s.Validation != nil:
		return s.Validation.ID
	case s.Collection != nil:
		return s.Collection.ID
	case s.State != nil:
		return s.State.ID
	}
	return ""
}
