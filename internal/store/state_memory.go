package store

import (
	"sync"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
)

type stateID struct{ machine, scope, key string }

// MemoryStateBackend keeps state machine instances in a map. Nothing
// persists.
type MemoryStateBackend struct {
	mu   sync.RWMutex
	data map[stateID]*models.StateInstance
	now  func() time.Time
}

// NewMemoryStateBackend returns an empty in-memory instance store.
func NewMemoryStateBackend() *MemoryStateBackend {
	return &MemoryStateBackend{data: map[stateID]*models.StateInstance{}, now: time.Now}
}

// live returns the stored instance unless it has expired.
func (m *MemoryStateBackend) live(id stateID) *models.StateInstance {
	inst := m.data[id]
	if inst == nil || expired(inst, m.now()) {
		return nil
	}
	return inst
}

func (m *MemoryStateBackend) Get(machineID, scope, key string) (*models.StateInstance, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst := m.live(stateID{machineID, scope, key})
	return inst.Clone(), inst != nil, nil
}

func (m *MemoryStateBackend) CompareAndSwap(inst *models.StateInstance, expected int64) error {
	if err := checkSwap(inst, expected); err != nil {
		return err
	}
	id := stateID{inst.MachineID, inst.Scope, inst.Key}
	m.mu.Lock()
	defer m.mu.Unlock()
	var version int64
	if cur := m.live(id); cur != nil {
		version = cur.Version
	}
	if version != expected {
		return ErrVersionConflict
	}
	m.data[id] = inst.Clone()
	return nil
}

func (m *MemoryStateBackend) Touch(machineID, scope, key string, expiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst := m.live(stateID{machineID, scope, key}); inst != nil {
		t := expiresAt
		inst.ExpiresAt = &t
	}
	return nil
}

func (m *MemoryStateBackend) Delete(machineID, scope, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, stateID{machineID, scope, key})
	return nil
}

func (m *MemoryStateBackend) List(machineID string, filter StateFilter, cursor string, limit int) ([]*models.StateInstance, string, error) {
	m.mu.RLock()
	var all []*models.StateInstance
	for id, inst := range m.data {
		if id.machine == machineID {
			all = append(all, inst.Clone())
		}
	}
	m.mu.RUnlock()
	return page(all, filter, cursor, limit, m.now())
}

func (m *MemoryStateBackend) CountByState(machineID, scope string) (map[string]int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]int{}
	for id := range m.data {
		if id.machine == machineID && (scope == "" || id.scope == scope) {
			if inst := m.live(id); inst != nil {
				out[inst.State]++
			}
		}
	}
	return out, nil
}

func (m *MemoryStateBackend) DeleteScope(scope string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.data {
		if id.scope == scope {
			delete(m.data, id)
		}
	}
	return nil
}

func (m *MemoryStateBackend) DeleteMachine(machineID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.data {
		if id.machine == machineID {
			delete(m.data, id)
		}
	}
	return nil
}

func (m *MemoryStateBackend) SweepExpired(now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for id, inst := range m.data {
		if expired(inst, now) {
			delete(m.data, id)
			n++
		}
	}
	return n, nil
}

var _ StateBackend = (*MemoryStateBackend)(nil)
