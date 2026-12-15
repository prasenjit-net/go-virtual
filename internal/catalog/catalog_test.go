package catalog

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
)

const petsYAML = `openapi: 3.0.0
info: {title: Pets, version: "1.0"}
paths:
  /pets:
    get:
      responses: {"200": {description: ok}}
    post:
      responses: {"201": {description: created}}
  /pets/{id}:
    get:
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      responses: {"200": {description: ok}}
`

// petsWithoutPost drops POST /pets.
const petsWithoutPost = `openapi: 3.0.0
info: {title: Pets, version: "1.1"}
paths:
  /pets:
    get:
      responses: {"200": {description: ok}}
  /pets/{id}:
    get:
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      responses: {"200": {description: ok}}
`

var ctx = context.Background()

func open(t *testing.T, b storage.Backend) *Catalog {
	t.Helper()
	c, err := Open(ctx, b, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return c
}

func newCatalog(t *testing.T) (*Catalog, *storage.MemoryBackend) {
	t.Helper()
	b := storage.NewMemoryBackend()
	return open(t, b), b
}

func update(t *testing.T, c *Catalog, fn func(tx *Tx) error) {
	t.Helper()
	if err := c.Update(ctx, fn); err != nil {
		t.Fatalf("Update: %v", err)
	}
}

func mustErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("error = %v, want %v", err, target)
	}
}

func addSpec(t *testing.T, c *Catalog, id string) {
	t.Helper()
	update(t, c, func(tx *Tx) error {
		return tx.Insert(&models.Spec{ID: id, Name: "Spec " + id, Content: petsYAML, Enabled: true})
	})
}

func opID(t *testing.T, r Reader, specID, method, path string) string {
	t.Helper()
	for _, op := range r.Operations(specID) {
		if op.Method == method && op.Path == path {
			return op.ID
		}
	}
	t.Fatalf("no operation %s %s in spec %s", method, path, specID)
	return ""
}

func backendRefs(t *testing.T, b storage.Backend) map[storage.RecordRef]int64 {
	t.Helper()
	recs, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out := map[storage.RecordRef]int64{}
	for _, r := range recs {
		out[r.Ref()] = r.Rev
	}
	return out
}

// ---- defaults ----

func TestOpenSeedsDefaultsOnce(t *testing.T) {
	b := storage.NewMemoryBackend()
	c := open(t, b)
	v := c.View()
	if _, ok := v.Tag(models.DefaultTagName); !ok {
		t.Fatal("default tag missing")
	}
	if n := len(v.AIScenarios()); n != 3 {
		t.Fatalf("got %d AI scenarios, want 3", n)
	}
	if n := len(backendRefs(t, b)); n != 4 {
		t.Fatalf("backend has %d records, want 4 (defaults persisted)", n)
	}

	// Deleting every AI scenario must not bring them back on reopen.
	update(t, c, func(tx *Tx) error {
		for _, a := range tx.AIScenarios() {
			if err := tx.Delete(models.KindAIScenario, a.ID); err != nil {
				return err
			}
		}
		return nil
	})
	c2 := open(t, b)
	if n := len(c2.View().AIScenarios()); n != 0 {
		t.Fatalf("AI scenarios reseeded: %d", n)
	}
}

func TestReadOnlyKeepsDefaultsInMemory(t *testing.T) {
	b := storage.NewMemoryBackend()
	c, err := Open(ctx, b, Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.View().Tag(models.DefaultTagName); !ok {
		t.Fatal("default tag missing in read-only catalog")
	}
	if n := len(backendRefs(t, b)); n != 0 {
		t.Fatalf("read-only catalog wrote %d records", n)
	}
	mustErr(t, c.Update(ctx, func(tx *Tx) error { return nil }), ErrReadOnly)
	mustErr(t, c.Restore(ctx, &Snapshot{}, true), ErrReadOnly)
}

// ---- specs and derived operations ----

func TestSpecDerivesSortedOperations(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	ops := c.View().Operations("s1")
	var got []string
	for _, op := range ops {
		got = append(got, op.Method+" "+op.Path)
		if op.SpecID != "s1" {
			t.Errorf("op %s has spec %q", op.ID, op.SpecID)
		}
	}
	want := "GET /pets,POST /pets,GET /pets/{id}"
	if strings.Join(got, ",") != want {
		t.Fatalf("operations %v, want %s", got, want)
	}
	if _, ok := c.View().Operation(ops[0].ID); !ok {
		t.Fatal("Operation lookup failed")
	}
}

func TestOperationSettingsOverlay(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	id := opID(t, c.View(), "s1", "GET", "/pets/{id}")
	update(t, c, func(tx *Tx) error {
		return tx.Put(&models.OperationSettings{ID: id, SpecID: "s1", SignatureConfig: &models.SignatureConfig{PathParams: []string{"id"}}})
	})
	op, _ := c.View().Operation(id)
	if op.SignatureConfig == nil || len(op.SignatureConfig.PathParams) != 1 {
		t.Fatalf("signature config not applied: %+v", op.SignatureConfig)
	}
	mustErr(t, c.Update(ctx, func(tx *Tx) error {
		return tx.Put(&models.OperationSettings{ID: "nope", SpecID: "s1"})
	}), ErrInvalid)
}

func TestInvalidSpecRejected(t *testing.T) {
	c, b := newCatalog(t)
	before := len(backendRefs(t, b))
	err := c.Update(ctx, func(tx *Tx) error {
		return tx.Put(&models.Spec{ID: "bad", Content: "not: [valid openapi"})
	})
	mustErr(t, err, ErrInvalid)
	if _, ok := c.View().Spec("bad"); ok {
		t.Fatal("invalid spec published")
	}
	if len(backendRefs(t, b)) != before {
		t.Fatal("invalid spec committed")
	}
	mustErr(t, c.Update(ctx, func(tx *Tx) error {
		return tx.Put(&models.Spec{ID: "s", Content: petsYAML, EnabledTags: []string{"missing"}})
	}), ErrInvalid)
}

func TestContentChangeMustNotStrandConfig(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	post := opID(t, c.View(), "s1", "POST", "/pets")
	update(t, c, func(tx *Tx) error {
		return tx.Put(&models.ResponseConfig{ID: "r1", OperationID: post, StatusCode: 201})
	})
	err := c.Update(ctx, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.Content = petsWithoutPost
		return tx.Put(spec)
	})
	mustErr(t, err, ErrInvalid)
	if !strings.Contains(err.Error(), "POST /pets") {
		t.Errorf("error should name the operation: %v", err)
	}

	// Without configuration on POST /pets, the same change is fine.
	update(t, c, func(tx *Tx) error { return tx.Delete(models.KindResponse, "r1") })
	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.Content = petsWithoutPost
		return tx.Put(spec)
	})
	if n := len(c.View().Operations("s1")); n != 2 {
		t.Fatalf("got %d operations, want 2", n)
	}
}

// ---- references ----

func TestResponseRules(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	get := opID(t, c.View(), "s1", "GET", "/pets")

	mustErr(t, c.Update(ctx, func(tx *Tx) error {
		return tx.Put(&models.ResponseConfig{ID: "r", OperationID: "missing"})
	}), ErrInvalid)
	mustErr(t, c.Update(ctx, func(tx *Tx) error {
		return tx.Put(&models.ResponseConfig{ID: "r", OperationID: get, Tag: "missing"})
	}), ErrInvalid)

	r := &models.ResponseConfig{ID: "r", OperationID: get, SpecID: "forged"}
	update(t, c, func(tx *Tx) error { return tx.Put(r) })
	if r.SpecID != "s1" || r.Tag != models.DefaultTagName || r.Rev != 1 {
		t.Fatalf("Put did not normalise the caller's value: %+v", r)
	}
	got, _ := c.View().Response("r")
	if got.SpecID != "s1" {
		t.Fatalf("stored spec id %q", got.SpecID)
	}
}

func TestScopedEntityRules(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	get := opID(t, c.View(), "s1", "GET", "/pets")
	update(t, c, func(tx *Tx) error {
		if err := tx.Put(&models.Script{ID: "sc", Name: "script"}); err != nil {
			return err
		}
		return tx.Put(&models.ResponseConfig{ID: "r", OperationID: get})
	})

	bad := []models.Entity{
		&models.ScriptBinding{ID: "b", ScriptID: "sc"},                                 // no scope
		&models.ScriptBinding{ID: "b", ScriptID: "sc", SpecID: "s1", OperationID: get}, // two scopes
		&models.ScriptBinding{ID: "b", ScriptID: "missing", SpecID: "s1"},              // missing script
		&models.ScriptBinding{ID: "b", ScriptID: "sc", ResponseConfigID: "missing"},    // missing target
		&models.CollectionMapping{ID: "m", OperationID: "missing"},                     // missing op
		&models.ValidationRule{ID: "v"},                                                // no scope
		&models.ValidationRule{ID: "v", SpecID: "missing"},                             // missing spec
	}
	for _, e := range bad {
		mustErr(t, c.Update(ctx, func(tx *Tx) error { return tx.Put(e) }), ErrInvalid)
	}
	update(t, c, func(tx *Tx) error {
		for _, e := range []models.Entity{
			&models.ScriptBinding{ID: "b1", ScriptID: "sc", SpecID: "s1"},
			&models.ScriptBinding{ID: "b2", ScriptID: "sc", OperationID: get},
			&models.ScriptBinding{ID: "b3", ScriptID: "sc", ResponseConfigID: "r"},
			&models.CollectionMapping{ID: "m1", ResponseConfigID: "r"},
			&models.ValidationRule{ID: "v1", OperationID: get},
		} {
			if err := tx.Put(e); err != nil {
				return err
			}
		}
		return nil
	})
	v := c.View()
	if _, ok := v.Binding("b3"); !ok {
		t.Error("Binding lookup failed")
	}
	if _, ok := v.Mapping("m1"); !ok {
		t.Error("Mapping lookup failed")
	}
	if _, ok := v.Validation("v1"); !ok {
		t.Error("Validation lookup failed")
	}
	if got := v.Validations(models.OperationScope(get)); len(got) != 1 {
		t.Errorf("Validations = %d", len(got))
	}
	if _, ok := v.Binding("missing"); ok {
		t.Error("missing binding found")
	}
	if got := v.Tags(); len(got) != 1 || got[0].Name != models.DefaultTagName {
		t.Errorf("Tags = %v", got)
	}
}

func TestAIScenarioNamesUnique(t *testing.T) {
	c, _ := newCatalog(t)
	mustErr(t, c.Update(ctx, func(tx *Tx) error {
		return tx.Put(&models.AIScenario{ID: "x", Name: "  SUCCESS "})
	}), ErrInvalid)
	update(t, c, func(tx *Tx) error { return tx.Put(&models.AIScenario{ID: "x", Name: " teapot "}) })
	a, _ := c.View().AIScenario("x")
	if a.Name != "teapot" {
		t.Fatalf("name not trimmed: %q", a.Name)
	}
	// Renaming a scenario to its own name is not a duplicate.
	update(t, c, func(tx *Tx) error { return tx.Put(&models.AIScenario{ID: "x", Name: "teapot"}) })
}

// ---- ordering ----

func TestStableOrdering(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	get := opID(t, c.View(), "s1", "GET", "/pets")
	update(t, c, func(tx *Tx) error {
		_ = tx.Put(&models.Script{ID: "sc", Name: "z"})
		for _, r := range []*models.ResponseConfig{
			{ID: "c", OperationID: get, Priority: 1},
			{ID: "b", OperationID: get, Priority: 0},
			{ID: "a", OperationID: get, Priority: 1},
		} {
			if err := tx.Put(r); err != nil {
				return err
			}
		}
		for _, b := range []*models.ScriptBinding{
			{ID: "y", ScriptID: "sc", OperationID: get, Order: 2},
			{ID: "x", ScriptID: "sc", OperationID: get, Order: 2},
			{ID: "w", ScriptID: "sc", OperationID: get, Order: 1},
		} {
			if err := tx.Put(b); err != nil {
				return err
			}
		}
		return nil
	})
	var ids []string
	for _, r := range c.View().Responses(get) {
		ids = append(ids, r.ID)
	}
	if strings.Join(ids, "") != "bac" {
		t.Errorf("responses %v, want b a c", ids)
	}
	ids = nil
	for _, b := range c.View().Bindings(models.OperationScope(get)) {
		ids = append(ids, b.ID)
	}
	if strings.Join(ids, "") != "wxy" {
		t.Errorf("bindings %v, want w x y", ids)
	}
}

// ---- cascades ----

// buildTree creates two specs with configuration at every scope and returns
// the GET /pets operation ID of s1.
func buildTree(t *testing.T, c *Catalog) string {
	addSpec(t, c, "s1")
	addSpec(t, c, "s2")
	get1 := opID(t, c.View(), "s1", "GET", "/pets")
	get2 := opID(t, c.View(), "s2", "GET", "/pets")
	update(t, c, func(tx *Tx) error {
		for _, e := range []models.Entity{
			&models.Script{ID: "sc", Name: "script"},
			&models.OperationSettings{ID: get1, SpecID: "s1"},
			&models.ResponseConfig{ID: "r1", OperationID: get1},
			&models.ResponseConfig{ID: "r2", OperationID: get2},
			&models.ScriptBinding{ID: "b-spec", ScriptID: "sc", SpecID: "s1"},
			&models.ScriptBinding{ID: "b-op", ScriptID: "sc", OperationID: get1},
			&models.ScriptBinding{ID: "b-resp", ScriptID: "sc", ResponseConfigID: "r1"},
			&models.ScriptBinding{ID: "b-other", ScriptID: "sc", ResponseConfigID: "r2"},
			&models.CollectionMapping{ID: "m-spec", SpecID: "s1"},
			&models.CollectionMapping{ID: "m-op", OperationID: get1},
			&models.CollectionMapping{ID: "m-resp", ResponseConfigID: "r1"},
			&models.ValidationRule{ID: "v-spec", SpecID: "s1"},
			&models.ValidationRule{ID: "v-op", OperationID: get1},
		} {
			if err := tx.Put(e); err != nil {
				return err
			}
		}
		return nil
	})
	return get1
}

func TestDeleteSpecCascades(t *testing.T) {
	c, b := newCatalog(t)
	buildTree(t, c)
	update(t, c, func(tx *Tx) error { return tx.Delete(models.KindSpec, "s1") })

	gone := []storage.RecordRef{
		{Kind: models.KindSpec, ID: "s1"},
		{Kind: models.KindResponse, ID: "r1"},
		{Kind: models.KindScriptBinding, ID: "b-spec"},
		{Kind: models.KindScriptBinding, ID: "b-op"},
		{Kind: models.KindScriptBinding, ID: "b-resp"},
		{Kind: models.KindCollectionMapping, ID: "m-spec"},
		{Kind: models.KindCollectionMapping, ID: "m-op"},
		{Kind: models.KindCollectionMapping, ID: "m-resp"},
		{Kind: models.KindValidationRule, ID: "v-spec"},
		{Kind: models.KindValidationRule, ID: "v-op"},
	}
	stored := backendRefs(t, b)
	for _, r := range gone {
		if _, ok := stored[r]; ok {
			t.Errorf("%s still stored", r)
		}
	}
	for _, rec := range mustSnapshot(t, c).Records {
		if rec.Kind == models.KindOperationSettings {
			t.Errorf("operation settings %s still stored", rec.ID)
		}
	}
	kept := []storage.RecordRef{
		{Kind: models.KindSpec, ID: "s2"},
		{Kind: models.KindResponse, ID: "r2"},
		{Kind: models.KindScriptBinding, ID: "b-other"},
		{Kind: models.KindScript, ID: "sc"},
	}
	for _, r := range kept {
		if _, ok := stored[r]; !ok {
			t.Errorf("%s deleted but belongs to another spec", r)
		}
	}
}

// Deleted reports the record and everything its delete cascaded to.
func TestTxDeletedListsCascade(t *testing.T) {
	c, _ := newCatalog(t)
	buildTree(t, c)
	var deleted []storage.RecordRef
	update(t, c, func(tx *Tx) error {
		if err := tx.Delete(models.KindResponse, "r1"); err != nil {
			return err
		}
		deleted = tx.Deleted()
		return nil
	})
	want := map[storage.RecordRef]bool{
		{Kind: models.KindResponse, ID: "r1"}:              true,
		{Kind: models.KindScriptBinding, ID: "b-resp"}:     true,
		{Kind: models.KindCollectionMapping, ID: "m-resp"}: true,
	}
	for _, r := range deleted {
		if !want[r] {
			t.Errorf("unexpected %s", r)
		}
		delete(want, r)
	}
	for r := range want {
		t.Errorf("missing %s", r)
	}
}

func TestDeleteResponseAndScriptCascade(t *testing.T) {
	c, _ := newCatalog(t)
	get := buildTree(t, c)
	update(t, c, func(tx *Tx) error { return tx.Delete(models.KindResponse, "r1") })
	v := c.View()
	if len(v.Bindings(models.ResponseScope("r1"))) != 0 || len(v.Mappings(models.ResponseScope("r1"))) != 0 {
		t.Fatal("response-scope children survived")
	}
	if len(v.Bindings(models.OperationScope(get))) != 1 {
		t.Fatal("operation-scope binding should stay")
	}

	update(t, c, func(tx *Tx) error { return tx.Delete(models.KindScript, "sc") })
	v = c.View()
	for _, s := range []models.Scope{models.SpecScope("s1"), models.OperationScope(get), models.ResponseScope("r2")} {
		if len(v.Bindings(s)) != 0 {
			t.Errorf("bindings at %+v survived script delete", s)
		}
	}
	mustErr(t, c.Update(ctx, func(tx *Tx) error { return tx.Delete(models.KindScript, "sc") }), ErrNotFound)
}

func TestTagDeleteAndRename(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	get := opID(t, c.View(), "s1", "GET", "/pets")
	update(t, c, func(tx *Tx) error {
		for _, e := range []models.Entity{
			&models.Tag{Name: "slow"},
			&models.Tag{Name: "beta"},
		} {
			if err := tx.Put(e); err != nil {
				return err
			}
		}
		spec, _ := tx.Spec("s1")
		spec.EnabledTags = []string{"slow", "beta"}
		if err := tx.Put(spec); err != nil {
			return err
		}
		return tx.Put(&models.ResponseConfig{ID: "r", OperationID: get, Tag: "slow"})
	})

	update(t, c, func(tx *Tx) error { return tx.RenameTag("slow", "latency") })
	v := c.View()
	r, _ := v.Response("r")
	spec, _ := v.Spec("s1")
	if r.Tag != "latency" || strings.Join(spec.EnabledTags, ",") != "latency,beta" {
		t.Fatalf("rename not propagated: tag %q, enabled %v", r.Tag, spec.EnabledTags)
	}
	if _, ok := v.Tag("slow"); ok {
		t.Fatal("old tag still exists")
	}
	mustErr(t, c.Update(ctx, func(tx *Tx) error { return tx.RenameTag("latency", "beta") }), ErrConflict)

	update(t, c, func(tx *Tx) error { return tx.Delete(models.KindTag, "latency") })
	v = c.View()
	r, _ = v.Response("r")
	spec, _ = v.Spec("s1")
	if r.Tag != models.DefaultTagName || strings.Join(spec.EnabledTags, ",") != "beta" {
		t.Fatalf("delete not propagated: tag %q, enabled %v", r.Tag, spec.EnabledTags)
	}
	mustErr(t, c.Update(ctx, func(tx *Tx) error { return tx.Delete(models.KindTag, models.DefaultTagName) }), ErrInvalid)
	mustErr(t, c.Update(ctx, func(tx *Tx) error { return tx.RenameTag(models.DefaultTagName, "x") }), ErrInvalid)
}

// ---- revisions and transactions ----

func TestRevisions(t *testing.T) {
	c, b := newCatalog(t)
	s := &models.Script{ID: "sc", Name: "v1"}
	update(t, c, func(tx *Tx) error { return tx.Insert(s) })
	if s.Rev != 1 {
		t.Fatalf("rev after insert = %d", s.Rev)
	}
	mustErr(t, c.Update(ctx, func(tx *Tx) error { return tx.Insert(&models.Script{ID: "sc"}) }), ErrConflict)

	s.Name = "v2"
	update(t, c, func(tx *Tx) error { return tx.Put(s) }) // rev 1 matches
	if s.Rev != 2 || backendRefs(t, b)[storage.RecordRef{Kind: models.KindScript, ID: "sc"}] != 2 {
		t.Fatalf("rev after update = %d", s.Rev)
	}

	stale := &models.Script{ID: "sc", Name: "stale", Rev: 1}
	mustErr(t, c.Update(ctx, func(tx *Tx) error { return tx.Put(stale) }), ErrConflict)

	// Rev 0 means last write wins.
	update(t, c, func(tx *Tx) error { return tx.Put(&models.Script{ID: "sc", Name: "forced"}) })
	got, _ := c.View().Script("sc")
	if got.Name != "forced" || got.Rev != 3 {
		t.Fatalf("got %+v", got)
	}

	// Several puts in one transaction are one revision step.
	update(t, c, func(tx *Tx) error {
		a, _ := tx.Script("sc")
		a.Name = "a"
		if err := tx.Put(a); err != nil {
			return err
		}
		a.Name = "b"
		return tx.Put(a) // a.Rev is now 4 inside the transaction
	})
	got, _ = c.View().Script("sc")
	if got.Name != "b" || got.Rev != 4 {
		t.Fatalf("got %+v", got)
	}

	mustErr(t, c.Update(ctx, func(tx *Tx) error { return tx.Delete(models.KindScript, "missing") }), ErrNotFound)
	mustErr(t, c.Update(ctx, func(tx *Tx) error { return tx.Put(&models.Script{ID: ""}) }), ErrInvalid)
}

func TestDeleteAndRecreateInOneTx(t *testing.T) {
	c, b := newCatalog(t)
	update(t, c, func(tx *Tx) error { return tx.Put(&models.Script{ID: "sc", Name: "old"}) })
	update(t, c, func(tx *Tx) error {
		if err := tx.Delete(models.KindScript, "sc"); err != nil {
			return err
		}
		return tx.Insert(&models.Script{ID: "sc", Name: "new"})
	})
	got, _ := c.View().Script("sc")
	if got.Name != "new" || got.Rev != 2 {
		t.Fatalf("got %+v", got)
	}
	if backendRefs(t, b)[storage.RecordRef{Kind: models.KindScript, ID: "sc"}] != 2 {
		t.Fatal("backend not updated")
	}
}

type failingBackend struct {
	*storage.MemoryBackend
	fail bool
}

func (f *failingBackend) Commit(ctx context.Context, m []storage.Mutation) error {
	if f.fail {
		return errors.New("disk full")
	}
	return f.MemoryBackend.Commit(ctx, m)
}

func TestFailedCommitChangesNothing(t *testing.T) {
	fb := &failingBackend{MemoryBackend: storage.NewMemoryBackend()}
	c := open(t, fb)
	update(t, c, func(tx *Tx) error { return tx.Put(&models.Script{ID: "sc", Name: "kept"}) })
	notified := 0
	c.OnChange(func(ChangeSet) { notified++ })

	fb.fail = true
	err := c.Update(ctx, func(tx *Tx) error { return tx.Put(&models.Script{ID: "sc", Name: "lost"}) })
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("error = %v", err)
	}
	got, _ := c.View().Script("sc")
	if got.Name != "kept" || got.Rev != 1 || notified != 0 {
		t.Fatalf("state changed after failed commit: %+v, notified %d", got, notified)
	}

	// An error from fn also discards the transaction.
	fb.fail = false
	sentinel := errors.New("stop")
	err = c.Update(ctx, func(tx *Tx) error {
		_ = tx.Put(&models.Script{ID: "other", Name: "x"})
		return sentinel
	})
	mustErr(t, err, sentinel)
	if _, ok := c.View().Script("other"); ok {
		t.Fatal("write from failed fn published")
	}
}

func TestViewIsolationAndCopies(t *testing.T) {
	c, _ := newCatalog(t)
	update(t, c, func(tx *Tx) error { return tx.Put(&models.Script{ID: "sc", Name: "v1"}) })
	before := c.View()

	update(t, c, func(tx *Tx) error {
		s, _ := tx.Script("sc")
		s.Name = "changed-copy" // a Tx read is a private copy
		if again, _ := tx.Script("sc"); again.Name != "v1" {
			t.Errorf("mutating a Tx copy changed the transaction state")
		}
		if err := tx.Put(&models.Script{ID: "new", Name: "n"}); err != nil {
			return err
		}
		if _, ok := tx.Script("new"); !ok {
			t.Error("Tx does not see its own write")
		}
		if len(tx.Scripts()) != 2 {
			t.Error("Tx list does not see its own write")
		}
		return nil
	})
	if _, ok := before.Script("new"); ok {
		t.Fatal("older view sees a later write")
	}
	if s, _ := c.View().Script("sc"); s.Name != "v1" {
		t.Fatalf("copy mutation leaked: %q", s.Name)
	}
}

func TestOnChange(t *testing.T) {
	c, _ := newCatalog(t)
	var got []ChangeSet
	cancel := c.OnChange(func(cs ChangeSet) { got = append(got, cs) })
	update(t, c, func(tx *Tx) error { return tx.Put(&models.Script{ID: "sc", Name: "x"}) })
	update(t, c, func(tx *Tx) error { return nil }) // no changes, no event
	cancel()
	update(t, c, func(tx *Tx) error { return tx.Put(&models.Script{ID: "sc2", Name: "y"}) })
	if len(got) != 1 || !got[0].Touches(models.KindScript) || got[0].Touches(models.KindSpec) || got[0].Remote {
		t.Fatalf("change sets %+v", got)
	}
}

// Listeners are called in the order they registered, every time.
func TestOnChangeOrder(t *testing.T) {
	c, _ := newCatalog(t)
	var got []int
	for i := 0; i < 8; i++ {
		i := i
		defer c.OnChange(func(ChangeSet) { got = append(got, i) })()
	}
	for n := 0; n < 10; n++ {
		got = got[:0]
		update(t, c, func(tx *Tx) error { return tx.Put(&models.Script{ID: "sc" + strconv.Itoa(n), Name: "x"}) })
		for i, v := range got {
			if v != i {
				t.Fatalf("listeners ran in order %v", got)
			}
		}
		if len(got) != 8 {
			t.Fatalf("%d listeners ran, want 8", len(got))
		}
	}
}

func TestConcurrentReadsDuringWrites(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	get := opID(t, c.View(), "s1", "GET", "/pets")
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				v := c.View()
				for _, r := range v.Responses(get) {
					_ = r.Priority
				}
				_ = v.Specs()
			}
		}()
	}
	for i := 0; i < 50; i++ {
		update(t, c, func(tx *Tx) error {
			return tx.Put(&models.ResponseConfig{ID: "r", OperationID: get, Priority: i})
		})
	}
	close(stop)
	wg.Wait()
}

// ---- load problems ----

func TestLoadRejectsInvalidRecords(t *testing.T) {
	b := storage.NewMemoryBackend()
	c := open(t, b)
	_ = c
	orphan := storage.Record{Kind: models.KindResponse, ID: "orphan", Rev: 3, Data: []byte(`{"id":"orphan","operationId":"gone"}`)}
	if err := b.Commit(ctx, []storage.Mutation{storage.PutMutation(orphan, 2)}); !errors.Is(err, storage.ErrConflict) {
		// ExpectRev 2 on a missing record must conflict; insert properly.
		t.Fatalf("unexpected: %v", err)
	}
	orphan.Rev = 1
	if err := b.Commit(ctx, []storage.Mutation{storage.PutMutation(orphan, 0)}); err != nil {
		t.Fatal(err)
	}

	_, err := Open(ctx, b, Options{})
	var le *LoadError
	if !errors.As(err, &le) || len(le.Problems) != 1 || le.Problems[0].Ref.ID != "orphan" {
		t.Fatalf("Open error = %v", err)
	}

	c2, err := Open(ctx, b, Options{AllowInvalid: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(c2.LoadProblems()) != 1 {
		t.Fatalf("problems %v", c2.LoadProblems())
	}
	// A replace restore removes the skipped record from the backend.
	snap := mustSnapshot(t, c2)
	if err := c2.Restore(ctx, snap, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := backendRefs(t, b)[orphan.Ref()]; ok {
		t.Fatal("skipped record not deleted by replace restore")
	}
	if _, err := Open(ctx, b, Options{}); err != nil {
		t.Fatalf("backend still invalid: %v", err)
	}
}

func TestPutReplacesSkippedRecord(t *testing.T) {
	b := storage.NewMemoryBackend()
	open(t, b)
	bad := storage.Record{Kind: models.KindScriptBinding, ID: "bad", Rev: 1, Data: []byte(`{"id":"bad","scriptId":"missing","specId":"x"}`)}
	if err := b.Commit(ctx, []storage.Mutation{storage.PutMutation(bad, 0)}); err != nil {
		t.Fatal(err)
	}
	c, err := Open(ctx, b, Options{AllowInvalid: true})
	if err != nil {
		t.Fatal(err)
	}
	update(t, c, func(tx *Tx) error { return tx.Put(&models.Script{ID: "bad", Name: "unrelated"}) })
	// Overwrite the skipped record with something valid: the catalog must
	// send the stored revision, not 0.
	addSpec(t, c, "x")
	update(t, c, func(tx *Tx) error {
		return tx.Put(&models.ScriptBinding{ID: "bad", ScriptID: "bad", SpecID: "x"})
	})
	if rev := backendRefs(t, b)[bad.Ref()]; rev != 2 {
		t.Fatalf("stored rev %d, want 2", rev)
	}
}

// ---- snapshot and restore ----

func mustSnapshot(t *testing.T, c *Catalog) *Snapshot {
	t.Helper()
	s, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	src, _ := newCatalog(t)
	buildTree(t, src)
	snap := mustSnapshot(t, src)

	dst, _ := newCatalog(t)
	update(t, dst, func(tx *Tx) error { return tx.Put(&models.Script{ID: "local", Name: "local"}) })
	if err := dst.Restore(ctx, snap, true); err != nil {
		t.Fatal(err)
	}
	got := mustSnapshot(t, dst)
	if len(got.Records) != len(snap.Records) {
		t.Fatalf("restored %d records, want %d", len(got.Records), len(snap.Records))
	}
	for i := range got.Records {
		if got.Records[i].Ref() != snap.Records[i].Ref() {
			t.Fatalf("record %d: %s, want %s", i, got.Records[i].Ref(), snap.Records[i].Ref())
		}
	}
	if _, ok := dst.View().Script("local"); ok {
		t.Fatal("replace restore kept a local record")
	}

	// Merge keeps local records.
	dst2, _ := newCatalog(t)
	update(t, dst2, func(tx *Tx) error { return tx.Put(&models.Script{ID: "local", Name: "local"}) })
	if err := dst2.Restore(ctx, snap, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := dst2.View().Script("local"); !ok {
		t.Fatal("merge restore dropped a local record")
	}
	if _, ok := dst2.View().Response("r1"); !ok {
		t.Fatal("merge restore missed a snapshot record")
	}
	// Default AI scenarios share names but not IDs; merging must not
	// duplicate them.
	if n := len(dst2.View().AIScenarios()); n != 3 {
		t.Fatalf("got %d AI scenarios after merge, want 3", n)
	}
}

func TestRestoreWithoutDefaultTag(t *testing.T) {
	src, _ := newCatalog(t)
	addSpec(t, src, "s1")
	get := opID(t, src.View(), "s1", "GET", "/pets")
	update(t, src, func(tx *Tx) error { return tx.Put(&models.ResponseConfig{ID: "r", OperationID: get}) })
	snap := mustSnapshot(t, src)
	var filtered Snapshot
	for _, r := range snap.Records {
		if r.Kind != models.KindTag {
			filtered.Records = append(filtered.Records, r)
		}
	}
	dst, _ := newCatalog(t)
	if err := dst.Restore(ctx, &filtered, true); err != nil {
		t.Fatalf("restore without tags: %v", err)
	}
	if _, ok := dst.View().Tag(models.DefaultTagName); !ok {
		t.Fatal("default tag missing after restore")
	}
}

func TestInvalidRestoreChangesNothing(t *testing.T) {
	c, b := newCatalog(t)
	update(t, c, func(tx *Tx) error { return tx.Put(&models.Script{ID: "sc", Name: "kept"}) })
	before := backendRefs(t, b)
	snap := &Snapshot{Records: []storage.Record{
		{Kind: models.KindScript, ID: "new", Rev: 1, Data: []byte(`{"id":"new","name":"n"}`)},
		{Kind: models.KindResponse, ID: "r", Rev: 1, Data: []byte(`{"id":"r","operationId":"missing"}`)},
	}}
	err := c.Restore(ctx, snap, true)
	var re *RestoreError
	if !errors.As(err, &re) || !errors.Is(err, ErrInvalid) || len(re.Problems) != 1 {
		t.Fatalf("Restore error = %v", err)
	}
	after := backendRefs(t, b)
	if len(after) != len(before) {
		t.Fatal("invalid restore changed the backend")
	}
	if _, ok := c.View().Script("new"); ok {
		t.Fatal("invalid restore published records")
	}
}

// ---- remote changes ----

type watchBackend struct {
	*storage.MemoryBackend
	changes chan storage.Change
}

func (w *watchBackend) Watch(ctx context.Context, fn func(storage.Change)) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ch := <-w.changes:
			fn(ch)
		}
	}
}

func TestRemoteChangesApplied(t *testing.T) {
	wb := &watchBackend{MemoryBackend: storage.NewMemoryBackend(), changes: make(chan storage.Change)}
	c := open(t, wb)
	update(t, c, func(tx *Tx) error { return tx.Put(&models.Script{ID: "local", Name: "l"}) })

	events := make(chan ChangeSet, 4)
	c.OnChange(func(cs ChangeSet) { events <- cs })
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error)
	go func() { done <- c.Run(runCtx) }()

	localRec, _ := encode(mustScript(t, c, "local"))
	wb.changes <- storage.Change{
		Put: []storage.Record{
			localRec, // echo of our own commit: skipped
			{Kind: models.KindScript, ID: "remote", Rev: 1, Data: []byte(`{"id":"remote","name":"r"}`)},
		},
	}
	select {
	case cs := <-events:
		if !cs.Remote || len(cs.Refs) != 1 || cs.Refs[0].ID != "remote" {
			t.Fatalf("change set %+v", cs)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("remote change not applied")
	}
	if _, ok := c.View().Script("remote"); !ok {
		t.Fatal("remote record not visible")
	}

	wb.changes <- storage.Change{Delete: []storage.RecordRef{{Kind: models.KindScript, ID: "remote"}}}
	<-events
	if _, ok := c.View().Script("remote"); ok {
		t.Fatal("remote delete not applied")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestRunWithoutWatchReturns(t *testing.T) {
	c, _ := newCatalog(t)
	if err := c.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

func mustScript(t *testing.T, c *Catalog, id string) *models.Script {
	t.Helper()
	s, ok := c.View().Script(id)
	if !ok {
		t.Fatalf("script %s missing", id)
	}
	return s
}

// racingBackend lets another instance seed the shared backend between this
// instance's Load and its first Commit, as when several replicas start
// together on an empty database.
type racingBackend struct {
	*storage.MemoryBackend
	t     *testing.T
	raced bool
}

func (r *racingBackend) Commit(ctx context.Context, m []storage.Mutation) error {
	if !r.raced {
		r.raced = true
		open(r.t, r.MemoryBackend)
	}
	return r.MemoryBackend.Commit(ctx, m)
}

func TestOpenRacingAnotherInstanceSeedsOnce(t *testing.T) {
	rb := &racingBackend{MemoryBackend: storage.NewMemoryBackend(), t: t}
	c := open(t, rb)
	if got, want := len(c.View().AIScenarios()), len(models.DefaultAIScenarios()); got != want {
		t.Errorf("%d AI scenarios, want %d", got, want)
	}
	if _, ok := c.View().Tag(models.DefaultTagName); !ok {
		t.Error("default tag missing")
	}
	recs, err := rb.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := 1 + len(models.DefaultAIScenarios()); len(recs) != want {
		t.Errorf("backend holds %d records, want %d", len(recs), want)
	}
}

// Put writes the stored values back into the caller's entity. It must give
// the entity fresh maps rather than writing into the ones it holds, which the
// caller may share (the proxy recorder shares response headers with the
// response being served).
func TestPutDoesNotWriteIntoCallerMaps(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s")
	op := opID(t, c.View(), "s", "GET", "/pets")
	shared := map[string]string{"A": "1"}
	cfg := &models.ResponseConfig{ID: "r", OperationID: op, Name: "r", StatusCode: 200, Headers: shared}
	update(t, c, func(tx *Tx) error { return tx.Put(cfg) })

	cfg.Headers["B"] = "2"
	if len(shared) != 1 {
		t.Errorf("Put left the caller's shared map in cfg.Headers: %v", shared)
	}
	if got, _ := c.View().Response("r"); len(got.Headers) != 1 {
		t.Errorf("stored headers changed through the caller's map: %v", got.Headers)
	}
}
