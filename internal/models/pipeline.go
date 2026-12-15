package models

// PipelineStepType identifies the kind of component in a processing pipeline step.
type PipelineStepType string

const (
	PipelineStepScript     PipelineStepType = "script"
	PipelineStepValidation PipelineStepType = "validation"
	PipelineStepCollection PipelineStepType = "collection"
	// PipelineStepState is a state machine binding.
	PipelineStepState PipelineStepType = "state"
)

// PipelineStep is the wire format returned by the pipeline API endpoints.
// Exactly one of Script, Validation, Collection, State is non-nil.
type PipelineStep struct {
	Type       PipelineStepType     `json:"type"`
	Order      int                  `json:"order"`
	Script     *ScriptBinding       `json:"script,omitempty"`
	Validation *ValidationRule      `json:"validation,omitempty"`
	Collection *CollectionMapping   `json:"collection,omitempty"`
	State      *StateMachineBinding `json:"state,omitempty"`
}

// PipelineStepRank orders the step types of one Order value: scripts, then
// validations, collections and state machine bindings. Ties within a type
// go by ID, so a pipeline runs in the same order on every backend.
func PipelineStepRank(t PipelineStepType) int {
	switch t {
	case PipelineStepScript:
		return 0
	case PipelineStepValidation:
		return 1
	case PipelineStepCollection:
		return 2
	default:
		return 3
	}
}

// PipelineReorderItem is one element of the reorder request body.
type PipelineReorderItem struct {
	Type PipelineStepType `json:"type"`
	ID   string           `json:"id"`
}
