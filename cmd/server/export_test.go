//go:build !unit

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/prasenjit/go-virtual/internal/archive"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
	gvstore "github.com/prasenjit/go-virtual/internal/store"
)

// export reads a file data folder (while it is open elsewhere) and writes an
// archive that restores to the same records and global store.
func TestExportFileStorage(t *testing.T) {
	viper.Reset()
	defer viper.Reset()
	dir := t.TempDir()

	b, err := storage.OpenFileBackend(dir, storage.FileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	live := catalogtest.Open(t, b) // stays open: export must not need the lock
	spec := &models.Spec{ID: "s1", Name: "S", Content: catalogtest.SpecContent(&models.Operation{Method: "GET", Path: "/x"})}
	machine := &models.StateMachine{ID: "sm1", SpecID: "s1", Name: "orders", Visibility: models.StateMachineGlobal,
		Enabled: true, InitialState: "open", States: []models.MachineState{{Name: "open"}}}
	if err := live.Update(context.Background(), func(tx *catalog.Tx) error {
		if err := tx.Put(spec); err != nil {
			return err
		}
		return tx.Put(machine)
	}); err != nil {
		t.Fatal(err)
	}
	states, err := gvstore.NewFileStateBackend(dir)
	if err != nil {
		t.Fatal(err)
	}
	inst := &models.StateInstance{MachineID: "sm1", Scope: models.StateScopeGlobal, Key: "o-1", State: "open", Version: 2}
	if err := states.CompareAndSwap(inst, 0); err != nil {
		t.Fatal(err)
	}
	gs, err := gvstore.NewGlobalStore(filepath.Join(dir, "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := gs.Set("greeting", "hello"); err != nil {
		t.Fatal(err)
	}

	viper.Set("storage.type", config.StorageTypeFile)
	viper.Set("storage.path", dir)
	out := filepath.Join(t.TempDir(), "export.zip")
	exportOut, exportLabel = out, "test-export"
	defer func() { exportOut, exportLabel = "go-virtual-export.zip", "" }()

	var stdout bytes.Buffer
	exportCmd.SetOut(&stdout)
	if err := runExport(exportCmd, nil); err != nil {
		t.Fatalf("export: %v", err)
	}
	if !strings.Contains(stdout.String(), "1 specs") || !strings.Contains(stdout.String(), "1 state machine instances") {
		t.Errorf("output = %q", stdout.String())
	}

	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	to := catalogtest.NewCatalog(t)
	toStore, err := gvstore.NewGlobalStore(filepath.Join(t.TempDir(), "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	toStates := gvstore.NewMemoryStateBackend()
	if _, err := archive.Apply(data, archive.RestoreOptions{WipeFirst: true}, to, archive.Data{Store: toStore, States: toStates}); err != nil {
		t.Fatalf("restore export: %v", err)
	}
	if got, ok := to.View().Spec("s1"); !ok || got.Name != "S" {
		t.Fatalf("restored spec = %+v", got)
	}
	if v, ok := toStore.Get("greeting"); !ok || v != "hello" {
		t.Fatalf("restored store entry = %v", v)
	}
	if got, ok, err := toStates.Get("sm1", models.StateScopeGlobal, "o-1"); err != nil || !ok || got.Version != 2 {
		t.Fatalf("restored instance = %+v, %v, %v", got, ok, err)
	}
}

func TestExportRefusesMemoryStorage(t *testing.T) {
	viper.Reset()
	defer viper.Reset()
	viper.Set("storage.type", config.StorageTypeMemory)
	if err := runExport(exportCmd, nil); err == nil || !strings.Contains(err.Error(), "nothing stored") {
		t.Fatalf("err = %v", err)
	}
}
