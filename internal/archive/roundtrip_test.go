package archive_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/archive"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// fillEveryKind stores at least one record of every kind.
func fillEveryKind(t *testing.T, cat *catalog.Catalog) {
	t.Helper()
	itemsOp := &models.Operation{Method: "GET", Path: "/items"}
	spec := &models.Spec{ID: "spec-1", Name: "Items", BasePath: "/items-api", Enabled: true,
		Content: catalogtest.SpecContent(itemsOp), EnabledTags: []string{"slow"}}
	opID := catalogtest.OpID("spec-1", "GET", "/items")
	err := cat.Update(context.Background(), func(tx *catalog.Tx) error {
		for _, e := range []models.Entity{
			&models.Tag{Name: "slow", Description: "slow responses"},
			spec,
			&models.OperationSettings{ID: opID, SpecID: "spec-1", SignatureConfig: &models.SignatureConfig{QueryParams: []string{"q"}}},
			&models.ResponseConfig{ID: "resp-1", OperationID: opID, Name: "ok", StatusCode: 200, Body: `{"items":[]}`, Tag: "slow", Enabled: true},
			&models.Script{ID: "script-1", Name: "s", Source: "def run(req):\n    return {}\n", Enabled: true},
			&models.ScriptBinding{ID: "b-spec", SpecID: "spec-1", ScriptID: "script-1", OutputKey: "a", Enabled: true},
			&models.ScriptBinding{ID: "b-op", OperationID: opID, ScriptID: "script-1", OutputKey: "b", Enabled: true},
			&models.ScriptBinding{ID: "b-resp", ResponseConfigID: "resp-1", ScriptID: "script-1", OutputKey: "c", Enabled: true},
			&models.CollectionMapping{ID: "m-1", OperationID: opID, Name: "m", CollectionName: "items", Operation: models.ColOpFindMany, OutputKey: "items", Enabled: true},
			&models.ValidationRule{ID: "v-1", SpecID: "spec-1", Name: "auth", Enabled: true},
			&models.AIScenario{ID: "ai-1", Name: "slow-success", ResponseKind: models.AIScenarioKindSuccess, Enabled: true},
			&models.StateMachine{ID: "sm-1", SpecID: "spec-1", Name: "orders", Enabled: true, InitialState: "open",
				States: []models.MachineState{{Name: "open", Layout: &models.NodeLayout{X: 10, Y: 20}}, {Name: "closed", Final: true}},
				Attributes: []models.MachineAttribute{
					{Name: "count", Type: models.AttrNumber, Default: 1.5},
					{Name: "note", Type: models.AttrString},
				},
				Transitions: []models.MachineTransition{{ID: "close", Event: "close", From: []string{"open"}, To: "closed",
					Guard: &models.ConditionNode{Condition: &models.Condition{Source: "event", Key: "ok", Operator: "eq", Value: "yes"}},
					Store: []models.StoreRule{{Op: models.StoreIncrement, Attribute: "count", From: models.StoreFromLiteral, Value: 2.0}}}}},
			&models.StateMachineBinding{ID: "smb-1", OperationID: opID, MachineID: "sm-1", OutputKey: "order", Enabled: true,
				Mode:        models.BindingModeEvent,
				Event:       &models.FieldMappingRule{SourceType: "literal", SourceKey: "close"},
				InstanceKey: models.FieldMappingRule{SourceType: "query", SourceKey: "id"},
				Attributes:  []models.FieldMappingRule{{TargetField: "ok", SourceType: "body", SourceKey: "ok"}}},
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

// contents returns a catalog's records by ref, without revisions.
func contents(t *testing.T, cat *catalog.Catalog) map[storage.RecordRef]any {
	t.Helper()
	snap, err := cat.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	out := map[storage.RecordRef]any{}
	for _, r := range snap.Records {
		var v map[string]any
		if err := json.Unmarshal(r.Data, &v); err != nil {
			t.Fatal(err)
		}
		delete(v, "rev")
		out[r.Ref()] = v
	}
	return out
}

func checkSame(t *testing.T, want, got *catalog.Catalog) {
	t.Helper()
	w, g := contents(t, want), contents(t, got)
	for ref, wv := range w {
		if gv, ok := g[ref]; !ok {
			t.Errorf("%s is missing after restore", ref)
		} else if !reflect.DeepEqual(wv, gv) {
			t.Errorf("%s differs after restore:\nwant %v\ngot  %v", ref, wv, gv)
		}
	}
	for ref := range g {
		if _, ok := w[ref]; !ok {
			t.Errorf("%s appeared after restore", ref)
		}
	}
}

func roundTrip(t *testing.T, src, dst storage.Backend) {
	t.Helper()
	from := catalogtest.Open(t, src)
	fillEveryKind(t, from)
	kinds := map[models.Kind]bool{}
	for ref := range contents(t, from) {
		kinds[ref.Kind] = true
	}
	for _, k := range models.AllKinds {
		if !kinds[k] {
			t.Fatalf("the fixture has no %s", k)
		}
	}

	zipBytes, manifest, err := archive.BuildZIP("rt", from, newTestStore(t), nil)
	if err != nil {
		t.Fatalf("BuildZIP: %v", err)
	}
	if manifest.Counts.Records[models.KindScriptBinding] != 3 || manifest.Counts.Specs != 1 {
		t.Errorf("manifest counts = %+v", manifest.Counts)
	}

	to := catalogtest.Open(t, dst)
	result, err := archive.ApplyZIP(zipBytes, archive.RestoreOptions{WipeFirst: true}, to, newTestStore(t), nil)
	if err != nil {
		t.Fatalf("ApplyZIP: %v (%+v)", err, result)
	}
	checkSame(t, from, to)
}

func TestRoundTripEveryKind_Memory(t *testing.T) {
	roundTrip(t, storage.NewMemoryBackend(), storage.NewMemoryBackend())
}

func TestRoundTripEveryKind_File(t *testing.T) {
	open := func() storage.Backend {
		b, err := storage.OpenFileBackend(t.TempDir(), storage.FileOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	roundTrip(t, open(), open())
}

// An archive is a data folder: unzipped, the file backend serves it as is.
func TestArchiveUnzipsToADataFolder(t *testing.T) {
	from := catalogtest.NewCatalog(t)
	fillEveryKind(t, from)
	zipBytes, _, err := archive.BuildZIP("bake", from, newTestStore(t), nil)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(rc)
		rc.Close()
		path := filepath.Join(dir, filepath.FromSlash(f.Name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	b, err := storage.OpenFileBackend(dir, storage.FileOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("open unzipped archive: %v", err)
	}
	baked, err := catalog.Open(t.Context(), b, catalog.Options{ReadOnly: true})
	if err != nil {
		t.Fatalf("catalog on unzipped archive: %v", err)
	}
	defer baked.Close()
	checkSame(t, from, baked)
}

// An archive whose records do not fit together is rejected whole.
func TestBrokenReferenceRestoresNothing(t *testing.T) {
	from := catalogtest.NewCatalog(t)
	fillEveryKind(t, from)
	// Remove the script from the archive, leaving its bindings dangling.
	zipBytes, _, err := archive.BuildZIP("broken", from, newTestStore(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	zipBytes = rewriteZIP(t, zipBytes, func(name string) bool { return strings.HasPrefix(name, "script/") })

	to := catalogtest.NewCatalog(t)
	fillEveryKind(t, to)
	if err := to.Update(context.Background(), func(tx *catalog.Tx) error {
		return tx.Put(&models.Tag{Name: "only-here"})
	}); err != nil {
		t.Fatal(err)
	}
	before := contents(t, to)
	gs := newTestStore(t)
	_ = gs.Set("keep", "me")

	result, err := archive.ApplyZIP(zipBytes, archive.RestoreOptions{WipeFirst: true}, to, gs, nil)
	if err == nil {
		t.Fatal("restore of an archive with dangling bindings succeeded")
	}
	if result == nil || len(result.Errors) < 3 {
		t.Fatalf("errors = %+v, want one per dangling binding", result)
	}
	if after := contents(t, to); !reflect.DeepEqual(before, after) {
		t.Fatal("a failed restore changed the catalog")
	}
	if v, ok := gs.Get("keep"); !ok || v != "me" {
		t.Fatal("a failed restore changed the global store")
	}
}

// A file added to an archive after it was made is rejected.
func TestUnlistedFileIsRejected(t *testing.T) {
	zipBytes, _, err := archive.BuildZIP("x", catalogtest.NewCatalog(t), newTestStore(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	extra := map[string][]byte{"tag/sneaky.json": []byte(`{"id":"sneaky","rev":1,"data":{"name":"sneaky"}}`)}
	zipBytes = rewriteZIPWith(t, zipBytes, nil, extra)
	to := catalogtest.NewCatalog(t)
	_, err = archive.ApplyZIP(zipBytes, archive.RestoreOptions{}, to, newTestStore(t), nil)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("err = %v, want a checksum failure", err)
	}
	if _, ok := to.View().Tag("sneaky"); ok {
		t.Fatal("the unlisted record was restored")
	}
}

// rewriteZIP copies a ZIP without the entries drop matches, and without
// their checksums in the manifest.
func rewriteZIP(t *testing.T, data []byte, drop func(name string) bool) []byte {
	return rewriteZIPWith(t, data, drop, nil)
}

func rewriteZIPWith(t *testing.T, data []byte, drop func(name string) bool, extra map[string][]byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		if drop != nil && drop(f.Name) {
			continue
		}
		rc, _ := f.Open()
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(rc)
		rc.Close()
		content := buf.Bytes()
		if f.Name == "manifest.json" && drop != nil {
			var m archive.Manifest
			if err := json.Unmarshal(content, &m); err != nil {
				t.Fatal(err)
			}
			for name := range m.Checksums {
				if drop(name) {
					delete(m.Checksums, name)
				}
			}
			content, _ = json.Marshal(m)
		}
		w, _ := zw.Create(f.Name)
		_, _ = w.Write(content)
	}
	for name, content := range extra {
		w, _ := zw.Create(name)
		_, _ = w.Write(content)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
