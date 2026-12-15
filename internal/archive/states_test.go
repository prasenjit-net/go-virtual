package archive_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/archive"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/store"
)

var sessionScope = models.SessionStateScope("sess-1")

// fillMachines stores a spec with two global machines and a session one.
func fillMachines(t *testing.T, cat *catalog.Catalog) {
	t.Helper()
	machine := func(id, visibility string) *models.StateMachine {
		return &models.StateMachine{ID: id, SpecID: "spec-sm", Name: id, Visibility: visibility, Enabled: true,
			InitialState: "open", States: []models.MachineState{{Name: "open"}, {Name: "closed", Final: true}},
			Transitions: []models.MachineTransition{{ID: "close", Event: "close", From: []string{"open"}, To: "closed"}}}
	}
	err := cat.Update(context.Background(), func(tx *catalog.Tx) error {
		for _, e := range []models.Entity{
			&models.Spec{ID: "spec-sm", Name: "Orders", BasePath: "/orders", Enabled: true,
				Content: catalogtest.SpecContent(&models.Operation{Method: "GET", Path: "/orders"})},
			machine("g1", models.StateMachineGlobal),
			machine("g2", models.StateMachineGlobal),
			machine("s1", models.StateMachineSession),
		} {
			if err := tx.Put(e); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("fill: %v", err)
	}
}

func instance(machineID, scope, key, state string) *models.StateInstance {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	return &models.StateInstance{MachineID: machineID, Scope: scope, Key: key, State: state,
		Attributes: map[string]any{"note": "n-" + key}, Version: 3, EventCount: 2, MachineRev: 1,
		History:   []models.StateHistoryEntry{{At: at, Event: "close", From: "open", To: state}},
		CreatedAt: at, UpdatedAt: at, StateSince: &at}
}

func putInstances(t *testing.T, sb store.StateBackend, insts ...*models.StateInstance) {
	t.Helper()
	for _, inst := range insts {
		if err := sb.CompareAndSwap(inst, 0); err != nil {
			t.Fatalf("put %s/%s/%s: %v", inst.MachineID, inst.Scope, inst.Key, err)
		}
	}
}

func zipNames(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = b
	}
	return out
}

func checkInstance(t *testing.T, sb store.StateBackend, want *models.StateInstance) {
	t.Helper()
	got, ok, err := sb.Get(want.MachineID, want.Scope, want.Key)
	if err != nil || !ok {
		t.Fatalf("instance %s/%s/%s: ok=%v err=%v", want.MachineID, want.Scope, want.Key, ok, err)
	}
	if got.State != want.State || got.Version != want.Version || got.Attributes["note"] != want.Attributes["note"] ||
		len(got.History) != 1 || got.StateSince == nil || !got.StateSince.Equal(*want.StateSince) {
		t.Errorf("instance %s = %+v, want %+v", want.Key, got, want)
	}
}

func checkMissing(t *testing.T, sb store.StateBackend, machineID, scope, key string) {
	t.Helper()
	if _, ok, err := sb.Get(machineID, scope, key); err != nil || ok {
		t.Errorf("instance %s/%s/%s: ok=%v err=%v, want missing", machineID, scope, key, ok, err)
	}
}

// Global instances and seeds go into states/ with checksums; session
// instances stay out. A wiping restore replaces every global instance and
// seed, and leaves sessions alone.
func TestArchiveGlobalInstances(t *testing.T) {
	src := catalogtest.NewCatalog(t)
	fillMachines(t, src)
	srcStates := store.NewMemoryStateBackend()
	a := instance("g1", models.StateScopeGlobal, "o-1", "closed")
	b := instance("g1", models.StateScopeGlobal, "o-2", "open")
	c := instance("g2", models.StateScopeGlobal, "o-1", "open")
	seed := instance("s1", models.StateScopeSeed, "o-1", "closed")
	putInstances(t, srcStates, a, b, c, seed, instance("s1", sessionScope, "o-1", "open"))

	data, manifest, err := archive.Build("states", src, archive.Data{Store: newTestStore(t), States: srcStates})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if manifest.Counts.StateInstances != 4 {
		t.Errorf("StateInstances = %d, want 4", manifest.Counts.StateInstances)
	}
	files := zipNames(t, data)
	for _, inst := range []*models.StateInstance{a, b, c, seed} {
		p := store.StateFilePath(inst.MachineID, inst.Scope, inst.Key)
		if _, ok := files[p]; !ok {
			t.Errorf("%s is not in the archive", p)
		}
		if manifest.Checksums[p] == "" {
			t.Errorf("%s has no checksum", p)
		}
	}
	if p := store.StateFilePath("s1", sessionScope, "o-1"); files[p] != nil {
		t.Errorf("the session instance %s was archived", p)
	}

	dst := catalogtest.NewCatalog(t)
	dstStates := store.NewMemoryStateBackend()
	putInstances(t, dstStates,
		instance("g1", models.StateScopeGlobal, "stale", "open"),
		instance("s1", models.StateScopeSeed, "stale-seed", "open"),
		instance("s1", sessionScope, "kept", "open"))
	result, err := archive.Apply(data, archive.RestoreOptions{WipeFirst: true}, dst, archive.Data{Store: newTestStore(t), States: dstStates})
	if err != nil {
		t.Fatalf("Apply: %v (%+v)", err, result)
	}
	if len(result.Errors) > 0 {
		t.Errorf("restore errors: %+v", result.Errors)
	}
	if result.Created["stateInstances"] != 4 {
		t.Errorf("Created[stateInstances] = %d, want 4", result.Created["stateInstances"])
	}
	for _, inst := range []*models.StateInstance{a, b, c, seed} {
		checkInstance(t, dstStates, inst)
	}
	checkMissing(t, dstStates, "g1", models.StateScopeGlobal, "stale")
	checkMissing(t, dstStates, "s1", models.StateScopeSeed, "stale-seed")
	if _, ok, _ := dstStates.Get("s1", sessionScope, "kept"); !ok {
		t.Error("a session instance was removed by the restore")
	}
}

// A merging restore replaces the instances of the machines the archive has
// instances for, and keeps the other machines' instances.
func TestArchiveMergeRestoreInstances(t *testing.T) {
	src := catalogtest.NewCatalog(t)
	fillMachines(t, src)
	srcStates := store.NewMemoryStateBackend()
	a := instance("g1", models.StateScopeGlobal, "o-1", "closed")
	putInstances(t, srcStates, a)
	data, _, err := archive.Build("merge", src, archive.Data{Store: newTestStore(t), States: srcStates})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	dst := catalogtest.NewCatalog(t)
	fillMachines(t, dst)
	dstStates := store.NewMemoryStateBackend()
	other := instance("g2", models.StateScopeGlobal, "o-9", "open")
	putInstances(t, dstStates, instance("g1", models.StateScopeGlobal, "stale", "open"), other)
	result, err := archive.Apply(data, archive.RestoreOptions{}, dst, archive.Data{Store: newTestStore(t), States: dstStates})
	if err != nil || len(result.Errors) > 0 {
		t.Fatalf("Apply: %v (%+v)", err, result)
	}
	checkInstance(t, dstStates, a)
	checkMissing(t, dstStates, "g1", models.StateScopeGlobal, "stale")
	checkInstance(t, dstStates, other)
}

// Without a state backend, archives hold no instances and restores touch none.
func TestArchiveWithoutStateBackend(t *testing.T) {
	src := catalogtest.NewCatalog(t)
	fillMachines(t, src)
	data, manifest, err := archive.BuildZIP("none", src, newTestStore(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Counts.StateInstances != 0 {
		t.Errorf("StateInstances = %d", manifest.Counts.StateInstances)
	}
	for name := range zipNames(t, data) {
		if strings.HasPrefix(name, "states/") {
			t.Errorf("unexpected %s", name)
		}
	}
}

// An unzipped archive is a data folder: the file state backend reads its
// instances.
func TestArchiveInstancesAreADataFolder(t *testing.T) {
	src := catalogtest.NewCatalog(t)
	fillMachines(t, src)
	srcStates := store.NewMemoryStateBackend()
	a := instance("g1", models.StateScopeGlobal, "o/1 with spaces", "closed")
	putInstances(t, srcStates, a)
	data, _, err := archive.Build("folder", src, archive.Data{Store: newTestStore(t), States: srcStates})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, b := range zipNames(t, data) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fb, err := store.NewFileStateBackend(dir)
	if err != nil {
		t.Fatal(err)
	}
	checkInstance(t, fb, a)
}

// The snapshot manager carries instances once it has the state backend.
func TestSnapshotManagerInstances(t *testing.T) {
	stor := catalogtest.NewStore(t)
	fillMachines(t, stor.Catalog())
	states := store.NewMemoryStateBackend()
	a := instance("g2", models.StateScopeGlobal, "o-1", "closed")
	putInstances(t, states, a)
	mgr := archive.NewSnapshotArchiveManager(stor.Catalog(), newTestStore(t), nil)
	mgr.SetStateBackend(states)
	data, meta, err := mgr.DownloadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if meta.Counts.StateInstances != 1 {
		t.Errorf("StateInstances = %d, want 1", meta.Counts.StateInstances)
	}

	dest := catalogtest.NewStore(t)
	destStates := store.NewMemoryStateBackend()
	mgr2 := archive.NewSnapshotArchiveManager(dest.Catalog(), newTestStore(t), nil)
	mgr2.SetStateBackend(destStates)
	if _, err := mgr2.RestoreSnapshot(data); err != nil {
		t.Fatal(err)
	}
	checkInstance(t, destStates, a)
}
