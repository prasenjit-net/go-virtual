package storage

import (
	"context"
	"sync"
)

// MemoryBackend keeps records in process memory. Nothing survives a restart.
// It is used for storage.type "memory" and in tests.
type MemoryBackend struct {
	mu      sync.Mutex
	records map[RecordRef]Record
	closed  bool
}

// NewMemoryBackend returns an empty in-memory backend.
func NewMemoryBackend() *MemoryBackend {
	return &MemoryBackend{records: make(map[RecordRef]Record)}
}

var _ Backend = (*MemoryBackend)(nil)

func (m *MemoryBackend) Load(ctx context.Context) ([]Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrClosed
	}
	out := make([]Record, 0, len(m.records))
	for _, r := range m.records {
		out = append(out, r.Clone())
	}
	SortRecords(out)
	return out, nil
}

func (m *MemoryBackend) Commit(ctx context.Context, muts []Mutation) error {
	if err := ValidateMutations(muts); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	if err := checkRevisions(muts, func(ref RecordRef) (int64, bool) {
		r, ok := m.records[ref]
		return r.Rev, ok
	}); err != nil {
		return err
	}
	for _, mu := range muts {
		if mu.Put != nil {
			m.records[mu.Put.Ref()] = mu.Put.Clone()
		} else {
			delete(m.records, *mu.Delete)
		}
	}
	return nil
}

func (m *MemoryBackend) Watch(ctx context.Context, fn func(Change)) error {
	return ErrWatchUnsupported
}

func (m *MemoryBackend) Capabilities() Capabilities {
	return Capabilities{AtomicCommit: true}
}

func (m *MemoryBackend) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

// checkRevisions verifies every mutation's ExpectRev against the stored
// revisions reported by current. It is shared by backends that keep revisions
// in memory. ValidateMutations guarantees each record appears once, so the
// checks are independent of each other.
func checkRevisions(muts []Mutation, current func(RecordRef) (rev int64, exists bool)) error {
	for _, mu := range muts {
		ref := mu.Ref()
		rev, exists := current(ref)
		found := rev
		if !exists {
			found = -1
		}
		switch {
		case mu.ExpectRev == 0 && exists:
			return ConflictError(ref, 0, found)
		case mu.ExpectRev > 0 && (!exists || rev != mu.ExpectRev):
			return ConflictError(ref, mu.ExpectRev, found)
		}
	}
	return nil
}
