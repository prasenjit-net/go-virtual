package store

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
)

// ErrVersionConflict means a state instance was changed, created or deleted
// since it was read: the version given to CompareAndSwap is not the stored
// one.
var ErrVersionConflict = errors.New("store: state instance version conflict")

// ErrBadCursor means a List cursor was not made by List.
var ErrBadCursor = errors.New("store: invalid cursor")

// List page sizes.
const (
	DefaultStateListLimit = 50
	MaxStateListLimit     = 500
)

// StateFilter narrows List. Empty fields match everything.
type StateFilter struct {
	Scope     string
	State     string
	KeyPrefix string
}

// StateBackend persists state machine instances. An instance is identified
// by machine, scope and key. Every method treats an instance whose ExpiresAt
// has passed as missing.
//
// Instances are runtime data, like the global store: they change on every
// event and are not part of the catalog.
type StateBackend interface {
	// Get returns a copy of an instance.
	Get(machineID, scope, key string) (*models.StateInstance, bool, error)
	// CompareAndSwap stores inst when the stored version is expected, with 0
	// meaning that the instance must not exist. Otherwise it returns
	// ErrVersionConflict and stores nothing. inst.Version must be greater
	// than expected.
	CompareAndSwap(inst *models.StateInstance, expected int64) error
	// Touch moves the expiry of a live instance, without a new version.
	Touch(machineID, scope, key string, expiresAt time.Time) error
	// Delete removes an instance; a missing one is not an error.
	Delete(machineID, scope, key string) error
	// List returns a page of a machine's instances, ordered by key then
	// scope, and the cursor of the next page ("" after the last one).
	List(machineID string, filter StateFilter, cursor string, limit int) ([]*models.StateInstance, string, error)
	// CountByState counts a machine's instances in each state; scope ""
	// counts every scope.
	CountByState(machineID, scope string) (map[string]int, error)
	// DeleteScope removes every instance of a scope, as when a session ends.
	DeleteScope(scope string) error
	// DeleteMachine removes every instance of a machine.
	DeleteMachine(machineID string) error
	// SweepExpired removes instances that expired before now and returns how
	// many it removed.
	SweepExpired(now time.Time) (int, error)
}

// checkSwap checks CompareAndSwap's arguments.
func checkSwap(inst *models.StateInstance, expected int64) error {
	if inst == nil || inst.MachineID == "" || inst.Scope == "" || inst.Key == "" {
		return errors.New("store: a state instance needs a machine, a scope and a key")
	}
	if inst.Version <= expected {
		return errors.New("store: a state instance's new version must be greater than the expected one")
	}
	return nil
}

func expired(inst *models.StateInstance, now time.Time) bool {
	return inst.ExpiresAt != nil && !inst.ExpiresAt.After(now)
}

func clampLimit(limit int) int {
	switch {
	case limit <= 0:
		return DefaultStateListLimit
	case limit > MaxStateListLimit:
		return MaxStateListLimit
	}
	return limit
}

// stateCursor is the position after which a List page starts.
type stateCursor struct {
	Key   string `json:"k"`
	Scope string `json:"s"`
}

func encodeCursor(inst *models.StateInstance) string {
	b, _ := json.Marshal(stateCursor{Key: inst.Key, Scope: inst.Scope})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (*stateCursor, error) {
	if s == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrBadCursor
	}
	var c stateCursor
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, ErrBadCursor
	}
	return &c, nil
}

// after reports whether inst comes after the cursor in List order.
func (c *stateCursor) after(inst *models.StateInstance) bool {
	if c == nil {
		return true
	}
	if inst.Key != c.Key {
		return inst.Key > c.Key
	}
	return inst.Scope > c.Scope
}

func (f StateFilter) match(inst *models.StateInstance) bool {
	return (f.Scope == "" || inst.Scope == f.Scope) &&
		(f.State == "" || inst.State == f.State) &&
		strings.HasPrefix(inst.Key, f.KeyPrefix)
}

// page sorts the matching instances and cuts a page after the cursor. The
// backends without queries use it.
func page(all []*models.StateInstance, filter StateFilter, cursor string, limit int, now time.Time) ([]*models.StateInstance, string, error) {
	cur, err := decodeCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	limit = clampLimit(limit)
	var out []*models.StateInstance
	for _, inst := range all {
		if !expired(inst, now) && filter.match(inst) && cur.after(inst) {
			out = append(out, inst)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Key != out[j].Key {
			return out[i].Key < out[j].Key
		}
		return out[i].Scope < out[j].Scope
	})
	if len(out) <= limit {
		return out, "", nil
	}
	out = out[:limit]
	return out, encodeCursor(out[limit-1]), nil
}
