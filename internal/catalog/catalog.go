// Package catalog holds go-virtual's configuration (specs, responses,
// scripts, bindings, mappings, validation rules, tags and AI scenarios) in
// memory and keeps it in step with a storage.Backend.
//
// Every read is served from an immutable in-memory snapshot, so the request
// path never touches the backend. Every write goes through Update, which
// validates it, applies cascade rules, commits it to the backend as one unit
// and only then publishes the new snapshot. All rules live here, so every
// backend behaves the same.
package catalog

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// Options configures Open.
type Options struct {
	// ReadOnly rejects every write with ErrReadOnly. Defaults are still
	// added in memory when missing. Implied by a read-only backend.
	ReadOnly bool
	// AllowInvalid skips stored records that fail validation instead of
	// failing Open. Skipped records are listed by Catalog.LoadProblems.
	AllowInvalid bool
}

// Catalog is the in-memory config store. It is safe for concurrent use.
type Catalog struct {
	backend  storage.Backend
	cache    *opCache
	readOnly bool
	problems []Problem
	skipped  map[ref]int64 // revisions of stored records skipped at load

	cur     atomic.Pointer[state]
	writeMu sync.Mutex // serialises Update, Restore and remote changes

	listenMu  sync.Mutex
	listeners map[int]func(ChangeSet)
	nextID    int
}

// ChangeSet describes one published change.
type ChangeSet struct {
	Refs   []storage.RecordRef
	Remote bool // true when the change came from another process via Watch
}

// Touches reports whether the change includes any of the given kinds.
func (c ChangeSet) Touches(kinds ...models.Kind) bool {
	for _, r := range c.Refs {
		for _, k := range kinds {
			if r.Kind == k {
				return true
			}
		}
	}
	return false
}

// Snapshot is a complete copy of the catalog's records, in Load order.
type Snapshot struct {
	Records []storage.Record
}

// Open loads every record from backend and returns a ready catalog. When the
// backend is empty it seeds the default tag and AI scenarios; the default tag
// is also re-added if missing. If another instance sharing the backend seeds
// them at the same moment, Open loads again and uses theirs.
func Open(ctx context.Context, backend storage.Backend, opts Options) (*Catalog, error) {
	const attempts = 5
	for i := 1; ; i++ {
		c, err := openOnce(ctx, backend, opts)
		if err == nil || !errors.Is(err, ErrConflict) || i == attempts {
			return c, err
		}
	}
}

func openOnce(ctx context.Context, backend storage.Backend, opts Options) (*Catalog, error) {
	c := &Catalog{
		backend:   backend,
		cache:     newOpCache(),
		readOnly:  opts.ReadOnly || backend.Capabilities().ReadOnly,
		listeners: map[int]func(ChangeSet){},
		skipped:   map[ref]int64{},
	}
	recs, err := backend.Load(ctx)
	if err != nil {
		return nil, fmt.Errorf("catalog: load: %w", err)
	}
	st := newState(c.cache)
	for _, kind := range models.AllKinds {
		for _, rec := range recs {
			if rec.Kind != kind {
				continue
			}
			if err := loadRecord(st, rec); err != nil {
				c.problems = append(c.problems, Problem{Ref: rec.Ref(), Error: err.Error()})
				c.skipped[ref{rec.Kind, rec.ID}] = rec.Rev
			}
		}
	}
	if len(c.problems) > 0 && !opts.AllowInvalid {
		return nil, &LoadError{Problems: c.problems}
	}
	st.index()
	c.cur.Store(st)
	c.cache.retain(st.opKeys)

	if err := c.ensureDefaults(ctx, len(recs) == 0); err != nil {
		return nil, err
	}
	return c, nil
}

func loadRecord(st *state, rec storage.Record) error {
	e, err := decode(rec)
	if err != nil {
		return err
	}
	if err := prepare(st, e); err != nil {
		return err
	}
	e.SetRevision(rec.Rev)
	st.set(e)
	return nil
}

func (c *Catalog) ensureDefaults(ctx context.Context, empty bool) error {
	cur := c.cur.Load()
	var missing []models.Entity
	if cur.tag(models.DefaultTagName) == nil {
		now := time.Now()
		missing = append(missing, &models.Tag{Name: models.DefaultTagName, CreatedAt: now, UpdatedAt: now})
	}
	if empty {
		for _, a := range models.DefaultAIScenarios() {
			a := a
			missing = append(missing, &a)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if c.readOnly {
		// Keep defaults in memory only; the backend is never written.
		st := cur.clone()
		for _, e := range missing {
			if err := prepare(st, e); err != nil {
				return err
			}
			st.set(e)
		}
		st.index()
		c.cur.Store(st)
		return nil
	}
	return c.Update(ctx, func(tx *Tx) error {
		for _, e := range missing {
			if err := tx.Insert(e); err != nil {
				return err
			}
		}
		return nil
	})
}

// View returns a consistent read-only snapshot of the catalog. It is cheap;
// take one per request and use it throughout.
func (c *Catalog) View() Reader {
	return reader{s: c.cur.Load()}
}

// CopyView is View for a caller that changes what it reads: every value it
// returns is a private copy. View's values are shared and must not be
// changed.
func (c *Catalog) CopyView() Reader {
	return reader{s: c.cur.Load(), copies: true}
}

// LoadProblems lists stored records that Open skipped because
// Options.AllowInvalid was set.
func (c *Catalog) LoadProblems() []Problem {
	return append([]Problem(nil), c.problems...)
}

// ReadOnly reports whether the catalog rejects writes.
func (c *Catalog) ReadOnly() bool { return c.readOnly }

// Capabilities reports the backend's guarantees.
func (c *Catalog) Capabilities() storage.Capabilities { return c.backend.Capabilities() }

// Update runs fn in a transaction. If fn returns an error, or any write is
// invalid, or the backend commit fails, nothing changes. Otherwise the
// changes are committed to the backend as one unit, published to readers,
// and announced to change listeners.
//
// fn must not call Update, and must not keep the Tx after returning.
func (c *Catalog) Update(ctx context.Context, fn func(tx *Tx) error) error {
	if c.readOnly {
		return ErrReadOnly
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	tx := newTx(c.cur.Load(), c.skipped)
	err := fn(tx)
	tx.done = true
	if err != nil {
		return err
	}
	return c.commit(ctx, tx)
}

func (c *Catalog) commit(ctx context.Context, tx *Tx) error {
	muts, err := tx.mutations()
	if err != nil {
		return err
	}
	if len(muts) == 0 {
		return nil
	}
	if err := c.backend.Commit(ctx, muts); err != nil {
		return err
	}
	next := tx.s
	next.index()
	c.cur.Store(next)
	c.cache.retain(next.opKeys)
	for r := range tx.touched {
		delete(c.skipped, r)
	}
	c.notify(ChangeSet{Refs: tx.changedRefs()})
	return nil
}

// Snapshot returns every record in the catalog.
func (c *Catalog) Snapshot() (*Snapshot, error) {
	recs, err := c.cur.Load().records()
	if err != nil {
		return nil, err
	}
	return &Snapshot{Records: recs}, nil
}

// Restore applies a snapshot. With replace set, the catalog afterwards holds
// exactly the snapshot's records (plus the default tag if the snapshot lacks
// it); otherwise snapshot records are added or overwrite existing ones and
// everything else is kept. Every record is validated against the resulting
// catalog first: if any is invalid, a *RestoreError is returned and nothing
// changes. Revisions inside the snapshot are ignored.
//
// AI scenario names are unique, so when merging, a snapshot scenario replaces
// a local scenario with the same name and a different ID (for example the
// default scenarios, which every instance seeds with its own IDs).
func (c *Catalog) Restore(ctx context.Context, snap *Snapshot, replace bool) error {
	if c.readOnly {
		return ErrReadOnly
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	base := c.cur.Load()
	tx := newTx(base, c.skipped)
	var problems []Problem
	if replace {
		tx.s = newState(c.cache)
		tx.reader = reader{s: tx.s, copies: true}
		for _, kind := range models.AllKinds {
			for id := range base.entities[kind] {
				tx.touched[ref{kind, id}] = struct{}{}
			}
		}
		for r := range c.skipped {
			tx.touched[r] = struct{}{}
		}
		// Responses default to the default tag, so it must exist before
		// they are restored.
		if !snapshotHas(snap, models.KindTag, models.DefaultTagName) {
			now := time.Now()
			if err := tx.Put(&models.Tag{Name: models.DefaultTagName, CreatedAt: now, UpdatedAt: now}); err != nil {
				problems = append(problems, Problem{Ref: storage.RecordRef{Kind: models.KindTag, ID: models.DefaultTagName}, Error: err.Error()})
			}
		}
	}

	for _, kind := range models.AllKinds {
		for _, rec := range snap.Records {
			if rec.Kind != kind {
				continue
			}
			e, err := decode(rec)
			if err == nil && !replace {
				err = tx.replaceSameNamedScenario(e)
			}
			if err == nil {
				e.SetRevision(0)
				err = tx.Put(e)
			}
			if err != nil {
				problems = append(problems, Problem{Ref: rec.Ref(), Error: err.Error()})
			}
		}
	}
	tx.done = true
	if len(problems) > 0 {
		return &RestoreError{Problems: problems}
	}
	return c.commit(ctx, tx)
}

// OnChange registers fn to be called after every published change, in commit
// order. fn runs while writes are blocked: it may read through View but must
// not call Update or Restore. The returned function unregisters it.
func (c *Catalog) OnChange(fn func(ChangeSet)) (cancel func()) {
	c.listenMu.Lock()
	defer c.listenMu.Unlock()
	id := c.nextID
	c.nextID++
	c.listeners[id] = fn
	return func() {
		c.listenMu.Lock()
		defer c.listenMu.Unlock()
		delete(c.listeners, id)
	}
}

func (c *Catalog) notify(cs ChangeSet) {
	if len(cs.Refs) == 0 {
		return
	}
	// Listeners run in the order they were registered, so one registered
	// early (the proxy engine rebuilding its routes) has finished before a
	// later one (a caller waiting for the change) sees it.
	c.listenMu.Lock()
	ids := make([]int, 0, len(c.listeners))
	for id := range c.listeners {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	fns := make([]func(ChangeSet), 0, len(ids))
	for _, id := range ids {
		fns = append(fns, c.listeners[id])
	}
	c.listenMu.Unlock()
	for _, fn := range fns {
		fn(cs)
	}
}

// Run applies changes made by other processes until ctx is cancelled. It
// returns nil at once when the backend has a single writer.
func (c *Catalog) Run(ctx context.Context) error {
	err := c.backend.Watch(ctx, c.applyRemote)
	if errors.Is(err, storage.ErrWatchUnsupported) || errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// applyRemote publishes changes committed by another process. They were
// validated by their writer, so they are applied as they are; records this
// process already has at the same revision (including echoes of its own
// commits) are skipped.
func (c *Catalog) applyRemote(ch storage.Change) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	base := c.cur.Load()
	next := base.clone()
	var changed []storage.RecordRef
	for _, rec := range ch.Put {
		// Equal revisions are echoes of what this process already has,
		// usually its own commits. A lower revision is still applied: the
		// record was deleted and re-created elsewhere.
		if cur := base.get(rec.Kind, rec.ID); cur != nil && cur.Revision() == rec.Rev {
			continue
		}
		e, err := decode(rec)
		if err != nil {
			continue
		}
		next.set(e)
		changed = append(changed, rec.Ref())
	}
	for _, r := range ch.Delete {
		if base.get(r.Kind, r.ID) == nil {
			continue
		}
		next.remove(r.Kind, r.ID)
		changed = append(changed, r)
	}
	if len(changed) == 0 {
		return
	}
	next.index()
	c.cur.Store(next)
	c.cache.retain(next.opKeys)
	c.notify(ChangeSet{Refs: changed, Remote: true})
}

func snapshotHas(snap *Snapshot, kind models.Kind, id string) bool {
	for _, r := range snap.Records {
		if r.Kind == kind && r.ID == id {
			return true
		}
	}
	return false
}

// Close closes the backend.
func (c *Catalog) Close() error { return c.backend.Close() }
