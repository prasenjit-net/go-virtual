// Package storagetest is the conformance suite every storage.Backend must
// pass. Each backend's own tests call RunBackend with a factory, so all
// backends are checked against exactly the same expectations.
package storagetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// Factory opens a backend on a fresh, empty store. reopen opens the same
// store again after the previous backend has been closed; it is nil for
// backends that are not persistent. The factory registers its own cleanup
// with t.Cleanup.
type Factory func(t *testing.T) (b storage.Backend, reopen func() storage.Backend)

// RunBackend runs the conformance suite against backends from newBackend.
func RunBackend(t *testing.T, newBackend Factory) {
	t.Run("EmptyLoad", func(t *testing.T) { testEmptyLoad(t, newBackend) })
	t.Run("InsertAndLoad", func(t *testing.T) { testInsertAndLoad(t, newBackend) })
	t.Run("InsertExistingConflicts", func(t *testing.T) { testInsertExisting(t, newBackend) })
	t.Run("ReplaceChecksRevision", func(t *testing.T) { testReplace(t, newBackend) })
	t.Run("DeleteChecksRevision", func(t *testing.T) { testDelete(t, newBackend) })
	t.Run("FailedCommitAppliesNothing", func(t *testing.T) { testFailedCommitAppliesNothing(t, newBackend) })
	t.Run("InvalidMutations", func(t *testing.T) { testInvalidMutations(t, newBackend) })
	t.Run("MultiKindCommit", func(t *testing.T) { testMultiKindCommit(t, newBackend) })
	t.Run("LoadOrder", func(t *testing.T) { testLoadOrder(t, newBackend) })
	t.Run("UnusualIDs", func(t *testing.T) { testUnusualIDs(t, newBackend) })
	t.Run("LargeRecord", func(t *testing.T) { testLargeRecord(t, newBackend) })
	t.Run("LoadReturnsCopies", func(t *testing.T) { testLoadReturnsCopies(t, newBackend) })
	t.Run("EmptyCommit", func(t *testing.T) { testEmptyCommit(t, newBackend) })
	t.Run("Persistence", func(t *testing.T) { testPersistence(t, newBackend) })
	t.Run("ClosedBackend", func(t *testing.T) { testClosed(t, newBackend) })
}

// ---- helpers ----

func rec(kind models.Kind, id string, rev int64, fields map[string]any) storage.Record {
	if fields == nil {
		fields = map[string]any{}
	}
	fields["id"] = id
	data, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	return storage.Record{Kind: kind, ID: id, Rev: rev, Data: data}
}

func put(r storage.Record, expect int64) storage.Mutation { return storage.PutMutation(r, expect) }

func del(kind models.Kind, id string, expect int64) storage.Mutation {
	return storage.DeleteMutation(storage.RecordRef{Kind: kind, ID: id}, expect)
}

func commit(t *testing.T, b storage.Backend, muts ...storage.Mutation) {
	t.Helper()
	if err := b.Commit(context.Background(), muts); err != nil {
		t.Fatalf("Commit: %v", err)
	}
}

func load(t *testing.T, b storage.Backend) []storage.Record {
	t.Helper()
	recs, err := b.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return recs
}

// sameJSON compares JSON documents by value, so backends may reorder keys or
// reformat whitespace.
func sameJSON(a, b []byte) bool {
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

func assertRecords(t *testing.T, got []storage.Record, want ...storage.Record) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d records %v, want %d %v", len(got), refs(got), len(want), refs(want))
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Kind != w.Kind || g.ID != w.ID || g.Rev != w.Rev {
			t.Errorf("record %d: got %s rev %d, want %s rev %d", i, g.Ref(), g.Rev, w.Ref(), w.Rev)
			continue
		}
		if !sameJSON(g.Data, w.Data) {
			t.Errorf("record %s: data %s, want %s", g.Ref(), truncate(g.Data), truncate(w.Data))
		}
	}
}

func refs(recs []storage.Record) []string {
	out := make([]string, len(recs))
	for i, r := range recs {
		out[i] = fmt.Sprintf("%s@%d", r.Ref(), r.Rev)
	}
	return out
}

func truncate(b []byte) string {
	if len(b) > 120 {
		return string(b[:120]) + "…"
	}
	return string(b)
}

func expectErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("got error %v, want %v", err, target)
	}
}

// ---- tests ----

func testEmptyLoad(t *testing.T, nb Factory) {
	b, _ := nb(t)
	assertRecords(t, load(t, b))
}

func testInsertAndLoad(t *testing.T, nb Factory) {
	b, _ := nb(t)
	r := rec(models.KindSpec, "s1", 1, map[string]any{"name": "Pets", "enabled": true, "n": 3})
	commit(t, b, put(r, 0))
	assertRecords(t, load(t, b), r)
}

func testInsertExisting(t *testing.T, nb Factory) {
	b, _ := nb(t)
	r := rec(models.KindTag, "default", 1, nil)
	commit(t, b, put(r, 0))
	err := b.Commit(context.Background(), []storage.Mutation{put(r, 0)})
	expectErr(t, err, storage.ErrConflict)
	assertRecords(t, load(t, b), r)
}

func testReplace(t *testing.T, nb Factory) {
	b, _ := nb(t)
	v1 := rec(models.KindScript, "sc", 1, map[string]any{"source": "v1"})
	v2 := rec(models.KindScript, "sc", 2, map[string]any{"source": "v2"})
	commit(t, b, put(v1, 0))
	commit(t, b, put(v2, 1))

	stale := rec(models.KindScript, "sc", 2, map[string]any{"source": "stale"})
	expectErr(t, b.Commit(context.Background(), []storage.Mutation{put(stale, 1)}), storage.ErrConflict)

	missing := rec(models.KindScript, "nope", 2, nil)
	expectErr(t, b.Commit(context.Background(), []storage.Mutation{put(missing, 1)}), storage.ErrConflict)

	assertRecords(t, load(t, b), v2)
}

func testDelete(t *testing.T, nb Factory) {
	b, _ := nb(t)
	r := rec(models.KindResponse, "r1", 1, nil)
	commit(t, b, put(r, 0))

	expectErr(t, b.Commit(context.Background(), []storage.Mutation{del(models.KindResponse, "r1", 2)}), storage.ErrConflict)
	expectErr(t, b.Commit(context.Background(), []storage.Mutation{del(models.KindResponse, "missing", 1)}), storage.ErrConflict)
	assertRecords(t, load(t, b), r)

	commit(t, b, del(models.KindResponse, "r1", 1))
	assertRecords(t, load(t, b))

	// The ID can be reused after a delete.
	commit(t, b, put(r, 0))
	assertRecords(t, load(t, b), r)
}

func testFailedCommitAppliesNothing(t *testing.T, nb Factory) {
	b, _ := nb(t)
	existing := rec(models.KindTag, "t1", 1, nil)
	commit(t, b, put(existing, 0))

	a := rec(models.KindSpec, "a", 1, nil)
	c := rec(models.KindSpec, "c", 1, nil)
	// The last mutation conflicts (t1 already exists); a and c must not be
	// stored, even on backends without atomic commits, because revisions are
	// checked before anything is applied.
	err := b.Commit(context.Background(), []storage.Mutation{put(a, 0), put(c, 0), put(existing, 0)})
	expectErr(t, err, storage.ErrConflict)
	assertRecords(t, load(t, b), existing)

	// Same for a stale delete.
	err = b.Commit(context.Background(), []storage.Mutation{put(a, 0), del(models.KindTag, "t1", 9)})
	expectErr(t, err, storage.ErrConflict)
	assertRecords(t, load(t, b), existing)
}

func testInvalidMutations(t *testing.T, nb Factory) {
	b, _ := nb(t)
	good := rec(models.KindSpec, "ok", 1, nil)
	bad := []struct {
		name string
		mut  storage.Mutation
	}{
		{"no action", storage.Mutation{}},
		{"both actions", storage.Mutation{Put: &good, Delete: &storage.RecordRef{Kind: models.KindSpec, ID: "ok"}}},
		{"unknown kind", put(storage.Record{Kind: "operation", ID: "x", Rev: 1, Data: []byte(`{}`)}, 0)},
		{"empty id", put(storage.Record{Kind: models.KindSpec, ID: "", Rev: 1, Data: []byte(`{}`)}, 0)},
		{"control char id", put(storage.Record{Kind: models.KindSpec, ID: "a\nb", Rev: 1, Data: []byte(`{}`)}, 0)},
		{"long id", put(storage.Record{Kind: models.KindSpec, ID: strings.Repeat("x", storage.MaxIDLength+1), Rev: 1, Data: []byte(`{}`)}, 0)},
		{"bad json", put(storage.Record{Kind: models.KindSpec, ID: "x", Rev: 1, Data: []byte(`{nope`)}, 0)},
		{"wrong rev", put(storage.Record{Kind: models.KindSpec, ID: "x", Rev: 5, Data: []byte(`{}`)}, 0)},
		{"delete without rev", del(models.KindSpec, "x", 0)},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			err := b.Commit(context.Background(), []storage.Mutation{put(good, 0), tc.mut})
			expectErr(t, err, storage.ErrInvalidMutation)
			assertRecords(t, load(t, b))
		})
	}
	t.Run("same record twice", func(t *testing.T) {
		again := rec(models.KindSpec, "ok", 1, map[string]any{"v": 2})
		err := b.Commit(context.Background(), []storage.Mutation{put(good, 0), put(again, 0)})
		expectErr(t, err, storage.ErrInvalidMutation)
		assertRecords(t, load(t, b))
	})
}

func testMultiKindCommit(t *testing.T, nb Factory) {
	b, _ := nb(t)
	var muts []storage.Mutation
	var want []storage.Record
	for _, k := range models.AllKinds {
		r := rec(k, "id-"+string(k), 1, map[string]any{"kind": string(k)})
		muts = append(muts, put(r, 0))
		want = append(want, r)
	}
	commit(t, b, muts...)
	assertRecords(t, load(t, b), want...)

	// Replace one, delete another and insert a third in one commit.
	replaced := rec(models.KindSpec, "id-spec", 2, map[string]any{"changed": true})
	added := rec(models.KindTag, "extra", 1, nil)
	commit(t, b,
		put(replaced, 1),
		del(models.KindScript, "id-script", 1),
		put(added, 0),
	)
	got := load(t, b)
	byRef := map[storage.RecordRef]storage.Record{}
	for _, r := range got {
		byRef[r.Ref()] = r
	}
	if _, ok := byRef[storage.RecordRef{Kind: models.KindScript, ID: "id-script"}]; ok {
		t.Error("deleted script still loaded")
	}
	if r := byRef[replaced.Ref()]; r.Rev != 2 || !sameJSON(r.Data, replaced.Data) {
		t.Errorf("spec not replaced: %s", truncate(r.Data))
	}
	if _, ok := byRef[added.Ref()]; !ok {
		t.Error("added tag not loaded")
	}
	if len(got) != len(models.AllKinds) { // one added, one deleted
		t.Errorf("got %d records, want %d", len(got), len(models.AllKinds))
	}
}

func testLoadOrder(t *testing.T, nb Factory) {
	b, _ := nb(t)
	// Insert in reverse dependency order with unsorted IDs.
	var muts []storage.Mutation
	for i := len(models.AllKinds) - 1; i >= 0; i-- {
		k := models.AllKinds[i]
		for _, id := range []string{"b", "a", "c"} {
			muts = append(muts, put(rec(k, id, 1, nil), 0))
		}
	}
	commit(t, b, muts...)
	got := load(t, b)
	want := make([]storage.Record, len(got))
	copy(want, got)
	storage.SortRecords(want)
	for i := range got {
		if got[i].Ref() != want[i].Ref() {
			t.Fatalf("Load order %v, want kind order then ID", refs(got))
		}
	}
	if got[0].Kind != models.AllKinds[0] || got[0].ID != "a" {
		t.Errorf("first record %s, want %s/a", got[0].Ref(), models.AllKinds[0])
	}
}

func testUnusualIDs(t *testing.T, nb Factory) {
	b, _ := nb(t)
	ids := []string{
		"with space",
		"slash/inside",
		"../escape",
		"..",
		".",
		"back\\slash",
		"colon:and*star?",
		"ünïcødé-标签",
		"UPPER", "upper", // must not collide on case-insensitive file systems
		"trailing.",
		"%2F-encoded",
	}
	var muts []storage.Mutation
	var want []storage.Record
	for _, id := range ids {
		r := rec(models.KindTag, id, 1, map[string]any{"name": id})
		muts = append(muts, put(r, 0))
		want = append(want, r)
	}
	commit(t, b, muts...)
	storage.SortRecords(want)
	assertRecords(t, load(t, b), want...)

	commit(t, b, del(models.KindTag, "../escape", 1), del(models.KindTag, "UPPER", 1))
	got := load(t, b)
	for _, r := range got {
		if r.ID == "../escape" || r.ID == "UPPER" {
			t.Errorf("%q still loaded after delete", r.ID)
		}
	}
	if len(got) != len(ids)-2 {
		t.Errorf("got %d records after delete, want %d", len(got), len(ids)-2)
	}
}

func testLargeRecord(t *testing.T, nb Factory) {
	b, _ := nb(t)
	big := strings.Repeat("openapi: 3.0.0\n# padding line for a large spec\n", 5<<20/48)
	r := rec(models.KindSpec, "big", 1, map[string]any{"content": big})
	commit(t, b, put(r, 0))
	assertRecords(t, load(t, b), r)
}

func testLoadReturnsCopies(t *testing.T, nb Factory) {
	b, _ := nb(t)
	r := rec(models.KindTag, "t", 1, map[string]any{"name": "original"})
	commit(t, b, put(r, 0))
	first := load(t, b)
	for i := range first[0].Data {
		first[0].Data[i] = ' '
	}
	assertRecords(t, load(t, b), r)

	// Mutating the record passed to Commit must not change what is stored.
	r2 := rec(models.KindTag, "t2", 1, map[string]any{"name": "kept"})
	keep := r2.Clone()
	commit(t, b, put(r2, 0))
	for i := range r2.Data {
		r2.Data[i] = ' '
	}
	got := load(t, b)
	assertRecords(t, got, r, keep)
}

func testEmptyCommit(t *testing.T, nb Factory) {
	b, _ := nb(t)
	commit(t, b)
	assertRecords(t, load(t, b))
}

func testPersistence(t *testing.T, nb Factory) {
	b, reopen := nb(t)
	if reopen == nil || !b.Capabilities().Persistent {
		if reopen != nil || b.Capabilities().Persistent {
			t.Fatal("Persistent capability and reopen func disagree")
		}
		t.Skip("backend is not persistent")
	}
	a := rec(models.KindSpec, "a", 1, map[string]any{"content": "openapi: 3.0.0"})
	c := rec(models.KindResponse, "c", 1, map[string]any{"body": "{\"ok\":true}"})
	commit(t, b, put(a, 0), put(c, 0))
	a2 := rec(models.KindSpec, "a", 2, map[string]any{"content": "openapi: 3.1.0"})
	commit(t, b, put(a2, 1), del(models.KindResponse, "c", 1))
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	b2 := reopen()
	assertRecords(t, load(t, b2), a2)

	// Revisions survive the reopen: a stale write still conflicts.
	stale := rec(models.KindSpec, "a", 2, nil)
	expectErr(t, b2.Commit(context.Background(), []storage.Mutation{put(stale, 1)}), storage.ErrConflict)
}

func testClosed(t *testing.T, nb Factory) {
	b, _ := nb(t)
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	_, err := b.Load(context.Background())
	expectErr(t, err, storage.ErrClosed)
	err = b.Commit(context.Background(), []storage.Mutation{put(rec(models.KindTag, "t", 1, nil), 0)})
	expectErr(t, err, storage.ErrClosed)
}
