// Package specdiff compares a spec's operations before and after its content
// changes, and plans what happens to the configuration attached to each
// operation: kept, moved to a renamed operation, or left on an orphan.
//
// It is pure: it reads no storage. The caller adds what is attached to each
// operation and applies the plan (see catalog.Tx.ReplaceSpec).
package specdiff

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/parser"
)

// Kind says what happens to an operation.
type Kind string

const (
	// KindUnchanged: same method and path, nothing the user cares about changed.
	KindUnchanged Kind = "unchanged"
	// KindModified: same method and path, but Changes lists what changed.
	KindModified Kind = "modified"
	// KindRenamed: the operation's method or path changed; its configuration
	// moves to the new operation.
	KindRenamed Kind = "renamed"
	// KindRestored: an orphan whose method and path are back in the content.
	// Its configuration is live again; the ID is the same.
	KindRestored Kind = "restored"
	// KindAdded: a new operation with no configuration.
	KindAdded Kind = "added"
	// KindRemoved: an operation that is no longer in the content.
	KindRemoved Kind = "removed"
)

// How says which rule matched an old operation to a new one.
type How string

const (
	HowExact       How = "exact"        // same method and path, so the same ID
	HowParamRename How = "param-rename" // same method and path once parameter names are ignored
	HowOperationID How = "operation-id" // same method and explicit OpenAPI operationId
	HowManual      How = "manual"       // paired by the user (Overrides.Renames)
)

// Ref identifies an operation in a plan.
type Ref struct {
	ID          string `json:"id"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	OperationID string `json:"operationId,omitempty"`
	Summary     string `json:"summary,omitempty"`
	Orphan      bool   `json:"orphan,omitempty"` // an orphaned operation of the spec, not one in the content
}

// Entry is one line of a plan. Old is nil for added operations, New for
// removed ones.
type Entry struct {
	Kind Kind `json:"kind"`
	How  How  `json:"how,omitempty"`
	Old  *Ref `json:"old,omitempty"`
	New  *Ref `json:"new,omitempty"`
	// Changes lists the fields that differ between Old and New, from
	// ChangeFields.
	Changes []string `json:"changes,omitempty"`
	// ParamRenames maps old path parameter names to new ones, when the path
	// is the same apart from them.
	ParamRenames map[string]string `json:"paramRenames,omitempty"`

	oldOp, newOp *models.Operation // nil for an orphan, an added or a removed operation
}

// Fields reported in Entry.Changes.
const (
	ChangeMethod               = "method"
	ChangePath                 = "path"
	ChangeSummary              = "summary"
	ChangeDescription          = "description"
	ChangeTags                 = "tags"
	ChangeDeclaredPathParams   = "declaredPathParams"
	ChangeDeclaredQueryParams  = "declaredQueryParams"
	ChangeDeclaredHeaderParams = "declaredHeaderParams"
	ChangeDeclaredBodyFields   = "declaredBodyFields"
	ChangeHasRequestBody       = "hasRequestBody"
	ChangeExampleResponse      = "exampleResponse"
)

// Ambiguity is a group of old and new operations that a rule could pair in
// more than one way. None of them is paired automatically: they appear as
// removed and added, and the user may pair them with Overrides.Renames.
type Ambiguity struct {
	By  How   `json:"by"`
	Old []Ref `json:"old"`
	New []Ref `json:"new"`
}

// Summary counts a plan's entries.
type Summary struct {
	Unchanged int `json:"unchanged"`
	Modified  int `json:"modified"`
	Renamed   int `json:"renamed"`
	Restored  int `json:"restored"`
	Added     int `json:"added"`
	Removed   int `json:"removed"`
	Ambiguous int `json:"ambiguous"`
}

// Rename pairs an old operation (or orphan) with a new one by hand.
type Rename struct {
	FromID   string `json:"fromId"`
	ToMethod string `json:"toMethod"`
	ToPath   string `json:"toPath"`
}

// Overrides are the user's corrections to the automatic matching.
type Overrides struct {
	// Renames pair operations by hand. They win over the param-rename and
	// operation-id rules.
	Renames []Rename `json:"renames,omitempty"`
	// RejectRenames lists old operation IDs that must not be matched by the
	// param-rename and operation-id rules.
	RejectRenames []string `json:"rejectRenames,omitempty"`
}

// ErrOverride is returned when Overrides name operations that do not exist
// or cannot be paired.
var ErrOverride = errors.New("specdiff: invalid override")

// Plan is the result of Compute.
type Plan struct {
	Summary    Summary     `json:"summary"`
	Operations []Entry     `json:"operations"`
	Ambiguous  []Ambiguity `json:"ambiguous"`
	// KeptOrphans are the spec's orphans that stay orphaned.
	KeptOrphans []Ref `json:"keptOrphans"`

	keptOrphans []models.OrphanedOperation
}

// candidate is an old operation or orphan.
type candidate struct {
	ref Ref
	op  *models.Operation // nil for an orphan
	orp models.OrphanedOperation
}

// Compute plans the change from old (the operations derived from the current
// content) and orphans (the spec's orphaned operations) to next (the
// operations derived from the new content, with the same spec ID).
//
// Old operations and orphans are matched to new ones in passes; each pass
// only sees what earlier passes left:
//
//  1. exact: same ID, which means the same method and path
//  2. manual: Overrides.Renames
//  3. param-rename: same method, same path once {names} are ignored
//  4. operation-id: same method and the same explicit OpenAPI operationId
//
// Passes 3 and 4 only pair operations that are unique on both sides;
// otherwise the group is reported in Ambiguous. A method change is only
// matched by hand. Unmatched old operations are removed, unmatched orphans
// stay orphaned, and unmatched new operations are added.
func Compute(old []*models.Operation, orphans []models.OrphanedOperation, next []*models.Operation, ov Overrides) (*Plan, error) {
	var cands []candidate
	known := map[string]bool{}
	for _, op := range old {
		cands = append(cands, candidate{ref: refOf(op), op: op})
		known[op.ID] = true
	}
	for _, o := range orphans {
		if known[o.ID] {
			continue
		}
		cands = append(cands, candidate{
			ref: Ref{ID: o.ID, Method: strings.ToUpper(o.Method), Path: o.Path, OperationID: o.OperationID, Summary: o.Summary, Orphan: true},
			orp: o,
		})
		known[o.ID] = true
	}
	sort.Slice(cands, func(i, j int) bool { return lessRef(cands[i].ref, cands[j].ref) })
	news := slices.Clone(next)
	sort.Slice(news, func(i, j int) bool { return lessRef(refOf(news[i]), refOf(news[j])) })

	newByID := map[string]*models.Operation{}
	for _, op := range news {
		newByID[op.ID] = op
	}
	usedOld := map[string]bool{}
	usedNew := map[string]bool{}
	var entries []Entry

	pair := func(c candidate, n *models.Operation, how How) {
		usedOld[c.ref.ID] = true
		usedNew[n.ID] = true
		nr := refOf(n)
		e := Entry{How: how, Old: ptr(c.ref), New: &nr, Changes: changes(c, n), oldOp: c.op, newOp: n}
		switch {
		case c.ref.ID == n.ID && c.op == nil:
			e.Kind = KindRestored
		case c.ref.ID == n.ID && len(e.Changes) == 0:
			e.Kind = KindUnchanged
		case c.ref.ID == n.ID:
			e.Kind = KindModified
		default:
			e.Kind = KindRenamed
			if c.ref.Method == nr.Method {
				e.ParamRenames = paramRenames(c.ref.Path, nr.Path)
			}
		}
		entries = append(entries, e)
	}

	// 1. Exact.
	for _, c := range cands {
		if n, ok := newByID[c.ref.ID]; ok {
			pair(c, n, HowExact)
		}
	}

	// 2. Manual.
	byID := map[string]candidate{}
	for _, c := range cands {
		byID[c.ref.ID] = c
	}
	rejected := map[string]bool{}
	for _, id := range ov.RejectRenames {
		if _, ok := byID[id]; !ok {
			return nil, fmt.Errorf("%w: rejectRenames: %s is not an operation of the spec", ErrOverride, id)
		}
		rejected[id] = true
	}
	for _, rn := range ov.Renames {
		c, ok := byID[rn.FromID]
		if !ok {
			return nil, fmt.Errorf("%w: renames: %s is not an operation of the spec", ErrOverride, rn.FromID)
		}
		if usedOld[rn.FromID] {
			return nil, fmt.Errorf("%w: renames: %s %s is already matched", ErrOverride, c.ref.Method, c.ref.Path)
		}
		n := findNew(news, rn.ToMethod, rn.ToPath)
		if n == nil {
			return nil, fmt.Errorf("%w: renames: the new content has no %s %s", ErrOverride, strings.ToUpper(rn.ToMethod), rn.ToPath)
		}
		if usedNew[n.ID] {
			return nil, fmt.Errorf("%w: renames: %s %s is already matched", ErrOverride, n.Method, n.Path)
		}
		pair(c, n, HowManual)
	}

	// 3 and 4. Automatic renames.
	var groups []Ambiguity
	auto := func(how How, key func(Ref) (string, bool)) {
		olds := map[string][]candidate{}
		for _, c := range cands {
			if usedOld[c.ref.ID] || rejected[c.ref.ID] {
				continue
			}
			if k, ok := key(c.ref); ok {
				olds[k] = append(olds[k], c)
			}
		}
		newsByKey := map[string][]*models.Operation{}
		for _, n := range news {
			if usedNew[n.ID] {
				continue
			}
			if k, ok := key(refOf(n)); ok {
				newsByKey[k] = append(newsByKey[k], n)
			}
		}
		keys := make([]string, 0, len(olds))
		for k := range olds {
			if len(newsByKey[k]) > 0 {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			o, n := olds[k], newsByKey[k]
			if len(o) == 1 && len(n) == 1 {
				pair(o[0], n[0], how)
				continue
			}
			g := Ambiguity{By: how}
			for _, c := range o {
				g.Old = append(g.Old, c.ref)
			}
			for _, op := range n {
				g.New = append(g.New, refOf(op))
			}
			groups = append(groups, g)
		}
	}
	auto(HowParamRename, func(r Ref) (string, bool) {
		return r.Method + " " + normalizePath(r.Path), true
	})
	auto(HowOperationID, func(r Ref) (string, bool) {
		if r.OperationID == "" || r.OperationID == parser.DefaultOperationID(r.Method, r.Path) {
			return "", false
		}
		return r.Method + " " + r.OperationID, true
	})

	p := &Plan{Ambiguous: []Ambiguity{}, KeptOrphans: []Ref{}}
	for _, g := range groups {
		g.Old = slices.DeleteFunc(g.Old, func(r Ref) bool { return usedOld[r.ID] })
		g.New = slices.DeleteFunc(g.New, func(r Ref) bool { return usedNew[r.ID] })
		if len(g.Old) > 0 && len(g.New) > 0 {
			p.Ambiguous = append(p.Ambiguous, g)
		}
	}

	for _, c := range cands {
		if usedOld[c.ref.ID] {
			continue
		}
		if c.op == nil {
			p.KeptOrphans = append(p.KeptOrphans, c.ref)
			p.keptOrphans = append(p.keptOrphans, c.orp)
			continue
		}
		entries = append(entries, Entry{Kind: KindRemoved, Old: ptr(c.ref)})
	}
	for _, n := range news {
		if !usedNew[n.ID] {
			entries = append(entries, Entry{Kind: KindAdded, New: ptr(refOf(n))})
		}
	}

	sort.SliceStable(entries, func(i, j int) bool { return lessEntry(entries[i], entries[j]) })
	p.Operations = entries
	if p.Operations == nil {
		p.Operations = []Entry{}
	}
	for _, e := range entries {
		switch e.Kind {
		case KindUnchanged:
			p.Summary.Unchanged++
		case KindModified:
			p.Summary.Modified++
		case KindRenamed:
			p.Summary.Renamed++
		case KindRestored:
			p.Summary.Restored++
		case KindAdded:
			p.Summary.Added++
		case KindRemoved:
			p.Summary.Removed++
		}
	}
	p.Summary.Ambiguous = len(p.Ambiguous)
	return p, nil
}

// Moves returns, for every renamed operation, its old ID and its new one:
// the moves for catalog.Tx.ReplaceSpec.
func (p *Plan) Moves() map[string]string {
	out := map[string]string{}
	for _, e := range p.Operations {
		if e.Kind == KindRenamed {
			out[e.Old.ID] = e.New.ID
		}
	}
	return out
}

// Removed returns the operations the new content no longer has.
func (p *Plan) Removed() []Ref {
	var out []Ref
	for _, e := range p.Operations {
		if e.Kind == KindRemoved {
			out = append(out, *e.Old)
		}
	}
	return out
}

// Orphans returns the spec's orphaned operations after the change: the
// orphans that stay orphaned and, when orphanRemoved is set, every removed
// operation, orphaned at now. Removed operations that the caller deletes
// the configuration of should not be orphaned.
func (p *Plan) Orphans(orphanRemoved bool, now time.Time) []models.OrphanedOperation {
	out := slices.Clone(p.keptOrphans)
	if orphanRemoved {
		for _, r := range p.Removed() {
			out = append(out, models.OrphanedOperation{
				ID: r.ID, Method: r.Method, Path: r.Path, OperationID: r.OperationID, Summary: r.Summary, OrphanedAt: now,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].Method != out[j].Method {
			return out[i].Method < out[j].Method
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Hash returns a digest of the plan and extra (for example what is attached
// to each operation), so a client can apply exactly the plan it reviewed:
// "sha256:" and 64 hex digits. It is the same for the same plan, whatever
// order the inputs came in.
func (p *Plan) Hash(extra any) string {
	data, err := json.Marshal(struct {
		Plan  *Plan `json:"plan"`
		Extra any   `json:"extra,omitempty"`
	}{p, extra})
	if err != nil {
		panic(fmt.Sprintf("specdiff: hash: %v", err))
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func refOf(op *models.Operation) Ref {
	return Ref{ID: op.ID, Method: strings.ToUpper(op.Method), Path: op.Path, OperationID: op.OperationID, Summary: op.Summary}
}

func ptr(r Ref) *Ref { return &r }

func findNew(news []*models.Operation, method, path string) *models.Operation {
	method = strings.ToUpper(strings.TrimSpace(method))
	for _, n := range news {
		if strings.ToUpper(n.Method) == method && n.Path == path {
			return n
		}
	}
	return nil
}

func lessRef(a, b Ref) bool {
	if a.Path != b.Path {
		return a.Path < b.Path
	}
	if a.Method != b.Method {
		return a.Method < b.Method
	}
	return a.ID < b.ID
}

// lessEntry orders entries by the path and method they end up with (the old
// ones for removed operations), then by the old ID.
func lessEntry(a, b Entry) bool {
	ra, rb := a.New, b.New
	if ra == nil {
		ra = a.Old
	}
	if rb == nil {
		rb = b.Old
	}
	if ra.Path != rb.Path {
		return ra.Path < rb.Path
	}
	if ra.Method != rb.Method {
		return ra.Method < rb.Method
	}
	oa, ob := "", ""
	if a.Old != nil {
		oa = a.Old.ID
	}
	if b.Old != nil {
		ob = b.Old.ID
	}
	return oa < ob
}

// normalizePath replaces every {name} segment with {}.
func normalizePath(path string) string {
	segs := strings.Split(path, "/")
	for i, s := range segs {
		if isParam(s) {
			segs[i] = "{}"
		}
	}
	return strings.Join(segs, "/")
}

func isParam(seg string) bool {
	return len(seg) > 2 && strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}")
}

// paramRenames maps old parameter names to new ones for paths that are
// equal once parameter names are ignored. It returns nil when nothing was
// renamed or the paths differ otherwise.
func paramRenames(oldPath, newPath string) map[string]string {
	if normalizePath(oldPath) != normalizePath(newPath) {
		return nil
	}
	olds, news := strings.Split(oldPath, "/"), strings.Split(newPath, "/")
	out := map[string]string{}
	for i := range olds {
		if isParam(olds[i]) && olds[i] != news[i] {
			out[strings.Trim(olds[i], "{}")] = strings.Trim(news[i], "{}")
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// changes lists the fields that differ between an old operation and a new
// one. For an orphan only the method and path are known.
func changes(c candidate, n *models.Operation) []string {
	var out []string
	if c.ref.Method != strings.ToUpper(n.Method) {
		out = append(out, ChangeMethod)
	}
	if c.ref.Path != n.Path {
		out = append(out, ChangePath)
	}
	o := c.op
	if o == nil {
		return out
	}
	if o.Summary != n.Summary {
		out = append(out, ChangeSummary)
	}
	if o.Description != n.Description {
		out = append(out, ChangeDescription)
	}
	if !sameSet(o.Tags, n.Tags) {
		out = append(out, ChangeTags)
	}
	if !sameSet(o.DeclaredPathParams, n.DeclaredPathParams) {
		out = append(out, ChangeDeclaredPathParams)
	}
	if !sameSet(o.DeclaredQueryParams, n.DeclaredQueryParams) {
		out = append(out, ChangeDeclaredQueryParams)
	}
	if !sameSet(o.DeclaredHeaderParams, n.DeclaredHeaderParams) {
		out = append(out, ChangeDeclaredHeaderParams)
	}
	if !sameSet(o.DeclaredBodyFields, n.DeclaredBodyFields) {
		out = append(out, ChangeDeclaredBodyFields)
	}
	if o.HasRequestBody != n.HasRequestBody {
		out = append(out, ChangeHasRequestBody)
	}
	if !sameExample(o.ExampleResponse, n.ExampleResponse) {
		out = append(out, ChangeExampleResponse)
	}
	return out
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	as, bs := slices.Clone(a), slices.Clone(b)
	sort.Strings(as)
	sort.Strings(bs)
	return slices.Equal(as, bs)
}

func sameExample(a, b *models.ExampleResponse) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.StatusCode != b.StatusCode || a.Body != b.Body || len(a.Headers) != len(b.Headers) {
		return false
	}
	for k, v := range a.Headers {
		if bv, ok := b.Headers[k]; !ok || bv != v {
			return false
		}
	}
	return true
}
