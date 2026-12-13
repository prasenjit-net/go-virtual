package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/prasenjit/go-virtual/internal/models"
)

// Backend persists config records. It is deliberately small: it stores and
// returns opaque JSON documents keyed by kind and ID, and enforces revisions.
// Querying, sorting, validation and cascades belong to the catalog, which
// loads everything into memory once and serves all reads from there.
//
// Implementations must be safe for concurrent use, but the catalog serialises
// Commit calls, so they need not be fast under contention.
type Backend interface {
	// Load returns every stored record, sorted by kind (in models.AllKinds
	// order) and then by ID. The returned records are owned by the caller.
	Load(ctx context.Context) ([]Record, error)

	// Commit applies the mutations as one unit. If any mutation is invalid
	// (ErrInvalidMutation) or its revision check fails (ErrConflict), none are
	// applied. Backends that cannot guarantee atomicity across records (see
	// Capabilities) still check every mutation before applying any.
	Commit(ctx context.Context, muts []Mutation) error

	// Watch blocks, calling fn for every change made by another process,
	// until ctx is cancelled. It returns ErrWatchUnsupported when the backend
	// has a single writer and so has nothing to watch.
	Watch(ctx context.Context, fn func(Change)) error

	// Capabilities describes what the backend guarantees.
	Capabilities() Capabilities

	// Close releases resources. Calls after Close return ErrClosed.
	Close() error
}

// Capabilities describes guarantees that differ between backends.
type Capabilities struct {
	// AtomicCommit is true when a Commit touching several records is applied
	// all-or-nothing even if the process crashes or a write fails midway.
	AtomicCommit bool
	// Persistent is true when records survive Close and a reopen.
	Persistent bool
	// ReadOnly is true when Commit always fails with ErrReadOnly.
	ReadOnly bool
}

// Record is one stored entity.
type Record struct {
	Kind models.Kind
	ID   string
	Rev  int64
	Data json.RawMessage // the entity as JSON
}

// Ref returns the record's key.
func (r Record) Ref() RecordRef { return RecordRef{Kind: r.Kind, ID: r.ID} }

// Clone returns a copy that shares no memory with r.
func (r Record) Clone() Record {
	r.Data = bytes.Clone(r.Data)
	return r
}

// RecordRef identifies a record.
type RecordRef struct {
	Kind models.Kind
	ID   string
}

func (r RecordRef) String() string { return string(r.Kind) + "/" + r.ID }

// Mutation is one change inside a Commit. Exactly one of Put and Delete is set.
//
// For a Put, ExpectRev is the revision currently stored: 0 means the record
// must not exist yet. Put.Rev must be ExpectRev+1. For a Delete, ExpectRev is
// the revision currently stored and must be at least 1.
type Mutation struct {
	Put       *Record
	Delete    *RecordRef
	ExpectRev int64
}

// PutMutation returns a mutation that stores rec, which must currently be at
// revision expectRev.
func PutMutation(rec Record, expectRev int64) Mutation {
	return Mutation{Put: &rec, ExpectRev: expectRev}
}

// DeleteMutation returns a mutation that deletes ref, which must currently be
// at revision expectRev.
func DeleteMutation(ref RecordRef, expectRev int64) Mutation {
	return Mutation{Delete: &ref, ExpectRev: expectRev}
}

// Ref returns the key of the record the mutation touches.
func (m Mutation) Ref() RecordRef {
	if m.Put != nil {
		return m.Put.Ref()
	}
	if m.Delete != nil {
		return *m.Delete
	}
	return RecordRef{}
}

// Change is a batch of changes observed by Watch.
type Change struct {
	Put    []Record
	Delete []RecordRef
}

var (
	// ErrConflict means a revision check failed: the record was changed or
	// deleted by someone else, or already exists.
	ErrConflict = errors.New("storage: revision conflict")
	// ErrInvalidMutation means a mutation is malformed.
	ErrInvalidMutation = errors.New("storage: invalid mutation")
	// ErrWatchUnsupported is returned by Watch on single-writer backends.
	ErrWatchUnsupported = errors.New("storage: watch not supported")
	// ErrReadOnly is returned by Commit on a read-only backend.
	ErrReadOnly = errors.New("storage: read-only")
	// ErrClosed is returned after Close.
	ErrClosed = errors.New("storage: closed")
)

// RevisionConflict is the ErrConflict raised by a failed revision check. It
// says which record failed and at which revision it is stored.
type RevisionConflict struct {
	Ref      RecordRef
	Expected int64 // the revision the writer expected; 0 for a create
	Found    int64 // the stored revision; -1 when the record does not exist
}

func (e *RevisionConflict) Error() string {
	switch {
	case e.Found < 0:
		return fmt.Sprintf("%v: %s does not exist (expected rev %d)", ErrConflict, e.Ref, e.Expected)
	case e.Expected == 0:
		return fmt.Sprintf("%v: %s already exists (rev %d)", ErrConflict, e.Ref, e.Found)
	default:
		return fmt.Sprintf("%v: %s is at rev %d, expected %d", ErrConflict, e.Ref, e.Found, e.Expected)
	}
}

// Unwrap makes errors.Is(err, ErrConflict) true.
func (e *RevisionConflict) Unwrap() error { return ErrConflict }

// ConflictError builds a *RevisionConflict. found is -1 when the record does
// not exist.
func ConflictError(ref RecordRef, expected, found int64) error {
	return &RevisionConflict{Ref: ref, Expected: expected, Found: found}
}

// ValidateMutations checks that a batch is well-formed: every mutation has
// exactly one action, a known kind, a usable ID, valid JSON and consistent
// revisions, and no record is touched twice. Backends call it before applying
// anything.
func ValidateMutations(muts []Mutation) error {
	seen := make(map[RecordRef]struct{}, len(muts))
	for i, m := range muts {
		if (m.Put == nil) == (m.Delete == nil) {
			return fmt.Errorf("%w: mutation %d must set exactly one of Put and Delete", ErrInvalidMutation, i)
		}
		ref := m.Ref()
		if !ref.Kind.Valid() {
			return fmt.Errorf("%w: mutation %d has unknown kind %q", ErrInvalidMutation, i, ref.Kind)
		}
		if err := ValidateID(ref.ID); err != nil {
			return fmt.Errorf("%w: mutation %d (%s): %v", ErrInvalidMutation, i, ref, err)
		}
		if _, dup := seen[ref]; dup {
			return fmt.Errorf("%w: %s appears more than once in one commit", ErrInvalidMutation, ref)
		}
		seen[ref] = struct{}{}
		if m.ExpectRev < 0 {
			return fmt.Errorf("%w: %s has negative ExpectRev", ErrInvalidMutation, ref)
		}
		if m.Put != nil {
			if m.Put.Rev != m.ExpectRev+1 {
				return fmt.Errorf("%w: %s rev must be %d, got %d", ErrInvalidMutation, ref, m.ExpectRev+1, m.Put.Rev)
			}
			if !json.Valid(m.Put.Data) {
				return fmt.Errorf("%w: %s data is not valid JSON", ErrInvalidMutation, ref)
			}
		} else if m.ExpectRev < 1 {
			return fmt.Errorf("%w: delete of %s needs the current rev", ErrInvalidMutation, ref)
		}
	}
	return nil
}

// MaxIDLength bounds record IDs so every backend can use them as keys and
// file names.
const MaxIDLength = 200

// ValidateID checks that id can be stored by every backend. IDs are opaque,
// but must be non-empty, bounded, valid UTF-8 and free of control characters.
// Backends that map IDs to file names escape everything else.
func ValidateID(id string) error {
	if id == "" {
		return errors.New("empty id")
	}
	if len(id) > MaxIDLength {
		return fmt.Errorf("id longer than %d bytes", MaxIDLength)
	}
	for _, r := range id {
		if r == 0xFFFD || r < 0x20 || r == 0x7F {
			return errors.New("id contains invalid or control characters")
		}
	}
	return nil
}

var kindOrder = func() map[models.Kind]int {
	m := make(map[models.Kind]int, len(models.AllKinds))
	for i, k := range models.AllKinds {
		m[k] = i
	}
	return m
}()

// SortRecords sorts records into Load order: by kind in models.AllKinds order,
// then by ID.
func SortRecords(recs []Record) {
	sort.Slice(recs, func(i, j int) bool {
		ki, kj := kindOrder[recs[i].Kind], kindOrder[recs[j].Kind]
		if ki != kj {
			return ki < kj
		}
		return recs[i].ID < recs[j].ID
	})
}
