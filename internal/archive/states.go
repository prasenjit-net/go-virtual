package archive

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/store"
)

// statesDir is the archive folder of state machine instances. Its files use
// the file backend's layout (store.StateFilePath).
const statesDir = "states/"

// archivedScope returns the scope of a machine's archived instances: its
// instances for a global machine, its seeds for a session machine.
func archivedScope(m *models.StateMachine) string {
	if m.Visibility == models.StateMachineGlobal {
		return models.StateScopeGlobal
	}
	return models.StateScopeSeed
}

// machinesByID returns the machines of every spec in the catalog.
func machinesByID(view catalog.Reader) map[string]*models.StateMachine {
	out := map[string]*models.StateMachine{}
	for _, spec := range view.Specs() {
		for _, m := range view.StateMachines(spec.ID) {
			out[m.ID] = m
		}
	}
	return out
}

// archivedInstances lists the live instances of global machines and the
// seeds of session machines, ordered by machine ID, then by key. Session
// instances belong to a client's session and are not archived.
func archivedInstances(view catalog.Reader, sb store.StateBackend) ([]*models.StateInstance, error) {
	machines := machinesByID(view)
	ids := make([]string, 0, len(machines))
	for id := range machines {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var out []*models.StateInstance
	for _, id := range ids {
		filter := store.StateFilter{Scope: archivedScope(machines[id])}
		cursor := ""
		for {
			page, next, err := sb.List(id, filter, cursor, store.MaxStateListLimit)
			if err != nil {
				return nil, fmt.Errorf("archive: list instances of machine %s: %w", id, err)
			}
			out = append(out, page...)
			if next == "" {
				break
			}
			cursor = next
		}
	}
	return out, nil
}

// addStates writes each archived instance to the archive and returns how many
// it wrote.
func addStates(view catalog.Reader, sb store.StateBackend, add func(name string, data []byte) error) (int, error) {
	insts, err := archivedInstances(view, sb)
	if err != nil {
		return 0, err
	}
	for _, inst := range insts {
		data, err := json.MarshalIndent(inst, "", "  ")
		if err != nil {
			return 0, fmt.Errorf("archive: marshal instance %s of machine %s: %w", inst.Key, inst.MachineID, err)
		}
		if err := add(store.StateFilePath(inst.MachineID, inst.Scope, inst.Key), data); err != nil {
			return 0, err
		}
	}
	return len(insts), nil
}

// restoreStates replaces global instances and seeds with the archive's.
// With wipe, every global instance and seed goes first; without, only those
// of the machines the archive holds instances for. An instance is restored
// only if its scope fits its machine in the restored catalog: global for a
// global machine, seed for a session one. Session instances are never
// touched.
func restoreStates(files map[string][]byte, wipe bool, view catalog.Reader, sb store.StateBackend, result *RestoreResult) []RestoreError {
	var errs []RestoreError
	machines := machinesByID(view)
	now := time.Now()

	// Decode and check first, so that nothing is deleted for an instance
	// that cannot be restored.
	byMachine := map[string][]*models.StateInstance{}
	paths := map[*models.StateInstance]string{}
	for _, path := range sortedKeys(files) {
		if !strings.HasPrefix(path, statesDir) || !strings.HasSuffix(path, ".json") {
			continue
		}
		var inst models.StateInstance
		if err := json.Unmarshal(files[path], &inst); err != nil {
			errs = append(errs, RestoreError{Path: path, Message: err.Error()})
			continue
		}
		m := machines[inst.MachineID]
		switch {
		case inst.MachineID == "" || inst.Key == "" || inst.Version < 1:
			errs = append(errs, RestoreError{Path: path, Message: "not a state machine instance"})
			continue
		case m == nil:
			errs = append(errs, RestoreError{Path: path, Message: fmt.Sprintf("no machine %s", inst.MachineID)})
			continue
		case inst.Scope != archivedScope(m):
			errs = append(errs, RestoreError{Path: path, Message: fmt.Sprintf("machine %s keeps %s instances here, not %q", m.Name, archivedScope(m), inst.Scope)})
			continue
		case inst.ExpiresAt != nil && !inst.ExpiresAt.After(now):
			continue // expired since the archive was made
		}
		byMachine[inst.MachineID] = append(byMachine[inst.MachineID], &inst)
		paths[&inst] = path
	}

	// Remove what the archive replaces.
	if wipe {
		for _, scope := range []string{models.StateScopeGlobal, models.StateScopeSeed} {
			if err := sb.DeleteScope(scope); err != nil {
				return append(errs, RestoreError{Path: statesDir, Message: fmt.Sprintf("delete %s instances: %v", scope, err)})
			}
		}
	} else {
		ids := make([]string, 0, len(byMachine))
		for id := range byMachine {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			if err := deleteScope(sb, id, archivedScope(machines[id])); err != nil {
				errs = append(errs, RestoreError{Path: statesDir, Message: fmt.Sprintf("delete instances of machine %s: %v", id, err)})
				delete(byMachine, id)
			}
		}
	}

	ids := make([]string, 0, len(byMachine))
	for id := range byMachine {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		for _, inst := range byMachine[id] {
			if err := sb.CompareAndSwap(inst, 0); err != nil {
				errs = append(errs, RestoreError{Path: paths[inst], Message: fmt.Sprintf("store instance: %v", err)})
				continue
			}
			result.Created["stateInstances"]++
		}
	}
	return errs
}

// deleteScope removes every instance of one machine in one scope.
func deleteScope(sb store.StateBackend, machineID, scope string) error {
	filter := store.StateFilter{Scope: scope}
	for {
		// Deleting shifts the pages, so always read the first one.
		page, _, err := sb.List(machineID, filter, "", store.MaxStateListLimit)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		for _, inst := range page {
			if err := sb.Delete(inst.MachineID, inst.Scope, inst.Key); err != nil {
				return err
			}
		}
	}
}
