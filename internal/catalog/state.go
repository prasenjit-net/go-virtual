package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"sync"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/parser"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// state is one version of the catalog: every entity plus derived indexes.
//
// A published state (the one View returns) is never modified. Transactions
// work on a clone, whose entity maps are copied shallowly; entities
// themselves are never mutated in place, only replaced.
type state struct {
	entities map[models.Kind]map[string]models.Entity
	cache    *opCache

	// Operation index: derived from specs and operation settings.
	opsDirty   bool
	operations map[string]*models.Operation
	opsBySpec  map[string][]*models.Operation
	orphans    map[string]orphanEntry // orphaned operation ID → its spec and description
	opKeys     map[string]struct{}    // cache keys used by this state

	// List indexes: everything else.
	listsDirty          bool
	responsesByOp       map[string][]*models.ResponseConfig
	bindingsByScope     map[models.Scope][]*models.ScriptBinding
	mappingsByScope     map[models.Scope][]*models.CollectionMapping
	validationsByScope  map[models.Scope][]*models.ValidationRule
	machinesBySpec      map[string][]*models.StateMachine
	smBindingsByScope   map[models.Scope][]*models.StateMachineBinding
	smBindingsByMachine map[string][]*models.StateMachineBinding
	specsSorted         []*models.Spec
	scriptsSorted       []*models.Script
	tagsSorted          []*models.Tag
	aiSorted            []*models.AIScenario
}

func newState(cache *opCache) *state {
	s := &state{
		entities:   make(map[models.Kind]map[string]models.Entity, len(models.AllKinds)),
		cache:      cache,
		opsDirty:   true,
		listsDirty: true,
	}
	for _, k := range models.AllKinds {
		s.entities[k] = map[string]models.Entity{}
	}
	return s
}

// clone returns a working copy for a transaction. Indexes are rebuilt
// lazily, so the copy only pays for what it reads after writing.
func (s *state) clone() *state {
	c := &state{
		entities:   make(map[models.Kind]map[string]models.Entity, len(s.entities)),
		cache:      s.cache,
		opsDirty:   true,
		listsDirty: true,
	}
	for k, m := range s.entities {
		cm := make(map[string]models.Entity, len(m))
		for id, e := range m {
			cm[id] = e
		}
		c.entities[k] = cm
	}
	// Reuse the parent's indexes until the first write.
	if !s.opsDirty {
		c.operations, c.opsBySpec, c.orphans, c.opKeys, c.opsDirty = s.operations, s.opsBySpec, s.orphans, s.opKeys, false
	}
	if !s.listsDirty {
		c.responsesByOp, c.bindingsByScope, c.mappingsByScope, c.validationsByScope = s.responsesByOp, s.bindingsByScope, s.mappingsByScope, s.validationsByScope
		c.machinesBySpec, c.smBindingsByScope, c.smBindingsByMachine = s.machinesBySpec, s.smBindingsByScope, s.smBindingsByMachine
		c.specsSorted, c.scriptsSorted, c.tagsSorted, c.aiSorted = s.specsSorted, s.scriptsSorted, s.tagsSorted, s.aiSorted
		c.listsDirty = false
	}
	return c
}

func (s *state) get(kind models.Kind, id string) models.Entity {
	return s.entities[kind][id]
}

func (s *state) set(e models.Entity) {
	s.entities[e.EntityKind()][e.EntityID()] = e
	s.touch(e.EntityKind())
}

func (s *state) remove(kind models.Kind, id string) {
	delete(s.entities[kind], id)
	s.touch(kind)
}

func (s *state) touch(kind models.Kind) {
	s.listsDirty = true
	if kind == models.KindSpec || kind == models.KindOperationSettings {
		s.opsDirty = true
	}
}

func (s *state) count() int {
	n := 0
	for _, m := range s.entities {
		n += len(m)
	}
	return n
}

// records encodes every entity in Load order.
func (s *state) records() ([]storage.Record, error) {
	out := make([]storage.Record, 0, s.count())
	for _, k := range models.AllKinds {
		for _, e := range s.entities[k] {
			r, err := encode(e)
			if err != nil {
				return nil, err
			}
			out = append(out, r)
		}
	}
	storage.SortRecords(out)
	return out, nil
}

// ---- typed lookups (no index needed) ----

func (s *state) spec(id string) *models.Spec {
	e, _ := s.get(models.KindSpec, id).(*models.Spec)
	return e
}

func (s *state) response(id string) *models.ResponseConfig {
	e, _ := s.get(models.KindResponse, id).(*models.ResponseConfig)
	return e
}

func (s *state) script(id string) *models.Script {
	e, _ := s.get(models.KindScript, id).(*models.Script)
	return e
}

func (s *state) settings(id string) *models.OperationSettings {
	e, _ := s.get(models.KindOperationSettings, id).(*models.OperationSettings)
	return e
}

func (s *state) tag(name string) *models.Tag {
	e, _ := s.get(models.KindTag, name).(*models.Tag)
	return e
}

// ---- operation index ----

func (s *state) ensureOps() {
	if !s.opsDirty {
		return
	}
	s.operations = map[string]*models.Operation{}
	s.opsBySpec = map[string][]*models.Operation{}
	s.orphans = map[string]orphanEntry{}
	s.opKeys = map[string]struct{}{}
	for _, e := range s.entities[models.KindSpec] {
		spec := e.(*models.Spec)
		for i := range spec.OrphanedOperations {
			o := &spec.OrphanedOperations[i]
			s.orphans[o.ID] = orphanEntry{specID: spec.ID, op: o}
		}
		key, ops, err := s.cache.ops(spec)
		s.opKeys[key] = struct{}{}
		if err != nil {
			// Invalid content never passes a write; it can only arrive
			// through Watch from a newer or misbehaving writer. Serve no
			// operations for it rather than failing.
			continue
		}
		list := make([]*models.Operation, 0, len(ops))
		for _, op := range ops {
			if set := s.settings(op.ID); set != nil && set.SpecID == spec.ID {
				withSettings := *op
				withSettings.SignatureConfig = set.SignatureConfig
				withSettings.Rev = set.Rev
				op = &withSettings
			}
			s.operations[op.ID] = op
			list = append(list, op)
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].Path != list[j].Path {
				return list[i].Path < list[j].Path
			}
			return list[i].Method < list[j].Method
		})
		s.opsBySpec[spec.ID] = list
	}
	s.opsDirty = false
}

func (s *state) operation(id string) *models.Operation {
	s.ensureOps()
	return s.operations[id]
}

func (s *state) operationsOf(specID string) []*models.Operation {
	s.ensureOps()
	return s.opsBySpec[specID]
}

// orphanEntry is an orphaned operation and the spec that lists it.
type orphanEntry struct {
	specID string
	op     *models.OrphanedOperation
}

func (s *state) orphan(id string) (orphanEntry, bool) {
	s.ensureOps()
	o, ok := s.orphans[id]
	return o, ok
}

// attachableSpec returns the spec an operation ID belongs to, if
// configuration may point at it: an operation derived from the spec's
// content, or one of its orphaned operations.
func (s *state) attachableSpec(opID string) (string, bool) {
	if op := s.operation(opID); op != nil {
		return op.SpecID, true
	}
	if o, ok := s.orphan(opID); ok {
		return o.specID, true
	}
	return "", false
}

// attachableIDs returns every operation ID of a spec that configuration may
// point at.
func (s *state) attachableIDs(specID string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, op := range s.operationsOf(specID) {
		out[op.ID] = struct{}{}
	}
	if spec := s.spec(specID); spec != nil {
		for _, o := range spec.OrphanedOperations {
			out[o.ID] = struct{}{}
		}
	}
	return out
}

// ---- list indexes ----

func (s *state) ensureLists() {
	if !s.listsDirty {
		return
	}
	s.responsesByOp = map[string][]*models.ResponseConfig{}
	for _, e := range s.entities[models.KindResponse] {
		r := e.(*models.ResponseConfig)
		s.responsesByOp[r.OperationID] = append(s.responsesByOp[r.OperationID], r)
	}
	for _, list := range s.responsesByOp {
		sort.Slice(list, func(i, j int) bool {
			if list[i].Priority != list[j].Priority {
				return list[i].Priority < list[j].Priority
			}
			return list[i].ID < list[j].ID
		})
	}

	s.bindingsByScope = map[models.Scope][]*models.ScriptBinding{}
	for _, e := range s.entities[models.KindScriptBinding] {
		b := e.(*models.ScriptBinding)
		s.bindingsByScope[b.Scope()] = append(s.bindingsByScope[b.Scope()], b)
	}
	for _, list := range s.bindingsByScope {
		sort.Slice(list, func(i, j int) bool { return byOrder(list[i].Order, list[j].Order, list[i].ID, list[j].ID) })
	}

	s.mappingsByScope = map[models.Scope][]*models.CollectionMapping{}
	for _, e := range s.entities[models.KindCollectionMapping] {
		m := e.(*models.CollectionMapping)
		s.mappingsByScope[m.Scope()] = append(s.mappingsByScope[m.Scope()], m)
	}
	for _, list := range s.mappingsByScope {
		sort.Slice(list, func(i, j int) bool { return byOrder(list[i].Order, list[j].Order, list[i].ID, list[j].ID) })
	}

	s.validationsByScope = map[models.Scope][]*models.ValidationRule{}
	for _, e := range s.entities[models.KindValidationRule] {
		v := e.(*models.ValidationRule)
		s.validationsByScope[v.Scope()] = append(s.validationsByScope[v.Scope()], v)
	}
	for _, list := range s.validationsByScope {
		sort.Slice(list, func(i, j int) bool { return byOrder(list[i].Order, list[j].Order, list[i].ID, list[j].ID) })
	}

	s.machinesBySpec = map[string][]*models.StateMachine{}
	for _, e := range s.entities[models.KindStateMachine] {
		m := e.(*models.StateMachine)
		s.machinesBySpec[m.SpecID] = append(s.machinesBySpec[m.SpecID], m)
	}
	for _, list := range s.machinesBySpec {
		sort.Slice(list, func(i, j int) bool {
			if list[i].Name != list[j].Name {
				return list[i].Name < list[j].Name
			}
			return list[i].ID < list[j].ID
		})
	}

	s.smBindingsByScope = map[models.Scope][]*models.StateMachineBinding{}
	s.smBindingsByMachine = map[string][]*models.StateMachineBinding{}
	for _, e := range s.entities[models.KindStateMachineBinding] {
		b := e.(*models.StateMachineBinding)
		s.smBindingsByScope[b.Scope()] = append(s.smBindingsByScope[b.Scope()], b)
		s.smBindingsByMachine[b.MachineID] = append(s.smBindingsByMachine[b.MachineID], b)
	}
	for _, list := range s.smBindingsByMachine {
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	}
	for _, list := range s.smBindingsByScope {
		sort.Slice(list, func(i, j int) bool { return byOrder(list[i].Order, list[j].Order, list[i].ID, list[j].ID) })
	}

	s.specsSorted = sortedByName[*models.Spec](s.entities[models.KindSpec], func(e models.Entity) string { return e.(*models.Spec).Name })
	s.scriptsSorted = sortedByName[*models.Script](s.entities[models.KindScript], func(e models.Entity) string { return e.(*models.Script).Name })
	s.tagsSorted = sortedByName[*models.Tag](s.entities[models.KindTag], func(e models.Entity) string { return e.(*models.Tag).Name })
	s.aiSorted = sortedByName[*models.AIScenario](s.entities[models.KindAIScenario], func(e models.Entity) string {
		return strings.ToLower(e.(*models.AIScenario).Name)
	})
	s.listsDirty = false
}

// index builds every index. Called before a state is published, so readers
// never trigger a rebuild.
func (s *state) index() {
	s.ensureOps()
	s.ensureLists()
}

func byOrder(oi, oj int, idi, idj string) bool {
	if oi != oj {
		return oi < oj
	}
	return idi < idj
}

func sortedByName[T models.Entity](m map[string]models.Entity, name func(models.Entity) string) []T {
	list := make([]models.Entity, 0, len(m))
	for _, e := range m {
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool {
		ni, nj := name(list[i]), name(list[j])
		if ni != nj {
			return ni < nj
		}
		return list[i].EntityID() < list[j].EntityID()
	})
	out := make([]T, len(list))
	for i, e := range list {
		out[i] = e.(T)
	}
	return out
}

// ---- derived operation cache ----

// opCache parses spec content once per (spec ID, base path, content) and
// shares the resulting operations between states. Cached operations are
// read-only.
type opCache struct {
	mu     sync.Mutex
	parser *parser.Parser
	m      map[string]opCacheEntry
}

type opCacheEntry struct {
	ops []*models.Operation
	err error
}

func newOpCache() *opCache {
	return &opCache{parser: parser.NewParser(), m: map[string]opCacheEntry{}}
}

func opCacheKey(spec *models.Spec) string {
	sum := sha256.Sum256([]byte(spec.Content))
	return spec.ID + "\x00" + spec.BasePath + "\x00" + hex.EncodeToString(sum[:])
}

// ops returns the derived operations for spec, parsing and validating its
// content on first use.
func (c *opCache) ops(spec *models.Spec) (string, []*models.Operation, error) {
	key := opCacheKey(spec)
	c.mu.Lock()
	entry, ok := c.m[key]
	c.mu.Unlock()
	if ok {
		return key, entry.ops, entry.err
	}
	ops, err := c.parser.ParseSpecOperations(spec.Content, spec.ID, spec.BasePath)
	entry = opCacheEntry{ops: ops, err: err}
	c.mu.Lock()
	c.m[key] = entry
	c.mu.Unlock()
	return key, ops, err
}

// retain drops cache entries not used by keep.
func (c *opCache) retain(keep map[string]struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.m {
		if _, ok := keep[k]; !ok {
			delete(c.m, k)
		}
	}
}
