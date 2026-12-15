package catalog

import (
	"sort"
	"strings"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// Tx is a catalog transaction, passed to Catalog.Update. Reads see the
// transaction's own writes and return private copies. A Tx must not be used
// after the function it was passed to returns.
type Tx struct {
	reader
	base    *state // the committed state the transaction started from
	skipped map[ref]int64
	touched map[ref]struct{}
	done    bool
}

// newTx starts a transaction on base. skipped holds the revisions of stored
// records that were skipped at load, so writes to the same IDs replace them.
func newTx(base *state, skipped map[ref]int64) *Tx {
	work := base.clone()
	return &Tx{
		reader:  reader{s: work, copies: true},
		base:    base,
		skipped: skipped,
		touched: map[ref]struct{}{},
	}
}

// Put creates or replaces an entity.
//
// If e's revision is not 0, it must equal the stored revision, so a write
// based on stale data fails with ErrConflict; revision 0 skips the check.
// On success e is updated with the stored values, including normalised
// fields and its new revision.
func (tx *Tx) Put(e models.Entity) error { return tx.put(e, false) }

// Insert creates an entity that must not exist yet; otherwise it fails with
// ErrConflict.
func (tx *Tx) Insert(e models.Entity) error { return tx.put(e, true) }

func (tx *Tx) put(e models.Entity, insert bool) error {
	tx.checkOpen()
	if e == nil {
		return invalidf("nil entity")
	}
	kind, id := e.EntityKind(), e.EntityID()
	if err := storage.ValidateID(id); err != nil {
		return invalidf("%s id: %v", kind, err)
	}
	r := ref{kind, id}
	current := tx.s.get(kind, id)
	if insert && current != nil {
		return storage.ConflictError(storage.RecordRef{Kind: kind, ID: id}, 0, current.Revision())
	}
	if rev := e.Revision(); rev != 0 && !insert {
		if err := tx.checkClientRev(r, current, rev); err != nil {
			return err
		}
	}

	stored := cloneEntity(e)
	if err := prepare(tx.s, stored); err != nil {
		return err
	}
	stored.SetRevision(tx.baseRev(r) + 1)
	tx.s.set(stored)
	tx.touched[r] = struct{}{}
	copyInto(e, stored)
	return nil
}

// checkClientRev accepts the revision the entity had when the transaction
// started, or the one it has now inside the transaction.
func (tx *Tx) checkClientRev(r ref, current models.Entity, rev int64) error {
	rr := storage.RecordRef{Kind: r.kind, ID: r.id}
	if current == nil {
		return storage.ConflictError(rr, rev, -1)
	}
	if rev == current.Revision() {
		return nil
	}
	if base := tx.base.get(r.kind, r.id); base != nil && rev == base.Revision() {
		return nil
	}
	return storage.ConflictError(rr, rev, current.Revision())
}

// CheckRev fails with a conflict unless the entity's revision is rev, the
// revision a client read it at. Revision 0 skips the check. It fails with
// ErrNotFound if the entity does not exist. Use it before Delete, which takes
// no revision.
func (tx *Tx) CheckRev(kind models.Kind, id string, rev int64) error {
	tx.checkOpen()
	current := tx.s.get(kind, id)
	if current == nil {
		return notFound(storage.RecordRef{Kind: kind, ID: id})
	}
	if rev == 0 {
		return nil
	}
	return tx.checkClientRev(ref{kind, id}, current, rev)
}

// Delete removes an entity together with everything that depends on it:
//
//   - spec: its operation settings, responses, and the script bindings,
//     collection mappings and validation rules on the spec, its operations
//     and its responses
//   - response: its script bindings and collection mappings
//   - script: the script bindings that use it
//   - tag: responses using it move to the default tag, and it is removed
//     from every spec's enabled tags. The default tag cannot be deleted.
//
// It fails with ErrNotFound if the entity does not exist.
func (tx *Tx) Delete(kind models.Kind, id string) error {
	tx.checkOpen()
	if tx.s.get(kind, id) == nil {
		return notFound(storage.RecordRef{Kind: kind, ID: id})
	}
	if kind == models.KindTag {
		if id == models.DefaultTagName {
			return invalidf("the %q tag cannot be deleted", models.DefaultTagName)
		}
		if err := tx.retag(id, models.DefaultTagName, ""); err != nil {
			return err
		}
	}
	tx.deleteTree(kind, id)
	return nil
}

func (tx *Tx) deleteTree(kind models.Kind, id string) {
	if tx.s.get(kind, id) == nil {
		return // already removed as part of this cascade
	}
	for _, child := range cascadeTargets(tx.s, kind, id) {
		tx.deleteTree(child.kind, child.id)
	}
	tx.s.remove(kind, id)
	tx.touched[ref{kind, id}] = struct{}{}
}

// ReplaceSpec stores spec and moves the configuration of each operation ID
// in moves (key) onto another operation ID of the same spec (value). It is
// how a spec's content changes when operations are renamed, removed or
// reattached, which Put refuses while configuration would be left behind.
//
// Moved are responses, operation settings, and the script bindings,
// collection mappings, validation rules and state machine bindings scoped to
// the operation. Response-scoped bindings and mappings follow their
// response, whose ID does not change. If the target already has operation settings, they are kept
// and the source's are dropped.
//
// Every source must be an operation ID of the spec before the change (a
// derived operation or an orphan) that it no longer has after it, and every
// target must be one it has after it. Once the moves are done, no
// configuration may be left on an operation ID the spec no longer has.
//
// spec's revision is checked as in Put. On failure the transaction must be
// abandoned: return the error from the Update function.
func (tx *Tx) ReplaceSpec(spec *models.Spec, moves map[string]string) error {
	tx.checkOpen()
	if spec == nil {
		return invalidf("nil spec")
	}
	r := ref{models.KindSpec, spec.ID}
	current := tx.s.spec(spec.ID)
	if current == nil {
		return notFound(storage.RecordRef{Kind: models.KindSpec, ID: spec.ID})
	}
	if rev := spec.Rev; rev != 0 {
		if err := tx.checkClientRev(r, current, rev); err != nil {
			return err
		}
	}
	stored := cloneEntity(spec).(*models.Spec)
	if err := prepareSpecFields(tx.s, stored); err != nil {
		return err
	}

	before := tx.s.attachableIDs(spec.ID)
	names := make(map[string]string, len(before))
	for id := range before {
		names[id] = tx.s.describeOperation(id)
	}
	describe := func(id string) string {
		if n, ok := names[id]; ok {
			return n
		}
		return tx.s.describeOperation(id)
	}

	stored.SetRevision(tx.baseRev(r) + 1)
	tx.s.set(stored)
	tx.touched[r] = struct{}{}
	after := tx.s.attachableIDs(spec.ID)

	froms := make([]string, 0, len(moves))
	for from := range moves {
		froms = append(froms, from)
	}
	sort.Strings(froms)
	for _, from := range froms {
		to := moves[from]
		if from == to {
			continue
		}
		if _, ok := before[from]; !ok {
			return invalidf("spec %s: cannot move configuration from %s: not an operation of the spec", spec.ID, from)
		}
		if _, ok := after[from]; ok {
			return invalidf("spec %s: cannot move configuration from %s: the operation is still in the spec", spec.ID, describe(from))
		}
		if _, ok := after[to]; !ok {
			return invalidf("spec %s: cannot move configuration from %s to %s: not an operation of the spec", spec.ID, describe(from), to)
		}
		if err := tx.moveOperationConfig(from, to); err != nil {
			return err
		}
	}

	if err := checkStranded(tx.s, spec.ID, before, after, describe); err != nil {
		return err
	}
	copyInto(spec, stored)
	return nil
}

// moveOperationConfig points everything attached to operation from at
// operation to.
func (tx *Tx) moveOperationConfig(from, to string) error {
	for _, id := range sortedIDs(tx.s.entities[models.KindResponse]) {
		if tx.s.response(id).OperationID != from {
			continue
		}
		moved := clone(tx.s.response(id))
		moved.OperationID = to
		moved.Rev = 0
		if err := tx.Put(moved); err != nil {
			return err
		}
	}
	for _, id := range sortedIDs(tx.s.entities[models.KindScriptBinding]) {
		b := tx.s.get(models.KindScriptBinding, id).(*models.ScriptBinding)
		if b.OperationID != from {
			continue
		}
		moved := clone(b)
		moved.OperationID = to
		moved.Rev = 0
		if err := tx.Put(moved); err != nil {
			return err
		}
	}
	for _, id := range sortedIDs(tx.s.entities[models.KindCollectionMapping]) {
		m := tx.s.get(models.KindCollectionMapping, id).(*models.CollectionMapping)
		if m.OperationID != from {
			continue
		}
		moved := clone(m)
		moved.OperationID = to
		moved.Rev = 0
		if err := tx.Put(moved); err != nil {
			return err
		}
	}
	for _, id := range sortedIDs(tx.s.entities[models.KindValidationRule]) {
		v := tx.s.get(models.KindValidationRule, id).(*models.ValidationRule)
		if v.OperationID != from {
			continue
		}
		moved := clone(v)
		moved.OperationID = to
		moved.Rev = 0
		if err := tx.Put(moved); err != nil {
			return err
		}
	}
	for _, id := range sortedIDs(tx.s.entities[models.KindStateMachineBinding]) {
		b := tx.s.get(models.KindStateMachineBinding, id).(*models.StateMachineBinding)
		if b.OperationID != from {
			continue
		}
		moved := clone(b)
		moved.OperationID = to
		moved.Rev = 0
		if err := tx.Put(moved); err != nil {
			return err
		}
	}
	if set := tx.s.settings(from); set != nil {
		if tx.s.settings(to) == nil {
			moved := clone(set)
			moved.ID = to
			moved.Rev = 0
			if err := tx.Insert(moved); err != nil {
				return err
			}
		}
		tx.s.remove(models.KindOperationSettings, from)
		tx.touched[ref{models.KindOperationSettings, from}] = struct{}{}
	}
	return nil
}

// DeleteOperationConfig deletes everything attached to an operation ID:
// its responses (with their script bindings and collection mappings), its
// operation settings, and the script bindings, collection mappings and
// validation rules scoped to it. The operation itself is derived from spec
// content, or listed as an orphan on the spec, and is not changed. It fails
// with ErrNotFound unless the ID is an operation or an orphan.
func (tx *Tx) DeleteOperationConfig(opID string) error {
	tx.checkOpen()
	if _, ok := tx.s.attachableSpec(opID); !ok {
		return notFound(storage.RecordRef{Kind: models.KindOperationSettings, ID: opID})
	}
	for _, id := range sortedIDs(tx.s.entities[models.KindResponse]) {
		if r := tx.s.response(id); r != nil && r.OperationID == opID {
			tx.deleteTree(models.KindResponse, id)
		}
	}
	for _, kind := range scopedKinds {
		for _, id := range sortedIDs(tx.s.entities[kind]) {
			if e := tx.s.get(kind, id); e != nil && scopeOf(e).OperationID == opID {
				tx.deleteTree(kind, id)
			}
		}
	}
	if tx.s.settings(opID) != nil {
		tx.deleteTree(models.KindOperationSettings, opID)
	}
	return nil
}

// RenameTag renames a tag and updates every response and spec that refers to
// it, in the same transaction.
func (tx *Tx) RenameTag(oldName, newName string) error {
	tx.checkOpen()
	old := tx.s.tag(oldName)
	if old == nil {
		return notFound(storage.RecordRef{Kind: models.KindTag, ID: oldName})
	}
	if oldName == newName {
		return nil
	}
	if oldName == models.DefaultTagName {
		return invalidf("the %q tag cannot be renamed", models.DefaultTagName)
	}
	renamed := clone(old)
	renamed.Name = newName
	renamed.Rev = 0
	renamed.UpdatedAt = time.Now()
	if err := tx.Insert(renamed); err != nil {
		return err
	}
	if err := tx.retag(oldName, newName, newName); err != nil {
		return err
	}
	tx.s.remove(models.KindTag, oldName)
	tx.touched[ref{models.KindTag, oldName}] = struct{}{}
	return nil
}

// retag moves every reference to tag from: responses using it get tag
// responseTag, and in each spec's enabled tags it is replaced by specTag, or
// removed when specTag is empty.
func (tx *Tx) retag(from, responseTag, specTag string) error {
	for _, id := range sortedIDs(tx.s.entities[models.KindResponse]) {
		r := tx.s.response(id)
		if r.Tag != from {
			continue
		}
		updated := clone(r)
		updated.Tag = responseTag
		if err := tx.Put(updated); err != nil {
			return err
		}
	}
	for _, id := range sortedIDs(tx.s.entities[models.KindSpec]) {
		spec := tx.s.spec(id)
		found := false
		tags := make([]string, 0, len(spec.EnabledTags))
		seen := map[string]bool{}
		for _, t := range spec.EnabledTags {
			if t == from {
				found = true
				t = specTag
			}
			if t == "" || seen[t] {
				continue
			}
			seen[t] = true
			tags = append(tags, t)
		}
		if !found {
			continue
		}
		updated := clone(spec)
		updated.EnabledTags = tags
		if err := tx.Put(updated); err != nil {
			return err
		}
	}
	return nil
}

// replaceSameNamedScenario deletes a scenario that has e's name but another
// ID, when e is an AI scenario.
func (tx *Tx) replaceSameNamedScenario(e models.Entity) error {
	a, ok := e.(*models.AIScenario)
	if !ok {
		return nil
	}
	name := strings.TrimSpace(a.Name)
	for _, id := range sortedIDs(tx.s.entities[models.KindAIScenario]) {
		other := tx.s.entities[models.KindAIScenario][id].(*models.AIScenario)
		if id != a.ID && strings.EqualFold(other.Name, name) {
			return tx.Delete(models.KindAIScenario, id)
		}
	}
	return nil
}

// baseRev returns the revision currently stored in the backend for r, or 0.
func (tx *Tx) baseRev(r ref) int64 {
	if e := tx.base.get(r.kind, r.id); e != nil {
		return e.Revision()
	}
	return tx.skipped[r]
}

func (tx *Tx) checkOpen() {
	if tx.done {
		panic("catalog: Tx used after Update returned")
	}
}

// mutations turns the transaction's changes into backend mutations: puts in
// dependency order, then deletes in reverse dependency order, so a backend
// without atomic commits never stores a child before its parent.
func (tx *Tx) mutations() ([]storage.Mutation, error) {
	var puts, deletes []storage.Mutation
	for _, r := range sortedRefs(tx.touched) {
		cur := tx.s.get(r.kind, r.id)
		base := tx.base.get(r.kind, r.id)
		switch {
		case cur != nil:
			rec, err := encode(cur)
			if err != nil {
				return nil, err
			}
			puts = append(puts, storage.PutMutation(rec, tx.baseRev(r)))
		case base != nil || tx.skipped[r] > 0:
			deletes = append(deletes, storage.DeleteMutation(storage.RecordRef{Kind: r.kind, ID: r.id}, tx.baseRev(r)))
		}
	}
	for i, j := 0, len(deletes)-1; i < j; i, j = i+1, j-1 {
		deletes[i], deletes[j] = deletes[j], deletes[i]
	}
	return append(puts, deletes...), nil
}

// Deleted lists the records the transaction has deleted so far, cascades
// included, in dependency order.
func (tx *Tx) Deleted() []storage.RecordRef {
	tx.checkOpen()
	var out []storage.RecordRef
	for _, r := range sortedRefs(tx.touched) {
		if tx.s.get(r.kind, r.id) == nil && tx.base.get(r.kind, r.id) != nil {
			out = append(out, storage.RecordRef{Kind: r.kind, ID: r.id})
		}
	}
	return out
}

// changedRefs lists the refs the transaction changed, for change listeners.
func (tx *Tx) changedRefs() []storage.RecordRef {
	out := make([]storage.RecordRef, 0, len(tx.touched))
	for _, r := range sortedRefs(tx.touched) {
		if tx.s.get(r.kind, r.id) == nil && tx.baseRev(r) == 0 {
			continue
		}
		out = append(out, storage.RecordRef{Kind: r.kind, ID: r.id})
	}
	return out
}

var kindRank = func() map[models.Kind]int {
	m := map[models.Kind]int{}
	for i, k := range models.AllKinds {
		m[k] = i
	}
	return m
}()

func sortedRefs(set map[ref]struct{}) []ref {
	out := make([]ref, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].kind != out[j].kind {
			return kindRank[out[i].kind] < kindRank[out[j].kind]
		}
		return out[i].id < out[j].id
	})
	return out
}

func sortedIDs(m map[string]models.Entity) []string {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
