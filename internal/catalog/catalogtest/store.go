package catalogtest

import (
	"context"
	"fmt"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// Store is a record-at-a-time view of a catalog, for setting up and checking
// tests. Each write is one catalog transaction; reads return private copies
// that a test may change and write back. Production code uses the catalog
// directly.
//
// Operations are derived from spec content, so the operation methods manage
// only operation settings (the signature config).
type Store struct {
	c *catalog.Catalog
}

// NewStore returns a Store on a fresh in-memory catalog.
func NewStore(t testing.TB) *Store {
	t.Helper()
	return Wrap(NewCatalog(t))
}

// Wrap returns a Store on c.
func Wrap(c *catalog.Catalog) *Store { return &Store{c: c} }

// Catalog returns the wrapped catalog.
func (s *Store) Catalog() *catalog.Catalog { return s.c }

// Close closes the catalog and its backend.
func (s *Store) Close() error { return s.c.Close() }

func (s *Store) update(fn func(tx *catalog.Tx) error) error {
	return s.c.Update(context.Background(), fn)
}

// Insert stores new entities, in one transaction.
func (s *Store) Insert(es ...models.Entity) error {
	return s.update(func(tx *catalog.Tx) error {
		for _, e := range es {
			if err := tx.Insert(e); err != nil {
				return err
			}
		}
		return nil
	})
}

// put replaces an entity that must exist.
func (s *Store) put(e models.Entity) error {
	return s.update(func(tx *catalog.Tx) error {
		if !exists(tx, e.EntityKind(), e.EntityID()) {
			return notFound(e.EntityKind(), e.EntityID())
		}
		return tx.Put(e)
	})
}

func (s *Store) delete(kind models.Kind, id string) error {
	return s.update(func(tx *catalog.Tx) error { return tx.Delete(kind, id) })
}

func notFound(kind models.Kind, id string) error {
	return fmt.Errorf("%w: %s/%s", catalog.ErrNotFound, kind, id)
}

func get[T any](v *T, ok bool, kind models.Kind, id string) (*T, error) {
	if !ok {
		return nil, notFound(kind, id)
	}
	return v, nil
}

func exists(r catalog.Reader, kind models.Kind, id string) bool {
	var ok bool
	switch kind {
	case models.KindSpec:
		_, ok = r.Spec(id)
	case models.KindOperationSettings:
		_, ok = r.OperationSettings(id)
	case models.KindResponse:
		_, ok = r.Response(id)
	case models.KindScript:
		_, ok = r.Script(id)
	case models.KindScriptBinding:
		_, ok = r.Binding(id)
	case models.KindCollectionMapping:
		_, ok = r.Mapping(id)
	case models.KindValidationRule:
		_, ok = r.Validation(id)
	case models.KindTag:
		_, ok = r.Tag(id)
	case models.KindAIScenario:
		_, ok = r.AIScenario(id)
	case models.KindStateMachine:
		_, ok = r.StateMachine(id)
	case models.KindStateMachineBinding:
		_, ok = r.StateMachineBinding(id)
	}
	return ok
}

// ── specs ──

func (s *Store) CreateSpec(spec *models.Spec) error { return s.Insert(spec) }
func (s *Store) UpdateSpec(spec *models.Spec) error { return s.put(spec) }
func (s *Store) DeleteSpec(id string) error         { return s.delete(models.KindSpec, id) }

func (s *Store) GetSpec(id string) (*models.Spec, error) {
	v, ok := s.c.CopyView().Spec(id)
	return get(v, ok, models.KindSpec, id)
}

func (s *Store) GetAllSpecs() ([]*models.Spec, error) { return s.c.CopyView().Specs(), nil }

// ── tags ──

func (s *Store) CreateTag(tag *models.Tag) error { return s.Insert(tag) }

func (s *Store) GetTag(name string) (*models.Tag, error) {
	v, ok := s.c.CopyView().Tag(name)
	return get(v, ok, models.KindTag, name)
}

// UpdateTag renames the tag when the name changes, moving every response and
// spec that uses it, and stores the other fields.
func (s *Store) UpdateTag(oldName string, tag *models.Tag) error {
	return s.update(func(tx *catalog.Tx) error {
		if _, ok := tx.Tag(oldName); !ok {
			return notFound(models.KindTag, oldName)
		}
		if oldName != tag.Name {
			if err := tx.RenameTag(oldName, tag.Name); err != nil {
				return err
			}
			tag.Rev = 0
		}
		return tx.Put(tag)
	})
}

// ── operations ──

// CreateOperation stores op's settings; op must be one the spec defines.
func (s *Store) CreateOperation(op *models.Operation) error { return s.UpdateOperation(op) }

func (s *Store) GetOperation(id string) (*models.Operation, error) {
	v, ok := s.c.CopyView().Operation(id)
	return get(v, ok, "operation", id)
}

func (s *Store) GetOperationsBySpec(specID string) ([]*models.Operation, error) {
	return s.c.CopyView().Operations(specID), nil
}

func (s *Store) GetAllOperations() ([]*models.Operation, error) {
	v := s.c.CopyView()
	var out []*models.Operation
	for _, spec := range v.Specs() {
		out = append(out, v.Operations(spec.ID)...)
	}
	return out, nil
}

// UpdateOperation stores op's signature config, the only stored part of an
// operation, or removes the settings when it is nil.
func (s *Store) UpdateOperation(op *models.Operation) error {
	return s.update(func(tx *catalog.Tx) error {
		cur, ok := tx.Operation(op.ID)
		if !ok || cur.SpecID != op.SpecID {
			return fmt.Errorf("%w: operation %s (%s %s) is not defined by the content of spec %q",
				catalog.ErrInvalid, op.ID, op.Method, op.Path, op.SpecID)
		}
		_, hasSettings := tx.OperationSettings(op.ID)
		switch {
		case op.SignatureConfig != nil:
			return tx.Put(&models.OperationSettings{ID: op.ID, SpecID: op.SpecID, SignatureConfig: op.SignatureConfig})
		case hasSettings:
			return tx.Delete(models.KindOperationSettings, op.ID)
		}
		return nil
	})
}

// DeleteOperation removes the operation's settings.
func (s *Store) DeleteOperation(id string) error {
	return s.update(func(tx *catalog.Tx) error {
		if _, ok := tx.OperationSettings(id); ok {
			return tx.Delete(models.KindOperationSettings, id)
		}
		return nil
	})
}

// ── responses ──

func (s *Store) CreateResponseConfig(cfg *models.ResponseConfig) error { return s.Insert(cfg) }
func (s *Store) UpdateResponseConfig(cfg *models.ResponseConfig) error { return s.put(cfg) }

func (s *Store) GetResponseConfig(id string) (*models.ResponseConfig, error) {
	v, ok := s.c.CopyView().Response(id)
	return get(v, ok, models.KindResponse, id)
}

func (s *Store) GetResponseConfigsByOperation(opID string) ([]*models.ResponseConfig, error) {
	return s.c.CopyView().Responses(opID), nil
}

// DeleteResponseConfigsByOperation deletes the operation's responses.
func (s *Store) DeleteResponseConfigsByOperation(opID string) error {
	return s.update(func(tx *catalog.Tx) error {
		for _, r := range tx.Responses(opID) {
			if err := tx.Delete(models.KindResponse, r.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// ── scripts and bindings ──

func (s *Store) CreateScript(script *models.Script) error { return s.Insert(script) }
func (s *Store) DeleteScript(id string) error             { return s.delete(models.KindScript, id) }

func (s *Store) GetScript(id string) (*models.Script, error) {
	v, ok := s.c.CopyView().Script(id)
	return get(v, ok, models.KindScript, id)
}

func (s *Store) CreateScriptBinding(b *models.ScriptBinding) error { return s.Insert(b) }

func (s *Store) GetScriptBindings(operationID string) ([]*models.ScriptBinding, error) {
	return s.c.CopyView().Bindings(models.OperationScope(operationID)), nil
}

func (s *Store) GetSpecScriptBindings(specID string) ([]*models.ScriptBinding, error) {
	return s.c.CopyView().Bindings(models.SpecScope(specID)), nil
}

func (s *Store) GetResponseScriptBindings(responseConfigID string) ([]*models.ScriptBinding, error) {
	return s.c.CopyView().Bindings(models.ResponseScope(responseConfigID)), nil
}

// ── collection mappings and validation rules ──

func (s *Store) CreateCollectionMapping(m *models.CollectionMapping) error { return s.Insert(m) }

func (s *Store) GetCollectionMapping(id string) (*models.CollectionMapping, error) {
	v, ok := s.c.CopyView().Mapping(id)
	return get(v, ok, models.KindCollectionMapping, id)
}

// CreateValidationRule stores rule and returns a copy of what was stored.
func (s *Store) CreateValidationRule(rule *models.ValidationRule) (*models.ValidationRule, error) {
	if err := s.Insert(rule); err != nil {
		return nil, err
	}
	return s.GetValidationRule(rule.ID)
}

func (s *Store) GetValidationRule(id string) (*models.ValidationRule, error) {
	v, ok := s.c.CopyView().Validation(id)
	return get(v, ok, models.KindValidationRule, id)
}

// ── AI scenarios ──

func (s *Store) CreateAIScenario(a *models.AIScenario) error { return s.Insert(a) }
func (s *Store) UpdateAIScenario(a *models.AIScenario) error { return s.put(a) }

func (s *Store) ListAIScenarios() ([]*models.AIScenario, error) {
	return s.c.CopyView().AIScenarios(), nil
}
