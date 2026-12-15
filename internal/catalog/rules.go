package catalog

import (
	"sort"
	"strings"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// prepare normalises e and checks it against s, the state it is about to be
// written into. It is the single place where write rules live; Load, Put and
// Restore all go through it. Rules only look at kinds that come earlier in
// models.AllKinds, so checking records in that order works.
func prepare(s *state, e models.Entity) error {
	switch v := e.(type) {
	case *models.Spec:
		return prepareSpec(s, v)
	case *models.OperationSettings:
		return prepareSettings(s, v)
	case *models.ResponseConfig:
		return prepareResponse(s, v)
	case *models.Script:
		return nil
	case *models.ScriptBinding:
		if err := checkScope(s, v.Scope(), true); err != nil {
			return err
		}
		if s.script(v.ScriptID) == nil {
			return invalidf("script binding %s: script %q does not exist", v.ID, v.ScriptID)
		}
		return nil
	case *models.CollectionMapping:
		return checkScope(s, v.Scope(), true)
	case *models.ValidationRule:
		return checkScope(s, v.Scope(), false)
	case *models.Tag:
		if strings.TrimSpace(v.Name) == "" {
			return invalidf("tag name is empty")
		}
		return nil
	case *models.AIScenario:
		return prepareAIScenario(s, v)
	case *models.StateMachine:
		return prepareStateMachine(s, v)
	case *models.StateMachineBinding:
		return prepareMachineBinding(s, v)
	default:
		return invalidf("unsupported entity type %T", e)
	}
}

func prepareSpec(s *state, spec *models.Spec) error {
	if err := prepareSpecFields(s, spec); err != nil {
		return err
	}
	// A content change must not strand configuration on operations that no
	// longer exist. Tx.ReplaceSpec moves configuration as part of the change.
	if s.spec(spec.ID) == nil {
		return nil
	}
	return checkStranded(s, spec.ID, s.attachableIDs(spec.ID), newAttachableIDs(s, spec), s.describeOperation)
}

// prepareSpecFields runs every spec rule except the stranded-configuration
// check.
func prepareSpecFields(s *state, spec *models.Spec) error {
	if strings.TrimSpace(spec.Content) == "" {
		return invalidf("spec %s: content is empty", spec.ID)
	}
	_, ops, err := s.cache.ops(spec)
	if err != nil {
		return invalidf("spec %s: %v", spec.ID, err)
	}
	spec.NormalizeMode()
	if spec.EnabledTags == nil {
		spec.EnabledTags = []string{}
	}
	for _, t := range spec.EnabledTags {
		if s.tag(t) == nil {
			return invalidf("spec %s: enabled tag %q does not exist", spec.ID, t)
		}
	}
	return checkOrphans(s, spec, ops)
}

// checkOrphans validates a spec's orphaned operations: each needs a valid,
// unique ID that is not an operation of the content (an operation that came
// back must be restored, not listed twice) nor attachable on another spec,
// and a method and path.
func checkOrphans(s *state, spec *models.Spec, ops []*models.Operation) error {
	if len(spec.OrphanedOperations) == 0 {
		spec.OrphanedOperations = nil
		return nil
	}
	derived := make(map[string]struct{}, len(ops))
	for _, op := range ops {
		derived[op.ID] = struct{}{}
	}
	seen := map[string]struct{}{}
	for i := range spec.OrphanedOperations {
		o := &spec.OrphanedOperations[i]
		o.Method = strings.ToUpper(strings.TrimSpace(o.Method))
		if err := storage.ValidateID(o.ID); err != nil {
			return invalidf("spec %s: orphaned operation id: %v", spec.ID, err)
		}
		if o.Method == "" || strings.TrimSpace(o.Path) == "" {
			return invalidf("spec %s: orphaned operation %s needs a method and a path", spec.ID, o.ID)
		}
		if _, dup := seen[o.ID]; dup {
			return invalidf("spec %s: orphaned operation %s is listed twice", spec.ID, o.ID)
		}
		seen[o.ID] = struct{}{}
		if _, ok := derived[o.ID]; ok {
			return invalidf("spec %s: orphaned operation %s %s is in the spec content", spec.ID, o.Method, o.Path)
		}
		if other, ok := s.attachableSpec(o.ID); ok && other != spec.ID {
			return invalidf("spec %s: orphaned operation %s belongs to spec %s", spec.ID, o.ID, other)
		}
	}
	return nil
}

// newAttachableIDs returns the operation IDs configuration may point at once
// spec is stored: its derived operations and its orphans. spec must have
// passed prepareSpecFields.
func newAttachableIDs(s *state, spec *models.Spec) map[string]struct{} {
	_, ops, _ := s.cache.ops(spec)
	out := make(map[string]struct{}, len(ops)+len(spec.OrphanedOperations))
	for _, op := range ops {
		out[op.ID] = struct{}{}
	}
	for _, o := range spec.OrphanedOperations {
		out[o.ID] = struct{}{}
	}
	return out
}

// checkStranded fails if an operation ID in before but not in after still
// has configuration in s. describe names an operation ID in the error.
func checkStranded(s *state, specID string, before, after map[string]struct{}, describe func(string) string) error {
	var stranded []string
	for id := range before {
		if _, ok := after[id]; ok {
			continue
		}
		if hasOperationChildren(s, id) {
			stranded = append(stranded, describe(id))
		}
	}
	if len(stranded) > 0 {
		sort.Strings(stranded)
		return invalidf("spec %s: the change removes operations that still have configuration: %s", specID, strings.Join(stranded, ", "))
	}
	return nil
}

// describeOperation names an operation ID as "METHOD /path" when s knows it.
func (s *state) describeOperation(id string) string {
	if op := s.operation(id); op != nil {
		return op.Method + " " + op.Path
	}
	if o, ok := s.orphan(id); ok {
		return o.op.Method + " " + o.op.Path
	}
	return id
}

func prepareSettings(s *state, set *models.OperationSettings) error {
	spec := s.spec(set.SpecID)
	if spec == nil {
		return invalidf("operation settings %s: spec %q does not exist", set.ID, set.SpecID)
	}
	if owner, ok := s.attachableSpec(set.ID); !ok || owner != set.SpecID {
		return invalidf("operation settings %s: spec %q has no such operation", set.ID, set.SpecID)
	}
	if set.SignatureConfig != nil {
		set.SignatureConfig.Normalize()
	}
	return nil
}

func prepareResponse(s *state, r *models.ResponseConfig) error {
	specID, ok := s.attachableSpec(r.OperationID)
	if !ok {
		return invalidf("response %s: operation %q does not exist", r.ID, r.OperationID)
	}
	r.SpecID = specID
	if r.Tag == "" {
		r.Tag = models.DefaultTagName
	}
	if s.tag(r.Tag) == nil {
		return invalidf("response %s: tag %q does not exist", r.ID, r.Tag)
	}
	r.NormalizeOrigin()
	return nil
}

func prepareAIScenario(s *state, a *models.AIScenario) error {
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" {
		return invalidf("ai scenario %s: name is empty", a.ID)
	}
	a.ResponseKind = models.NormalizeAIScenarioKind(a.ResponseKind)
	for id, e := range s.entities[models.KindAIScenario] {
		if id != a.ID && strings.EqualFold(e.(*models.AIScenario).Name, a.Name) {
			return invalidf("ai scenario name %q is already used", a.Name)
		}
	}
	return nil
}

func checkScope(s *state, scope models.Scope, allowResponse bool) error {
	if !scope.Valid() {
		return invalidf("exactly one of specId, operationId and responseConfigId must be set")
	}
	switch scope.Kind() {
	case models.ScopeSpec:
		if s.spec(scope.SpecID) == nil {
			return invalidf("spec %q does not exist", scope.SpecID)
		}
	case models.ScopeOperation:
		if _, ok := s.attachableSpec(scope.OperationID); !ok {
			return invalidf("operation %q does not exist", scope.OperationID)
		}
	case models.ScopeResponse:
		if !allowResponse {
			return invalidf("response scope is not supported here")
		}
		if s.response(scope.ResponseConfigID) == nil {
			return invalidf("response %q does not exist", scope.ResponseConfigID)
		}
	}
	return nil
}

// hasOperationChildren reports whether anything is attached to an operation.
func hasOperationChildren(s *state, opID string) bool {
	if s.settings(opID) != nil {
		return true
	}
	for _, e := range s.entities[models.KindResponse] {
		if e.(*models.ResponseConfig).OperationID == opID {
			return true
		}
	}
	for _, kind := range scopedKinds {
		for _, e := range s.entities[kind] {
			if scopeOf(e).OperationID == opID {
				return true
			}
		}
	}
	return false
}

// scopeOf returns the scope of a scoped entity, or the zero Scope.
func scopeOf(e models.Entity) models.Scope {
	switch v := e.(type) {
	case *models.ScriptBinding:
		return v.Scope()
	case *models.CollectionMapping:
		return v.Scope()
	case *models.ValidationRule:
		return v.Scope()
	case *models.StateMachineBinding:
		return v.Scope()
	}
	return models.Scope{}
}

// scopedKinds are the kinds attached through a models.Scope.
var scopedKinds = []models.Kind{
	models.KindScriptBinding, models.KindCollectionMapping, models.KindValidationRule, models.KindStateMachineBinding,
}

// ---- cascade rules ----

// cascadeTargets lists what must be deleted together with the given entity,
// excluding the entity itself. Nested children (for example the bindings of a
// spec's responses) are found by the caller deleting recursively.
func cascadeTargets(s *state, kind models.Kind, id string) []ref {
	var out []ref
	add := func(k models.Kind, match func(models.Entity) bool) {
		ids := make([]string, 0)
		for eid, e := range s.entities[k] {
			if match(e) {
				ids = append(ids, eid)
			}
		}
		sort.Strings(ids)
		for _, eid := range ids {
			out = append(out, ref{k, eid})
		}
	}

	switch kind {
	case models.KindSpec:
		ops := s.attachableIDs(id)
		add(models.KindOperationSettings, func(e models.Entity) bool {
			return e.(*models.OperationSettings).SpecID == id
		})
		add(models.KindResponse, func(e models.Entity) bool {
			r := e.(*models.ResponseConfig)
			_, onOp := ops[r.OperationID]
			return r.SpecID == id || onOp
		})
		scoped := func(e models.Entity) bool {
			sc := scopeOf(e)
			_, onOp := ops[sc.OperationID]
			return sc.SpecID == id || onOp
		}
		add(models.KindScriptBinding, scoped)
		add(models.KindCollectionMapping, scoped)
		add(models.KindValidationRule, scoped)
		add(models.KindStateMachineBinding, scoped)
		// A spec's machines go with it, and their bindings with them.
		add(models.KindStateMachine, func(e models.Entity) bool {
			return e.(*models.StateMachine).SpecID == id
		})
	case models.KindResponse:
		onResponse := func(e models.Entity) bool { return scopeOf(e).ResponseConfigID == id }
		add(models.KindScriptBinding, onResponse)
		add(models.KindCollectionMapping, onResponse)
		add(models.KindStateMachineBinding, onResponse)
	case models.KindStateMachine:
		add(models.KindStateMachineBinding, func(e models.Entity) bool {
			return e.(*models.StateMachineBinding).MachineID == id
		})
	case models.KindScript:
		add(models.KindScriptBinding, func(e models.Entity) bool {
			return e.(*models.ScriptBinding).ScriptID == id
		})
	}
	return out
}

type ref struct {
	kind models.Kind
	id   string
}
