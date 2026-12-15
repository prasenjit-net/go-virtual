package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/prasenjit/go-virtual/internal/fsutil"
	"github.com/prasenjit/go-virtual/internal/models"
)

// FileStateBackend keeps each state machine instance in its own file:
// <basePath>/states/<hash of machine ID>/<hash of scope and key>.json. The
// file holds the machine ID, scope and key, so the hashes are never read
// back. Hashes keep file names safe whatever the IDs and keys hold, also on
// case-insensitive file systems. Writes are atomic.
//
// Compare-and-set is guarded by a lock per machine in this process. The data
// folder is locked to one process, so that is enough.
type FileStateBackend struct {
	dir   string
	locks sync.Map // machine dir name → *sync.RWMutex
	now   func() time.Time
}

// NewFileStateBackend returns an instance store under basePath/states.
func NewFileStateBackend(basePath string) (*FileStateBackend, error) {
	dir := filepath.Join(basePath, "states")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &FileStateBackend{dir: dir, now: time.Now}, nil
}

// hashName hashes parts into a file name. Each part is prefixed with its
// length, so no two lists of parts hash the same input.
func hashName(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%d:%s", len(p), p) // a hash never fails to write
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// StateFilePath returns where the file backend keeps an instance, relative
// to the data folder and with forward slashes: states/<hash>/<hash>.json.
// Archives use the same paths, so an unzipped archive is a data folder.
func StateFilePath(machineID, scope, key string) string {
	return "states/" + hashName(machineID) + "/" + hashName(scope, key) + ".json"
}

func (f *FileStateBackend) machineDir(machineID string) string {
	return filepath.Join(f.dir, hashName(machineID))
}

func (f *FileStateBackend) path(machineID, scope, key string) string {
	return filepath.Join(f.machineDir(machineID), hashName(scope, key)+".json")
}

func (f *FileStateBackend) lock(machineID string) *sync.RWMutex {
	v, _ := f.locks.LoadOrStore(hashName(machineID), &sync.RWMutex{})
	return v.(*sync.RWMutex)
}

func readInstance(path string) (*models.StateInstance, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var inst models.StateInstance
	if err := json.Unmarshal(data, &inst); err != nil {
		return nil, fmt.Errorf("store: state instance %s: %w", filepath.Base(path), err)
	}
	return &inst, nil
}

// load returns the live instance at path, or nil.
func (f *FileStateBackend) load(path string) (*models.StateInstance, error) {
	inst, err := readInstance(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if expired(inst, f.now()) {
		return nil, nil
	}
	return inst, nil
}

func writeInstance(path string, inst *models.StateInstance) error {
	data, err := json.MarshalIndent(inst, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, data, 0o644)
}

func (f *FileStateBackend) Get(machineID, scope, key string) (*models.StateInstance, bool, error) {
	mu := f.lock(machineID)
	mu.RLock()
	defer mu.RUnlock()
	inst, err := f.load(f.path(machineID, scope, key))
	return inst, inst != nil, err
}

func (f *FileStateBackend) CompareAndSwap(inst *models.StateInstance, expected int64) error {
	if err := checkSwap(inst, expected); err != nil {
		return err
	}
	mu := f.lock(inst.MachineID)
	mu.Lock()
	defer mu.Unlock()
	path := f.path(inst.MachineID, inst.Scope, inst.Key)
	cur, err := f.load(path)
	if err != nil {
		return err
	}
	var version int64
	if cur != nil {
		version = cur.Version
	}
	if version != expected {
		return ErrVersionConflict
	}
	return writeInstance(path, inst)
}

func (f *FileStateBackend) Touch(machineID, scope, key string, expiresAt time.Time) error {
	mu := f.lock(machineID)
	mu.Lock()
	defer mu.Unlock()
	path := f.path(machineID, scope, key)
	inst, err := f.load(path)
	if err != nil || inst == nil {
		return err
	}
	inst.ExpiresAt = &expiresAt
	return writeInstance(path, inst)
}

func (f *FileStateBackend) Delete(machineID, scope, key string) error {
	mu := f.lock(machineID)
	mu.Lock()
	defer mu.Unlock()
	return fsutil.RemoveIfExists(f.path(machineID, scope, key))
}

// each calls fn for every instance file of the machine directory dir,
// expired ones included.
func each(dir string, fn func(path string, inst *models.StateInstance) error) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || fsutil.IsTempFile(e.Name()) || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		path := filepath.Join(dir, e.Name())
		inst, err := readInstance(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := fn(path, inst); err != nil {
			return err
		}
	}
	return nil
}

func (f *FileStateBackend) List(machineID string, filter StateFilter, cursor string, limit int) ([]*models.StateInstance, string, error) {
	mu := f.lock(machineID)
	mu.RLock()
	var all []*models.StateInstance
	err := each(f.machineDir(machineID), func(_ string, inst *models.StateInstance) error {
		all = append(all, inst)
		return nil
	})
	mu.RUnlock()
	if err != nil {
		return nil, "", err
	}
	return page(all, filter, cursor, limit, f.now())
}

func (f *FileStateBackend) CountByState(machineID, scope string) (map[string]int, error) {
	mu := f.lock(machineID)
	mu.RLock()
	defer mu.RUnlock()
	out := map[string]int{}
	now := f.now()
	err := each(f.machineDir(machineID), func(_ string, inst *models.StateInstance) error {
		if !expired(inst, now) && (scope == "" || inst.Scope == scope) {
			out[inst.State]++
		}
		return nil
	})
	return out, err
}

// removeWhere deletes, in every machine directory, the instances for which
// match holds, and returns how many it deleted.
func (f *FileStateBackend) removeWhere(match func(*models.StateInstance) bool) (int, error) {
	dirs, err := os.ReadDir(f.dir)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		v, _ := f.locks.LoadOrStore(d.Name(), &sync.RWMutex{})
		mu := v.(*sync.RWMutex)
		mu.Lock()
		err := each(filepath.Join(f.dir, d.Name()), func(path string, inst *models.StateInstance) error {
			if !match(inst) {
				return nil
			}
			n++
			return fsutil.RemoveIfExists(path)
		})
		mu.Unlock()
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func (f *FileStateBackend) DeleteScope(scope string) error {
	_, err := f.removeWhere(func(inst *models.StateInstance) bool { return inst.Scope == scope })
	return err
}

func (f *FileStateBackend) DeleteMachine(machineID string) error {
	mu := f.lock(machineID)
	mu.Lock()
	defer mu.Unlock()
	return os.RemoveAll(f.machineDir(machineID))
}

func (f *FileStateBackend) SweepExpired(now time.Time) (int, error) {
	return f.removeWhere(func(inst *models.StateInstance) bool { return expired(inst, now) })
}

var _ StateBackend = (*FileStateBackend)(nil)
