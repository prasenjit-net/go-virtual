package catalog

import (
	"strings"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/parser"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// petsRenamed renames the path parameter of GET /pets/{id}, which changes
// the operation's ID.
const petsRenamed = `openapi: 3.0.0
info: {title: Pets, version: "1.2"}
paths:
  /pets:
    get:
      responses: {"200": {description: ok}}
    post:
      responses: {"201": {description: created}}
  /pets/{petId}:
    get:
      parameters: [{name: petId, in: path, required: true, schema: {type: string}}]
      responses: {"200": {description: ok}}
`

// attachAll puts one of everything on operation opID of spec s1: settings, a
// response with a response-scoped binding and mapping, and op-scoped
// binding, mapping and validation rule.
func attachAll(t *testing.T, c *Catalog, opID string) {
	t.Helper()
	update(t, c, func(tx *Tx) error {
		for _, e := range []models.Entity{
			&models.Script{ID: "sc", Name: "script"},
			&models.OperationSettings{ID: opID, SpecID: "s1", SignatureConfig: &models.SignatureConfig{}},
			&models.ResponseConfig{ID: "r1", OperationID: opID, StatusCode: 200},
			&models.ScriptBinding{ID: "b-op", ScriptID: "sc", OperationID: opID},
			&models.ScriptBinding{ID: "b-resp", ScriptID: "sc", ResponseConfigID: "r1"},
			&models.CollectionMapping{ID: "m-op", OperationID: opID},
			&models.CollectionMapping{ID: "m-resp", ResponseConfigID: "r1"},
			&models.ValidationRule{ID: "v-op", OperationID: opID},
			testMachine("sm", "s1", "machine"),
			testBinding("smb-op", "sm", models.Scope{OperationID: opID}, "op"),
			testBinding("smb-resp", "sm", models.Scope{ResponseConfigID: "r1"}, "resp"),
		} {
			if err := tx.Put(e); err != nil {
				return err
			}
		}
		return nil
	})
}

// assertAttached checks that everything attachAll created points at opID.
func assertAttached(t *testing.T, r Reader, opID string) {
	t.Helper()
	if got := r.Responses(opID); len(got) != 1 || got[0].ID != "r1" || got[0].SpecID != "s1" {
		t.Errorf("responses on %s = %+v, want r1", opID, got)
	}
	if _, ok := r.OperationSettings(opID); !ok {
		t.Errorf("no operation settings on %s", opID)
	}
	op := models.Scope{OperationID: opID}
	if got := r.Bindings(op); len(got) != 1 || got[0].ID != "b-op" {
		t.Errorf("bindings on %s = %+v", opID, got)
	}
	if got := r.Mappings(op); len(got) != 1 || got[0].ID != "m-op" {
		t.Errorf("mappings on %s = %+v", opID, got)
	}
	if got := r.Validations(op); len(got) != 1 || got[0].ID != "v-op" {
		t.Errorf("validations on %s = %+v", opID, got)
	}
	if got := r.StateMachineBindings(op); len(got) != 1 || got[0].ID != "smb-op" {
		t.Errorf("state machine bindings on %s = %+v", opID, got)
	}
	resp := models.Scope{ResponseConfigID: "r1"}
	if len(r.Bindings(resp)) != 1 || len(r.Mappings(resp)) != 1 || len(r.StateMachineBindings(resp)) != 1 {
		t.Errorf("response-scoped config not kept")
	}
}

// assertNothingOn checks that nothing points at opID any more.
func assertNothingOn(t *testing.T, r Reader, opID string) {
	t.Helper()
	op := models.Scope{OperationID: opID}
	if len(r.Responses(opID)) != 0 || len(r.Bindings(op)) != 0 || len(r.Mappings(op)) != 0 || len(r.Validations(op)) != 0 ||
		len(r.StateMachineBindings(op)) != 0 {
		t.Errorf("configuration left on %s", opID)
	}
	if _, ok := r.OperationSettings(opID); ok {
		t.Errorf("operation settings left on %s", opID)
	}
}

func TestReplaceSpecMovesRenamedOperation(t *testing.T) {
	c, b := newCatalog(t)
	addSpec(t, c, "s1")
	oldID := opID(t, c.View(), "s1", "GET", "/pets/{id}")
	attachAll(t, c, oldID)
	specRev := mustSpec(t, c.View(), "s1").Rev

	var newID string
	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.Content = petsRenamed
		newID = parser.OperationID("s1", "GET", "/pets/{petId}")
		if err := tx.ReplaceSpec(spec, map[string]string{oldID: newID}); err != nil {
			return err
		}
		if spec.Rev != specRev+1 {
			t.Errorf("spec rev = %d, want %d", spec.Rev, specRev+1)
		}
		return nil
	})

	v := c.View()
	if _, ok := v.Operation(newID); !ok {
		t.Fatalf("operation %s not derived from the new content", newID)
	}
	assertAttached(t, v, newID)
	assertNothingOn(t, v, oldID)

	// The stored records load again: every rule holds after a restart.
	reopened := open(t, b)
	assertAttached(t, reopened.View(), newID)
	if p := reopened.LoadProblems(); len(p) != 0 {
		t.Fatalf("load problems: %v", p)
	}
	if _, ok := backendRefs(t, b)[storage.RecordRef{Kind: models.KindOperationSettings, ID: oldID}]; ok {
		t.Error("old operation settings still stored")
	}
}

func TestReplaceSpecIsAllOrNothing(t *testing.T) {
	c, b := newCatalog(t)
	addSpec(t, c, "s1")
	oldID := opID(t, c.View(), "s1", "GET", "/pets/{id}")
	getPets := opID(t, c.View(), "s1", "GET", "/pets")
	attachAll(t, c, oldID)
	before := backendRefs(t, b)

	cases := []struct {
		name  string
		moves map[string]string
		want  string
	}{
		{"no move", nil, "GET /pets/{id}"},
		{"source still in the spec", map[string]string{getPets: parser.OperationID("s1", "GET", "/pets/{petId}")}, "still in the spec"},
		{"unknown target", map[string]string{oldID: "nope"}, "not an operation of the spec"},
		{"unknown source", map[string]string{"nope": getPets}, "not an operation of the spec"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := c.Update(ctx, func(tx *Tx) error {
				spec, _ := tx.Spec("s1")
				spec.Content = petsRenamed
				return tx.ReplaceSpec(spec, tc.moves)
			})
			mustErr(t, err, ErrInvalid)
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q should mention %q", err, tc.want)
			}
		})
	}

	// A stale revision is a conflict.
	stale := mustSpec(t, c.View(), "s1")
	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.Name = "renamed"
		return tx.Put(spec)
	})
	before = backendRefs(t, b)
	mustErr(t, c.Update(ctx, func(tx *Tx) error {
		spec := clone(stale)
		spec.Content = petsRenamed
		return tx.ReplaceSpec(spec, map[string]string{oldID: parser.OperationID("s1", "GET", "/pets/{petId}")})
	}), ErrConflict)

	after := backendRefs(t, b)
	if len(after) != len(before) {
		t.Fatalf("records changed: %d before, %d after", len(before), len(after))
	}
	for r, rev := range before {
		if after[r] != rev {
			t.Errorf("%s changed from rev %d to %d", r, rev, after[r])
		}
	}
	assertAttached(t, c.View(), oldID)
}

func TestReplaceSpecKeepsTargetSettings(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	post := opID(t, c.View(), "s1", "POST", "/pets")
	getPets := opID(t, c.View(), "s1", "GET", "/pets")
	update(t, c, func(tx *Tx) error {
		if err := tx.Put(&models.OperationSettings{ID: post, SpecID: "s1", SignatureConfig: &models.SignatureConfig{QueryParams: []string{"from"}}}); err != nil {
			return err
		}
		return tx.Put(&models.OperationSettings{ID: getPets, SpecID: "s1", SignatureConfig: &models.SignatureConfig{QueryParams: []string{"to"}}})
	})
	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.Content = petsWithoutPost
		return tx.ReplaceSpec(spec, map[string]string{post: getPets})
	})
	set, ok := c.View().OperationSettings(getPets)
	if !ok || len(set.SignatureConfig.QueryParams) != 1 || set.SignatureConfig.QueryParams[0] != "to" {
		t.Fatalf("target settings = %+v, want the target's own", set)
	}
	if _, ok := c.View().OperationSettings(post); ok {
		t.Error("source settings kept")
	}
}

func TestOrphanKeepsConfiguration(t *testing.T) {
	c, b := newCatalog(t)
	addSpec(t, c, "s1")
	post := opID(t, c.View(), "s1", "POST", "/pets")
	update(t, c, func(tx *Tx) error {
		return tx.Put(&models.ResponseConfig{ID: "r1", OperationID: post, StatusCode: 201})
	})

	// Removing POST /pets is fine while it is listed as an orphan.
	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.Content = petsWithoutPost
		spec.OrphanedOperations = []models.OrphanedOperation{{ID: post, Method: "post", Path: "/pets", OrphanedAt: time.Now()}}
		return tx.Put(spec)
	})
	v := c.View()
	if _, ok := v.Operation(post); ok {
		t.Error("an orphan is returned as an operation")
	}
	for _, op := range v.Operations("s1") {
		if op.ID == post {
			t.Error("an orphan is listed with the operations")
		}
	}
	o, specID, ok := v.Orphan(post)
	if !ok || specID != "s1" || o.Method != "POST" {
		t.Fatalf("Orphan = %+v, %q, %v", o, specID, ok)
	}
	if got := v.Responses(post); len(got) != 1 || got[0].SpecID != "s1" {
		t.Fatalf("orphan responses = %+v", got)
	}

	// Configuration can still be added to an orphan, and it loads again.
	update(t, c, func(tx *Tx) error {
		return tx.Put(&models.ValidationRule{ID: "v1", OperationID: post})
	})
	reopened := open(t, b)
	if len(reopened.View().Responses(post)) != 1 {
		t.Fatal("orphan configuration lost on reload")
	}

	// Dropping the orphan while it has configuration is refused.
	err := c.Update(ctx, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.OrphanedOperations = nil
		return tx.Put(spec)
	})
	mustErr(t, err, ErrInvalid)
	if !strings.Contains(err.Error(), "POST /pets") {
		t.Errorf("error should name the orphan: %v", err)
	}

	// Listing an orphan that the content still has is refused.
	mustErr(t, c.Update(ctx, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.Content = petsYAML
		return tx.Put(spec)
	}), ErrInvalid)

	// Bringing the operation back restores it with its configuration.
	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.Content = petsYAML
		spec.OrphanedOperations = nil
		return tx.Put(spec)
	})
	if _, ok := c.View().Operation(post); !ok || len(c.View().Responses(post)) != 1 {
		t.Fatal("operation not restored with its configuration")
	}
}

func TestOrphanRules(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	addSpec(t, c, "s2")
	otherOp := opID(t, c.View(), "s2", "GET", "/pets")
	cases := []struct {
		name    string
		orphans []models.OrphanedOperation
	}{
		{"empty id", []models.OrphanedOperation{{ID: "", Method: "GET", Path: "/x"}}},
		{"no method", []models.OrphanedOperation{{ID: "o1", Path: "/x"}}},
		{"no path", []models.OrphanedOperation{{ID: "o1", Method: "GET"}}},
		{"duplicate", []models.OrphanedOperation{{ID: "o1", Method: "GET", Path: "/x"}, {ID: "o1", Method: "GET", Path: "/y"}}},
		{"another spec's operation", []models.OrphanedOperation{{ID: otherOp, Method: "GET", Path: "/pets"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mustErr(t, c.Update(ctx, func(tx *Tx) error {
				spec, _ := tx.Spec("s1")
				spec.OrphanedOperations = tc.orphans
				return tx.Put(spec)
			}), ErrInvalid)
		})
	}

	// Configuration cannot point at another spec's orphan through settings.
	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.OrphanedOperations = []models.OrphanedOperation{{ID: "o1", Method: "GET", Path: "/gone"}}
		return tx.Put(spec)
	})
	mustErr(t, c.Update(ctx, func(tx *Tx) error {
		return tx.Put(&models.OperationSettings{ID: "o1", SpecID: "s2"})
	}), ErrInvalid)
	update(t, c, func(tx *Tx) error {
		return tx.Put(&models.OperationSettings{ID: "o1", SpecID: "s1"})
	})
}

func TestReattachOrphan(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.OrphanedOperations = []models.OrphanedOperation{{ID: "o1", Method: "GET", Path: "/gone"}}
		return tx.Put(spec)
	})
	attachAll(t, c, "o1")
	target := opID(t, c.View(), "s1", "GET", "/pets")

	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.OrphanedOperations = nil
		return tx.ReplaceSpec(spec, map[string]string{"o1": target})
	})
	v := c.View()
	assertAttached(t, v, target)
	assertNothingOn(t, v, "o1")
	if _, _, ok := v.Orphan("o1"); ok {
		t.Error("orphan still listed")
	}
}

func TestDeleteOperationConfig(t *testing.T) {
	c, b := newCatalog(t)
	addSpec(t, c, "s1")
	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.OrphanedOperations = []models.OrphanedOperation{{ID: "o1", Method: "GET", Path: "/gone"}}
		return tx.Put(spec)
	})
	attachAll(t, c, "o1")

	mustErr(t, c.Update(ctx, func(tx *Tx) error { return tx.DeleteOperationConfig("nope") }), ErrNotFound)

	// Delete the orphan's configuration and the orphan in one transaction.
	update(t, c, func(tx *Tx) error {
		if err := tx.DeleteOperationConfig("o1"); err != nil {
			return err
		}
		spec, _ := tx.Spec("s1")
		spec.OrphanedOperations = nil
		return tx.Put(spec)
	})
	v := c.View()
	assertNothingOn(t, v, "o1")
	if _, ok := v.Mapping("m-resp"); ok {
		t.Error("response-scoped mapping of a deleted response kept")
	}
	if _, ok := v.Script("sc"); !ok {
		t.Error("the script itself was deleted")
	}
	if _, ok := v.StateMachine("sm"); !ok {
		t.Error("the state machine itself was deleted")
	}
	stored := backendRefs(t, b)
	for _, r := range []storage.RecordRef{
		{Kind: models.KindResponse, ID: "r1"},
		{Kind: models.KindOperationSettings, ID: "o1"},
		{Kind: models.KindScriptBinding, ID: "b-resp"},
		{Kind: models.KindValidationRule, ID: "v-op"},
		{Kind: models.KindStateMachineBinding, ID: "smb-op"},
		{Kind: models.KindStateMachineBinding, ID: "smb-resp"},
	} {
		if _, ok := stored[r]; ok {
			t.Errorf("%s still stored", r)
		}
	}
}

func TestDeleteSpecCascadesThroughOrphans(t *testing.T) {
	c, b := newCatalog(t)
	addSpec(t, c, "s1")
	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.OrphanedOperations = []models.OrphanedOperation{{ID: "o1", Method: "GET", Path: "/gone"}}
		return tx.Put(spec)
	})
	attachAll(t, c, "o1")
	update(t, c, func(tx *Tx) error { return tx.Delete(models.KindSpec, "s1") })
	for r := range backendRefs(t, b) {
		switch r.Kind {
		case models.KindSpec, models.KindResponse, models.KindOperationSettings,
			models.KindScriptBinding, models.KindCollectionMapping, models.KindValidationRule,
			models.KindStateMachine, models.KindStateMachineBinding:
			t.Errorf("%s still stored", r)
		}
	}
}

func TestSnapshotRestoreKeepsOrphans(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.OrphanedOperations = []models.OrphanedOperation{{ID: "o1", Method: "GET", Path: "/gone"}}
		return tx.Put(spec)
	})
	attachAll(t, c, "o1")
	snap := mustSnapshot(t, c)

	other, _ := newCatalog(t)
	if err := other.Restore(ctx, snap, true); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	assertAttached(t, other.View(), "o1")
	if _, _, ok := other.View().Orphan("o1"); !ok {
		t.Fatal("orphan not restored")
	}
}

func mustSpec(t *testing.T, r Reader, id string) *models.Spec {
	t.Helper()
	s, ok := r.Spec(id)
	if !ok {
		t.Fatalf("no spec %s", id)
	}
	return s
}

func TestReplaceSpecReloadsFromFileBackend(t *testing.T) {
	dir := t.TempDir()
	fb, err := storage.OpenFileBackend(dir, storage.FileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := open(t, fb)
	addSpec(t, c, "s1")
	oldID := opID(t, c.View(), "s1", "GET", "/pets/{id}")
	post := opID(t, c.View(), "s1", "POST", "/pets")
	attachAll(t, c, oldID)
	update(t, c, func(tx *Tx) error {
		return tx.Put(&models.ResponseConfig{ID: "r-post", OperationID: post, StatusCode: 201})
	})

	// Rename GET /pets/{id} and orphan POST /pets in one change.
	newID := parser.OperationID("s1", "GET", "/pets/{petId}")
	update(t, c, func(tx *Tx) error {
		spec, _ := tx.Spec("s1")
		spec.Content = strings.Replace(petsRenamed, "    post:\n      responses: {\"201\": {description: created}}\n", "", 1)
		spec.OrphanedOperations = []models.OrphanedOperation{{ID: post, Method: "POST", Path: "/pets"}}
		return tx.ReplaceSpec(spec, map[string]string{oldID: newID})
	})
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}

	fb, err = storage.OpenFileBackend(dir, storage.FileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	reopened := open(t, fb)
	defer reopened.Close()
	v := reopened.View()
	assertAttached(t, v, newID)
	assertNothingOn(t, v, oldID)
	if _, ok := v.Operation(post); ok {
		t.Error("POST /pets is still an operation")
	}
	if got := v.Responses(post); len(got) != 1 || got[0].ID != "r-post" {
		t.Errorf("orphan responses = %+v", got)
	}
}
