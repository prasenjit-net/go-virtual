package archive

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/store"
)

// restoreStates refuses instances it cannot place, and skips expired ones,
// without deleting anything for them.
func TestRestoreStatesChecks(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	err := cat.Update(context.Background(), func(tx *catalog.Tx) error {
		if err := tx.Put(&models.Spec{ID: "sp", Name: "S", Enabled: true,
			Content: catalogtest.SpecContent(&models.Operation{Method: "GET", Path: "/x"})}); err != nil {
			return err
		}
		for _, m := range []*models.StateMachine{
			{ID: "g", Visibility: models.StateMachineGlobal},
			{ID: "s", Visibility: models.StateMachineSession},
		} {
			m.SpecID, m.Name, m.InitialState, m.Enabled = "sp", m.ID, "a", true
			m.States = []models.MachineState{{Name: "a"}}
			if err := tx.Put(m); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	enc := func(inst *models.StateInstance) []byte {
		b, err := json.Marshal(inst)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	past := time.Now().Add(-time.Hour)
	files := map[string][]byte{
		"states/a/bad.json":     []byte("{"),
		"states/a/empty.json":   enc(&models.StateInstance{MachineID: "g", Scope: models.StateScopeGlobal}),
		"states/a/session.json": enc(&models.StateInstance{MachineID: "g", Scope: models.SessionStateScope("x"), Key: "k", State: "a", Version: 1}),
		"states/a/unknown.json": enc(&models.StateInstance{MachineID: "nope", Scope: models.StateScopeGlobal, Key: "k", State: "a", Version: 1}),
		"states/a/smach.json":   enc(&models.StateInstance{MachineID: "s", Scope: models.StateScopeGlobal, Key: "k", State: "a", Version: 1}),
		"states/a/expired.json": enc(&models.StateInstance{MachineID: "g", Scope: models.StateScopeGlobal, Key: "old", State: "a", Version: 1, ExpiresAt: &past}),
		"states/a/notes.txt":    []byte("ignored"),
	}
	sb := store.NewMemoryStateBackend()
	kept := &models.StateInstance{MachineID: "g", Scope: models.StateScopeGlobal, Key: "kept", State: "a", Version: 1}
	if err := sb.CompareAndSwap(kept, 0); err != nil {
		t.Fatal(err)
	}

	result := &RestoreResult{Created: map[string]int{}}
	errs := restoreStates(files, false, cat.View(), sb, result)
	got := map[string]string{}
	for _, e := range errs {
		got[e.Path] = e.Message
	}
	want := map[string]string{
		"states/a/bad.json":     "unexpected end of JSON input",
		"states/a/empty.json":   "not a state machine instance",
		"states/a/session.json": "machine g keeps global instances here",
		"states/a/unknown.json": "no machine nope",
		"states/a/smach.json":   "machine s keeps seed instances here",
	}
	for path, msg := range want {
		if !strings.Contains(got[path], msg) {
			t.Errorf("%s: error %q, want %q", path, got[path], msg)
		}
	}
	if len(errs) != len(want) {
		t.Errorf("errors = %+v", errs)
	}
	if result.Created["stateInstances"] != 0 {
		t.Errorf("created %d instances", result.Created["stateInstances"])
	}
	// Nothing was restored for machine g, so its instances stay.
	if _, ok, _ := sb.Get("g", models.StateScopeGlobal, "kept"); !ok {
		t.Error("an instance was deleted for an archive entry that was skipped")
	}
}

// deleteScope empties a machine's scope across several pages.
func TestDeleteScopePages(t *testing.T) {
	sb := store.NewMemoryStateBackend()
	for i := 0; i < store.MaxStateListLimit+5; i++ {
		inst := &models.StateInstance{MachineID: "g", Scope: models.StateScopeGlobal, Key: "k" + strconv.Itoa(i), State: "a", Version: 1}
		if err := sb.CompareAndSwap(inst, 0); err != nil {
			t.Fatal(err)
		}
	}
	session := &models.StateInstance{MachineID: "g", Scope: models.SessionStateScope("x"), Key: "k", State: "a", Version: 1}
	if err := sb.CompareAndSwap(session, 0); err != nil {
		t.Fatal(err)
	}
	if err := deleteScope(sb, "g", models.StateScopeGlobal); err != nil {
		t.Fatal(err)
	}
	counts, err := sb.CountByState("g", models.StateScopeGlobal)
	if err != nil {
		t.Fatal(err)
	}
	if counts["a"] != 0 {
		t.Errorf("%d global instances left", counts["a"])
	}
	if _, ok, _ := sb.Get("g", session.Scope, "k"); !ok {
		t.Error("the session instance was deleted")
	}
}
