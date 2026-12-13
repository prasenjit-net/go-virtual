package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/fsutil"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
	"github.com/prasenjit/go-virtual/internal/storage/storagetest"
)

func openFile(t *testing.T, dir string, opts storage.FileOptions) *storage.FileBackend {
	t.Helper()
	b, err := storage.OpenFileBackend(dir, opts)
	if err != nil {
		t.Fatalf("OpenFileBackend: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func TestFileBackendConformance(t *testing.T) {
	storagetest.RunBackend(t, func(t *testing.T) (storage.Backend, func() storage.Backend) {
		dir := t.TempDir()
		return openFile(t, dir, storage.FileOptions{}), func() storage.Backend {
			return openFile(t, dir, storage.FileOptions{})
		}
	})
}

var bg = context.Background()

func jsonRec(kind models.Kind, id string, rev int64, v map[string]any) storage.Record {
	v["id"] = id
	data, _ := json.Marshal(v)
	return storage.Record{Kind: kind, ID: id, Rev: rev, Data: data}
}

func mustCommit(t *testing.T, b storage.Backend, muts ...storage.Mutation) {
	t.Helper()
	if err := b.Commit(bg, muts); err != nil {
		t.Fatalf("Commit: %v", err)
	}
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func loadField(t *testing.T, b storage.Backend, kind models.Kind, id, field string) any {
	t.Helper()
	recs, err := b.Load(bg)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.Kind == kind && r.ID == id {
			var m map[string]any
			_ = json.Unmarshal(r.Data, &m)
			return m[field]
		}
	}
	t.Fatalf("%s/%s not loaded", kind, id)
	return nil
}

func TestFileLayoutIsReadable(t *testing.T) {
	dir := t.TempDir()
	b := openFile(t, dir, storage.FileOptions{})
	content := "openapi: 3.0.0\ninfo: {title: T, version: '1'}\npaths: {}\n"
	mustCommit(t, b, storage.PutMutation(jsonRec(models.KindSpec, "s1", 1, map[string]any{"name": "T", "content": content}), 0))

	if got := listDir(t, filepath.Join(dir, "spec")); strings.Join(got, ",") != "s1.json,s1.r1.openapi.yaml" {
		t.Fatalf("spec folder: %v", got)
	}
	side, _ := os.ReadFile(filepath.Join(dir, "spec", "s1.r1.openapi.yaml"))
	if string(side) != content {
		t.Fatalf("side file holds %q", side)
	}
	main, _ := os.ReadFile(filepath.Join(dir, "spec", "s1.json"))
	if strings.Contains(string(main), "openapi: 3.0.0") || !strings.Contains(string(main), `"name": "T"`) {
		t.Fatalf("record file should hold metadata only:\n%s", main)
	}
	meta, _ := os.ReadFile(filepath.Join(dir, "meta.json"))
	if !strings.Contains(string(meta), `"schemaVersion": 1`) {
		t.Fatalf("meta.json: %s", meta)
	}
}

// Review bug #2: clearing a body must not bring the old body back.
func TestClearedBodyStaysCleared(t *testing.T) {
	dir := t.TempDir()
	b := openFile(t, dir, storage.FileOptions{})
	mustCommit(t, b, storage.PutMutation(jsonRec(models.KindResponse, "r", 1, map[string]any{"body": `{"a":1}`}), 0))
	mustCommit(t, b, storage.PutMutation(jsonRec(models.KindResponse, "r", 2, map[string]any{"body": ""}), 1))
	if got := listDir(t, filepath.Join(dir, "response")); strings.Join(got, ",") != "r.json" {
		t.Fatalf("stale body file left: %v", got)
	}
	_ = b.Close()
	b2 := openFile(t, dir, storage.FileOptions{})
	if body := loadField(t, b2, models.KindResponse, "r", "body"); body != "" {
		t.Fatalf("body after reopen = %q", body)
	}
}

// Review bug #3: switching spec content from YAML to JSON must load the JSON.
func TestSpecFormatChange(t *testing.T) {
	dir := t.TempDir()
	b := openFile(t, dir, storage.FileOptions{})
	mustCommit(t, b, storage.PutMutation(jsonRec(models.KindSpec, "s", 1, map[string]any{"content": "openapi: 3.0.0"}), 0))
	jsonContent := `{"openapi":"3.0.0"}`
	mustCommit(t, b, storage.PutMutation(jsonRec(models.KindSpec, "s", 2, map[string]any{"content": jsonContent}), 1))
	if got := listDir(t, filepath.Join(dir, "spec")); strings.Join(got, ",") != "s.json,s.r2.openapi.json" {
		t.Fatalf("spec folder: %v", got)
	}
	_ = b.Close()
	b2 := openFile(t, dir, storage.FileOptions{})
	if c := loadField(t, b2, models.KindSpec, "s", "content"); c != jsonContent {
		t.Fatalf("content after reopen = %q", c)
	}
}

// A spec's previous content gets its own side file, and goes away when
// cleared.
func TestSpecPreviousContentSideFile(t *testing.T) {
	dir := t.TempDir()
	b := openFile(t, dir, storage.FileOptions{})
	mustCommit(t, b, storage.PutMutation(jsonRec(models.KindSpec, "s", 1, map[string]any{"content": "openapi: 3.0.1", "previousContent": `{"openapi":"3.0.0"}`}), 0))
	if got := listDir(t, filepath.Join(dir, "spec")); strings.Join(got, ",") != "s.json,s.r1.openapi.yaml,s.r1.previous.openapi.json" {
		t.Fatalf("spec folder: %v", got)
	}
	_ = b.Close()
	b = openFile(t, dir, storage.FileOptions{})
	if c, p := loadField(t, b, models.KindSpec, "s", "content"), loadField(t, b, models.KindSpec, "s", "previousContent"); c != "openapi: 3.0.1" || p != `{"openapi":"3.0.0"}` {
		t.Fatalf("after reopen: content %q, previous %q", c, p)
	}
	mustCommit(t, b, storage.PutMutation(jsonRec(models.KindSpec, "s", 2, map[string]any{"content": "openapi: 3.0.1"}), 1))
	if got := listDir(t, filepath.Join(dir, "spec")); strings.Join(got, ",") != "s.json,s.r2.openapi.yaml" {
		t.Fatalf("spec folder after clearing: %v", got)
	}
}

func TestDeleteRemovesSideFiles(t *testing.T) {
	dir := t.TempDir()
	b := openFile(t, dir, storage.FileOptions{})
	mustCommit(t, b, storage.PutMutation(jsonRec(models.KindScript, "sc", 1, map[string]any{"source": "def run(): pass"}), 0))
	mustCommit(t, b, storage.DeleteMutation(storage.RecordRef{Kind: models.KindScript, ID: "sc"}, 1))
	if got := listDir(t, filepath.Join(dir, "script")); len(got) != 0 {
		t.Fatalf("files left after delete: %v", got)
	}
}

func TestJournalCompletesInterruptedCommit(t *testing.T) {
	dir := t.TempDir()
	b := openFile(t, dir, storage.FileOptions{})
	a1 := jsonRec(models.KindTag, "a", 1, map[string]any{"v": 1})
	mustCommit(t, b, storage.PutMutation(a1, 0))
	_ = b.Close()

	// Simulate a crash after the journal was written but before any
	// mutation was applied.
	muts := []storage.Mutation{
		storage.PutMutation(jsonRec(models.KindTag, "a", 2, map[string]any{"v": 2}), 1),
		storage.PutMutation(jsonRec(models.KindResponse, "r", 1, map[string]any{"body": "hi"}), 0),
	}
	data, _ := json.Marshal(muts)
	if err := os.WriteFile(filepath.Join(dir, "journal.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	// A read-only open must refuse to serve half-applied data.
	if _, err := storage.OpenFileBackend(dir, storage.FileOptions{ReadOnly: true}); err == nil || !strings.Contains(err.Error(), "unfinished commit") {
		t.Fatalf("read-only open with journal: %v", err)
	}

	b2 := openFile(t, dir, storage.FileOptions{})
	if _, err := os.Stat(filepath.Join(dir, "journal.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("journal not removed after replay")
	}
	if v := loadField(t, b2, models.KindTag, "a", "v"); v != float64(2) {
		t.Fatalf("tag a v = %v", v)
	}
	if body := loadField(t, b2, models.KindResponse, "r", "body"); body != "hi" {
		t.Fatalf("response body = %v", body)
	}
	// Revisions reflect the replayed commit.
	stale := storage.PutMutation(jsonRec(models.KindTag, "a", 2, map[string]any{}), 1)
	if err := b2.Commit(bg, []storage.Mutation{stale}); !errors.Is(err, storage.ErrConflict) {
		t.Fatalf("stale write after replay: %v", err)
	}
}

func TestSecondWriterIsLockedOut(t *testing.T) {
	dir := t.TempDir()
	b := openFile(t, dir, storage.FileOptions{})
	if _, err := storage.OpenFileBackend(dir, storage.FileOptions{}); !errors.Is(err, fsutil.ErrLocked) {
		t.Fatalf("second open: %v", err)
	}
	// Read-only opens do not take the lock.
	ro, err := storage.OpenFileBackend(dir, storage.FileOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("read-only open next to a writer: %v", err)
	}
	_ = ro.Close()
	_ = b.Close()
	b2 := openFile(t, dir, storage.FileOptions{})
	_ = b2
}

func TestOldLayoutRefused(t *testing.T) {
	for _, marker := range []string{"specs", "responses", "tags.json"} {
		t.Run(marker, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, marker)
			if strings.HasSuffix(marker, ".json") {
				_ = os.WriteFile(p, []byte("[]"), 0o644)
			} else {
				_ = os.Mkdir(p, 0o755)
			}
			_, err := storage.OpenFileBackend(dir, storage.FileOptions{})
			if !errors.Is(err, storage.ErrOldLayout) || !strings.Contains(err.Error(), marker) {
				t.Fatalf("err = %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "meta.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("meta.json written next to old data")
			}
		})
	}
	// Runtime data next to the config is fine.
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "store.json"), []byte("{}"), 0o644)
	_ = os.Mkdir(filepath.Join(dir, "collections"), 0o755)
	_ = os.Mkdir(filepath.Join(dir, "archives"), 0o755)
	openFile(t, dir, storage.FileOptions{})
}

func TestUnknownSchemaVersionRefused(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "meta.json"), []byte(`{"schemaVersion": 99}`), 0o644)
	if _, err := storage.OpenFileBackend(dir, storage.FileOptions{}); err == nil || !strings.Contains(err.Error(), "schema version 99") {
		t.Fatalf("err = %v", err)
	}
}

func TestCorruptFilesAreReported(t *testing.T) {
	dir := t.TempDir()
	b := openFile(t, dir, storage.FileOptions{})
	mustCommit(t, b, storage.PutMutation(jsonRec(models.KindTag, "ok", 1, map[string]any{}), 0))
	_ = b.Close()
	_ = os.WriteFile(filepath.Join(dir, "tag", "broken.json"), []byte(`{"id": "broken", "rev":`), 0o644)
	// A record whose file name does not match its ID (for example copied by hand).
	_ = os.WriteFile(filepath.Join(dir, "tag", "renamed.json"), []byte(`{"id":"other","rev":1,"data":{}}`), 0o644)

	_, err := storage.OpenFileBackend(dir, storage.FileOptions{})
	if err == nil || !strings.Contains(err.Error(), "broken.json") || !strings.Contains(err.Error(), "renamed.json") {
		t.Fatalf("err = %v", err)
	}
}

func TestReadOnlyWritesNothing(t *testing.T) {
	dir := t.TempDir()
	w := openFile(t, dir, storage.FileOptions{})
	mustCommit(t, w, storage.PutMutation(jsonRec(models.KindTag, "t", 1, map[string]any{}), 0))
	_ = w.Close()
	_ = os.Remove(filepath.Join(dir, ".lock"))
	before := listDir(t, dir)

	ro := openFile(t, dir, storage.FileOptions{ReadOnly: true})
	if !ro.Capabilities().ReadOnly {
		t.Fatal("capabilities not read-only")
	}
	recs, err := ro.Load(bg)
	if err != nil || len(recs) != 1 {
		t.Fatalf("Load = %v, %v", recs, err)
	}
	err = ro.Commit(bg, []storage.Mutation{storage.PutMutation(jsonRec(models.KindTag, "x", 1, map[string]any{}), 0)})
	if !errors.Is(err, storage.ErrReadOnly) {
		t.Fatalf("Commit = %v", err)
	}
	if after := listDir(t, dir); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Fatalf("read-only open changed the folder: %v → %v", before, after)
	}

	// A missing folder opens as empty in read-only mode.
	empty := openFile(t, filepath.Join(dir, "does-not-exist"), storage.FileOptions{ReadOnly: true})
	if recs, _ := empty.Load(bg); len(recs) != 0 {
		t.Fatal("expected no records")
	}
}

func TestCleanupRemovesCrashLeftovers(t *testing.T) {
	dir := t.TempDir()
	b := openFile(t, dir, storage.FileOptions{})
	mustCommit(t, b, storage.PutMutation(jsonRec(models.KindResponse, "r", 1, map[string]any{"body": "x"}), 0))
	_ = b.Close()
	// A side file written for rev 2 whose record write never happened, and
	// a temporary file.
	_ = os.WriteFile(filepath.Join(dir, "response", "r.r2.body"), []byte("y"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "response", ".r.json.tmp-1"), []byte("{"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".meta.json.tmp-2"), []byte("{"), 0o644)

	b2 := openFile(t, dir, storage.FileOptions{})
	if got := listDir(t, filepath.Join(dir, "response")); strings.Join(got, ",") != "r.json,r.r1.body" {
		t.Fatalf("response folder after cleanup: %v", got)
	}
	for _, name := range listDir(t, dir) {
		if fsutil.IsTempFile(name) {
			t.Fatalf("temp file %s left in data folder", name)
		}
	}
	if body := loadField(t, b2, models.KindResponse, "r", "body"); body != "x" {
		t.Fatalf("body = %v", body)
	}
}

func TestFileNamesAreSafe(t *testing.T) {
	dir := t.TempDir()
	b := openFile(t, dir, storage.FileOptions{})
	long := strings.Repeat("É", 90) // 180 bytes, escapes to 540 characters
	ids := []string{"Beta", "beta", "../../etc/passwd", long}
	var muts []storage.Mutation
	for _, id := range ids {
		muts = append(muts, storage.PutMutation(jsonRec(models.KindTag, id, 1, map[string]any{}), 0))
	}
	mustCommit(t, b, muts...)
	names := listDir(t, filepath.Join(dir, "tag"))
	if len(names) != len(ids) {
		t.Fatalf("files %v for %d ids", names, len(ids))
	}
	for _, n := range names {
		if strings.ContainsAny(n, "/\\") || len(n) > 200 || strings.ToLower(n) != n && !strings.Contains(n, "%") {
			t.Errorf("unsafe file name %q", n)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "..", "etc")); err == nil {
		t.Fatal("path escaped the data folder")
	}
}
