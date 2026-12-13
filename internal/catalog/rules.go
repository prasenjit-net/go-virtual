package catalog

import (
	"sort"
	"strings"

	"github.com/prasenjit/go-virtual/internal/models"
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
	default:
		return invalidf("unsupported entity type %T", e)
	}
}

func prepareSpec(s *state, spec *models.Spec) error {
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

	// A content change must not strand configuration on operations that no
	// longer exist. Spec re-import will handle this explicitly; until then,
	// such a change is rejected.
	if s.spec(spec.ID) == nil {
		return nil
	}
	kept := make(map[string]struct{}, len(ops))
	for _, op := range ops {
		kept[op.ID] = struct{}{}
	}
	var stranded []string
	for _, old := range s.operationsOf(spec.ID) {
		if _, ok := kept[old.ID]; ok {
			continue
		}
		if hasOperationChildren(s, old.ID) {
			stranded = append(stranded, old.Method+" "+old.Path)
		}
	}
	if len(stranded) > 0 {
		sort.Strings(stranded)
		return invalidf("spec %s: new content removes operations that still have configuration: %s", spec.ID, strings.Join(stranded, ", "))
	}
	return nil
}

func prepareSettings(s *state, set *models.OperationSettings) error {
	spec := s.spec(set.SpecID)
	if spec == nil {
		return invalidf("operation settings %s: spec %q does not exist", set.ID, set.SpecID)
	}
	op := s.operation(set.ID)
	if op == nil || op.SpecID != set.SpecID {
		return invalidf("operation settings %s: spec %q has no such operation", set.ID, set.SpecID)
	}
	if set.SignatureConfig != nil {
		set.SignatureConfig.Normalize()
	}
	return nil
}

func prepareResponse(s *state, r *models.ResponseConfig) error {
	op := s.operation(r.OperationID)
	if op == nil {
		return invalidf("response %s: operation %q does not exist", r.ID, r.OperationID)
	}
	r.SpecID = op.SpecID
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
		if s.operation(scope.OperationID) == nil {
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
	for _, kind := range []models.Kind{models.KindScriptBinding, models.KindCollectionMapping, models.KindValidationRule} {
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
	}
	return models.Scope{}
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
		ops := map[string]struct{}{}
		for _, op := range s.operationsOf(id) {
			ops[op.ID] = struct{}{}
		}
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
	case models.KindResponse:
		onResponse := func(e models.Entity) bool { return scopeOf(e).ResponseConfigID == id }
		add(models.KindScriptBinding, onResponse)
		add(models.KindCollectionMapping, onResponse)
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
