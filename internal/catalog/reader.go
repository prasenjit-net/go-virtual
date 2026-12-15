package catalog

import (
	"strings"

	"github.com/prasenjit/go-virtual/internal/models"
)

// Reader is the read side of the catalog.
//
// Values returned by a View are shared and must be treated as read-only:
// copy before changing anything. Values returned by a Tx are private copies
// that may be changed and passed back to Tx.Put. Returned slices are always
// fresh and may be modified.
//
// Lists are sorted:
//   - Specs, Scripts, Tags by name; AIScenarios by lower-case name
//   - Operations by path, then method
//   - Responses by priority
//   - Bindings, Mappings, Validations, StateMachineBindings by order
//   - StateMachines by name
//
// with ties broken by ID, so the order is stable on every backend.
type Reader interface {
	Spec(id string) (*models.Spec, bool)
	Specs() []*models.Spec

	// Operation and Operations return operations derived from spec content,
	// with their OperationSettings applied.
	Operation(id string) (*models.Operation, bool)
	Operations(specID string) []*models.Operation
	OperationSettings(id string) (*models.OperationSettings, bool)

	// Orphan returns an orphaned operation (see models.Spec.OrphanedOperations)
	// and the ID of the spec that lists it. Orphans are not operations: the
	// methods above never return them.
	Orphan(id string) (op models.OrphanedOperation, specID string, ok bool)

	Response(id string) (*models.ResponseConfig, bool)
	Responses(operationID string) []*models.ResponseConfig

	Script(id string) (*models.Script, bool)
	Scripts() []*models.Script

	Binding(id string) (*models.ScriptBinding, bool)
	Bindings(scope models.Scope) []*models.ScriptBinding

	Mapping(id string) (*models.CollectionMapping, bool)
	Mappings(scope models.Scope) []*models.CollectionMapping

	Validation(id string) (*models.ValidationRule, bool)
	Validations(scope models.Scope) []*models.ValidationRule

	Tag(name string) (*models.Tag, bool)
	Tags() []*models.Tag

	AIScenario(id string) (*models.AIScenario, bool)
	AIScenarios() []*models.AIScenario

	StateMachine(id string) (*models.StateMachine, bool)
	// StateMachines returns a spec's machines, sorted by name.
	StateMachines(specID string) []*models.StateMachine
	// StateMachineByName finds a spec's machine by name, ignoring case.
	StateMachineByName(specID, name string) (*models.StateMachine, bool)

	StateMachineBinding(id string) (*models.StateMachineBinding, bool)
	StateMachineBindings(scope models.Scope) []*models.StateMachineBinding
	// MachineBindings returns every binding of a machine, sorted by ID.
	MachineBindings(machineID string) []*models.StateMachineBinding
}

// reader implements Reader over a state. With copies set it returns deep
// copies; used by transactions.
type reader struct {
	s      *state
	copies bool
}

var _ Reader = reader{}

func one[T any](r reader, v *T) (*T, bool) {
	if v == nil {
		return nil, false
	}
	if r.copies {
		return clone(v), true
	}
	return v, true
}

// many returns a new slice, never nil, so an empty list encodes as [] and
// not null.
func many[T any](r reader, list []*T) []*T {
	out := make([]*T, len(list))
	for i, v := range list {
		if r.copies {
			v = clone(v)
		}
		out[i] = v
	}
	return out
}

func typed[T models.Entity](s *state, kind models.Kind, id string) T {
	var zero T
	if e, ok := s.get(kind, id).(T); ok {
		return e
	}
	return zero
}

func (r reader) Spec(id string) (*models.Spec, bool) { return one(r, r.s.spec(id)) }

func (r reader) Specs() []*models.Spec {
	r.s.ensureLists()
	return many(r, r.s.specsSorted)
}

func (r reader) Operation(id string) (*models.Operation, bool) { return one(r, r.s.operation(id)) }

func (r reader) Operations(specID string) []*models.Operation {
	return many(r, r.s.operationsOf(specID))
}

func (r reader) Orphan(id string) (models.OrphanedOperation, string, bool) {
	o, ok := r.s.orphan(id)
	if !ok {
		return models.OrphanedOperation{}, "", false
	}
	return *o.op, o.specID, true
}

func (r reader) OperationSettings(id string) (*models.OperationSettings, bool) {
	return one(r, r.s.settings(id))
}

func (r reader) Response(id string) (*models.ResponseConfig, bool) { return one(r, r.s.response(id)) }

func (r reader) Responses(operationID string) []*models.ResponseConfig {
	r.s.ensureLists()
	return many(r, r.s.responsesByOp[operationID])
}

func (r reader) Script(id string) (*models.Script, bool) { return one(r, r.s.script(id)) }

func (r reader) Scripts() []*models.Script {
	r.s.ensureLists()
	return many(r, r.s.scriptsSorted)
}

func (r reader) Binding(id string) (*models.ScriptBinding, bool) {
	return one(r, typed[*models.ScriptBinding](r.s, models.KindScriptBinding, id))
}

func (r reader) Bindings(scope models.Scope) []*models.ScriptBinding {
	r.s.ensureLists()
	return many(r, r.s.bindingsByScope[scope])
}

func (r reader) Mapping(id string) (*models.CollectionMapping, bool) {
	return one(r, typed[*models.CollectionMapping](r.s, models.KindCollectionMapping, id))
}

func (r reader) Mappings(scope models.Scope) []*models.CollectionMapping {
	r.s.ensureLists()
	return many(r, r.s.mappingsByScope[scope])
}

func (r reader) Validation(id string) (*models.ValidationRule, bool) {
	return one(r, typed[*models.ValidationRule](r.s, models.KindValidationRule, id))
}

func (r reader) Validations(scope models.Scope) []*models.ValidationRule {
	r.s.ensureLists()
	return many(r, r.s.validationsByScope[scope])
}

func (r reader) Tag(name string) (*models.Tag, bool) { return one(r, r.s.tag(name)) }

func (r reader) Tags() []*models.Tag {
	r.s.ensureLists()
	return many(r, r.s.tagsSorted)
}

func (r reader) AIScenario(id string) (*models.AIScenario, bool) {
	return one(r, typed[*models.AIScenario](r.s, models.KindAIScenario, id))
}

func (r reader) AIScenarios() []*models.AIScenario {
	r.s.ensureLists()
	return many(r, r.s.aiSorted)
}

func (r reader) StateMachine(id string) (*models.StateMachine, bool) {
	return one(r, r.s.machine(id))
}

func (r reader) StateMachines(specID string) []*models.StateMachine {
	r.s.ensureLists()
	return many(r, r.s.machinesBySpec[specID])
}

func (r reader) StateMachineByName(specID, name string) (*models.StateMachine, bool) {
	r.s.ensureLists()
	for _, m := range r.s.machinesBySpec[specID] {
		if strings.EqualFold(m.Name, name) {
			return one(r, m)
		}
	}
	return nil, false
}

func (r reader) StateMachineBinding(id string) (*models.StateMachineBinding, bool) {
	return one(r, typed[*models.StateMachineBinding](r.s, models.KindStateMachineBinding, id))
}

func (r reader) StateMachineBindings(scope models.Scope) []*models.StateMachineBinding {
	r.s.ensureLists()
	return many(r, r.s.smBindingsByScope[scope])
}

func (r reader) MachineBindings(machineID string) []*models.StateMachineBinding {
	r.s.ensureLists()
	return many(r, r.s.smBindingsByMachine[machineID])
}
