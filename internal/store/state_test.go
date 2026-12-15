package store_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/store"
	"github.com/prasenjit/go-virtual/internal/store/statetest"
)

func TestMemoryStateBackend(t *testing.T) {
	statetest.Run(t, func(t *testing.T) store.StateBackend { return store.NewMemoryStateBackend() })
}

func TestFileStateBackend(t *testing.T) {
	statetest.Run(t, func(t *testing.T) store.StateBackend {
		b, err := store.NewFileStateBackend(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return b
	})
}

// File names are hashes: safe whatever the machine ID, scope and key hold.
func TestFileStateBackendNames(t *testing.T) {
	dir := t.TempDir()
	b, err := store.NewFileStateBackend(dir)
	if err != nil {
		t.Fatal(err)
	}
	inst := statetestInstance("../m", "session:../../x", "../../etc/passwd")
	if err := b.CompareAndSwap(inst, 0); err != nil {
		t.Fatal(err)
	}
	var files []string
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, path)
			files = append(files, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || !strings.HasPrefix(files[0], "states"+string(filepath.Separator)) || strings.Contains(files[0], "..") {
		t.Fatalf("files = %v", files)
	}
	// A second backend on the same folder reads it back.
	b2, _ := store.NewFileStateBackend(dir)
	if got, ok, err := b2.Get("../m", "session:../../x", "../../etc/passwd"); err != nil || !ok || got.Key != inst.Key {
		t.Fatalf("reopened: %+v %v %v", got, ok, err)
	}
}

func statetestInstance(machine, scope, key string) *models.StateInstance {
	return &models.StateInstance{MachineID: machine, Scope: scope, Key: key, State: "a", Version: 1}
}
