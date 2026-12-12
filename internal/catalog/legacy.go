package catalog

import (
	"context"
	"fmt"
	"sort"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// LegacyStore implements the old storage.Storage interface on top of the
// catalog, so the admin API and archives keep working while they move to the
// catalog directly. It is temporary: it goes away once nothing uses
// storage.Storage.
//
// Reads return private copies, as the old backends' callers expect to change
// what they read and write it back. Each write is one Update, so it is
// validated, cascades and is committed like any other catalog write.
//
// Operations are derived from spec content, so the operation methods only
// manage operation settings (the signature config): CreateOperation and
// UpdateOperation accept operations the spec content defines, and the
// delete methods remove their settings. Cascade methods (DeleteXBySpec and
// so on) delete what they name, although deleting the parent already
// cascades.
type LegacyStore struct {
	c *Catalog
}

var _ storage.Storage = (*LegacyStore)(nil)

// NewLegacyStore wraps c.
func NewLegacyStore(c *Catalog) *LegacyStore { return &LegacyStore{c: c} }

// Catalog returns the wrapped catalog.
func (l *LegacyStore) Catalog() *Catalog { return l.c }

func (l *LegacyStore) view() Reader { return reader{s: l.c.cur.Load(), copies: true} }

func (l *LegacyStore) update(fn func(tx *Tx) error) error {
	return l.c.Update(context.Background(), fn)
}

func get[T any](v *T, ok bool, kind models.Kind, id string) (*T, error) {
	if !ok {
		return nil, notFound(storage.RecordRef{Kind: kind, ID: id})
	}
	return v, nil
}

func (l *LegacyStore) insert(e models.Entity) error {
	return l.update(func(tx *Tx) error { return tx.Insert(e) })
}

// put replaces an entity that must exist.
func (l *LegacyStore) put(e models.Entity) error {
	return l.update(func(tx *Tx) error {
		if tx.s.get(e.EntityKind(), e.EntityID()) == nil {
			return notFound(storage.RecordRef{Kind: e.EntityKind(), ID: e.EntityID()})
		}
		return tx.Put(e)
	})
}

func (l *LegacyStore) delete(kind models.Kind, id string) error {
	return l.update(func(tx *Tx) error { return tx.Delete(kind, id) })
}

// deleteAll deletes every listed entity that still exists; a cascade from an
// earlier one may already have removed a later one.
func deleteAll[T models.Entity](l *LegacyStore, list func(tx *Tx) []T) error {
	return l.update(func(tx *Tx) error {
		for _, e := range list(tx) {
			if tx.s.get(e.EntityKind(), e.EntityID()) != nil {
				if err := tx.Delete(e.EntityKind(), e.EntityID()); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// --- specs ---

func (l *LegacyStore) CreateSpec(spec *models.Spec) error { return l.insert(spec) }

func (l *LegacyStore) GetSpec(id string) (*models.Spec, error) {
	v, ok := l.view().Spec(id)
	return get(v, ok, models.KindSpec, id)
}

func (l *LegacyStore) GetAllSpecs() ([]*models.Spec, error) { return l.view().Specs(), nil }

func (l *LegacyStore) GetEnabledSpecs() ([]*models.Spec, error) {
	var out []*models.Spec
	for _, s := range l.view().Specs() {
		if s.Enabled {
			out = append(out, s)
		}
	}
	return out, nil
}

func (l *LegacyStore) UpdateSpec(spec *models.Spec) error { return l.put(spec) }
func (l *LegacyStore) DeleteSpec(id string) error         { return l.delete(models.KindSpec, id) }

// --- tags ---

func (l *LegacyStore) ListTags() ([]*models.Tag, error) { return l.view().Tags(), nil }

func (l *LegacyStore) GetTag(name string) (*models.Tag, error) {
	v, ok := l.view().Tag(name)
	return get(v, ok, models.KindTag, name)
}

func (l *LegacyStore) CreateTag(tag *models.Tag) error { return l.insert(tag) }

// UpdateTag renames the tag when the name changes, moving every response
// and spec that uses it, and stores the other fields.
func (l *LegacyStore) UpdateTag(oldName string, tag *models.Tag) error {
	return l.update(func(tx *Tx) error {
		if _, ok := tx.Tag(oldName); !ok {
			return notFound(storage.RecordRef{Kind: models.KindTag, ID: oldName})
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

func (l *LegacyStore) DeleteTag(name string) error { return l.delete(models.KindTag, name) }

// --- operations ---

// CreateOperation stores op's settings. op must be one the spec content
// defines: operations cannot be created any other way.
func (l *LegacyStore) CreateOperation(op *models.Operation) error { return l.UpdateOperation(op) }

func (l *LegacyStore) GetOperation(id string) (*models.Operation, error) {
	v, ok := l.view().Operation(id)
	if !ok {
		return nil, fmt.Errorf("%w: operation %s", ErrNotFound, id)
	}
	return v, nil
}

func (l *LegacyStore) GetOperationsBySpec(specID string) ([]*models.Operation, error) {
	return l.view().Operations(specID), nil
}

func (l *LegacyStore) GetAllOperations() ([]*models.Operation, error) {
	v := l.view()
	var out []*models.Operation
	for _, s := range v.Specs() {
		out = append(out, v.Operations(s.ID)...)
	}
	return out, nil
}

// UpdateOperation stores op's signature config, the only stored part of an
// operation; everything else comes from the spec content.
func (l *LegacyStore) UpdateOperation(op *models.Operation) error {
	return l.update(func(tx *Tx) error {
		cur, ok := tx.Operation(op.ID)
		if !ok || cur.SpecID != op.SpecID {
			return invalidf("operation %s (%s %s) is not defined by the content of spec %q", op.ID, op.Method, op.Path, op.SpecID)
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

// DeleteOperation removes the operation's settings. The operation itself
// stays as long as the spec content defines it.
func (l *LegacyStore) DeleteOperation(id string) error {
	return l.update(func(tx *Tx) error {
		if _, ok := tx.OperationSettings(id); ok {
			return tx.Delete(models.KindOperationSettings, id)
		}
		return nil
	})
}

func (l *LegacyStore) DeleteOperationsBySpec(specID string) error {
	return deleteAll(l, func(tx *Tx) []*models.OperationSettings {
		var out []*models.OperationSettings
		for _, op := range tx.Operations(specID) {
			if s, ok := tx.OperationSettings(op.ID); ok {
				out = append(out, s)
			}
		}
		return out
	})
}

// --- responses ---

func (l *LegacyStore) CreateResponseConfig(cfg *models.ResponseConfig) error { return l.insert(cfg) }

func (l *LegacyStore) GetResponseConfig(id string) (*models.ResponseConfig, error) {
	v, ok := l.view().Response(id)
	return get(v, ok, models.KindResponse, id)
}

func (l *LegacyStore) GetResponseConfigsByOperation(opID string) ([]*models.ResponseConfig, error) {
	return l.view().Responses(opID), nil
}

func (l *LegacyStore) UpdateResponseConfig(cfg *models.ResponseConfig) error { return l.put(cfg) }

func (l *LegacyStore) DeleteResponseConfig(id string) error {
	return l.delete(models.KindResponse, id)
}

func (l *LegacyStore) DeleteResponseConfigsByOperation(opID string) error {
	return deleteAll(l, func(tx *Tx) []*models.ResponseConfig { return tx.Responses(opID) })
}

// --- scripts ---

func (l *LegacyStore) CreateScript(script *models.Script) error { return l.insert(script) }

func (l *LegacyStore) GetScript(id string) (*models.Script, error) {
	v, ok := l.view().Script(id)
	return get(v, ok, models.KindScript, id)
}

func (l *LegacyStore) GetAllScripts() ([]*models.Script, error) { return l.view().Scripts(), nil }
func (l *LegacyStore) UpdateScript(script *models.Script) error { return l.put(script) }
func (l *LegacyStore) DeleteScript(id string) error             { return l.delete(models.KindScript, id) }

// --- AI scenarios ---

func (l *LegacyStore) ListAIScenarios() ([]*models.AIScenario, error) {
	return l.view().AIScenarios(), nil
}

func (l *LegacyStore) GetAIScenario(id string) (*models.AIScenario, error) {
	v, ok := l.view().AIScenario(id)
	return get(v, ok, models.KindAIScenario, id)
}

func (l *LegacyStore) CreateAIScenario(s *models.AIScenario) error { return l.insert(s) }
func (l *LegacyStore) UpdateAIScenario(s *models.AIScenario) error { return l.put(s) }
func (l *LegacyStore) DeleteAIScenario(id string) error {
	return l.delete(models.KindAIScenario, id)
}

// --- script bindings ---

func (l *LegacyStore) GetScriptBindings(operationID string) ([]*models.ScriptBinding, error) {
	return l.view().Bindings(models.OperationScope(operationID)), nil
}

func (l *LegacyStore) GetSpecScriptBindings(specID string) ([]*models.ScriptBinding, error) {
	return l.view().Bindings(models.SpecScope(specID)), nil
}

func (l *LegacyStore) GetResponseScriptBindings(responseConfigID string) ([]*models.ScriptBinding, error) {
	return l.view().Bindings(models.ResponseScope(responseConfigID)), nil
}

func (l *LegacyStore) CreateScriptBinding(b *models.ScriptBinding) error { return l.insert(b) }
func (l *LegacyStore) UpdateScriptBinding(b *models.ScriptBinding) error { return l.put(b) }
func (l *LegacyStore) DeleteScriptBinding(id string) error {
	return l.delete(models.KindScriptBinding, id)
}

func (l *LegacyStore) DeleteScriptBindingsByScript(scriptID string) error {
	return deleteAll(l, func(tx *Tx) []*models.ScriptBinding {
		var out []*models.ScriptBinding
		for _, e := range tx.s.entities[models.KindScriptBinding] {
			if b := e.(*models.ScriptBinding); b.ScriptID == scriptID {
				out = append(out, b)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return out
	})
}

func (l *LegacyStore) DeleteScriptBindingsBySpec(specID string) error {
	return deleteAll(l, func(tx *Tx) []*models.ScriptBinding { return tx.Bindings(models.SpecScope(specID)) })
}

func (l *LegacyStore) DeleteScriptBindingsByResponse(responseConfigID string) error {
	return deleteAll(l, func(tx *Tx) []*models.ScriptBinding {
		return tx.Bindings(models.ResponseScope(responseConfigID))
	})
}

// --- collection mappings ---

func (l *LegacyStore) GetCollectionMappingsBySpec(specID string) ([]*models.CollectionMapping, error) {
	return l.view().Mappings(models.SpecScope(specID)), nil
}

func (l *LegacyStore) GetCollectionMappingsByOperation(operationID string) ([]*models.CollectionMapping, error) {
	return l.view().Mappings(models.OperationScope(operationID)), nil
}

func (l *LegacyStore) GetCollectionMappingsByResponse(responseConfigID string) ([]*models.CollectionMapping, error) {
	return l.view().Mappings(models.ResponseScope(responseConfigID)), nil
}

func (l *LegacyStore) GetCollectionMapping(id string) (*models.CollectionMapping, error) {
	v, ok := l.view().Mapping(id)
	return get(v, ok, models.KindCollectionMapping, id)
}

func (l *LegacyStore) CreateCollectionMapping(m *models.CollectionMapping) error { return l.insert(m) }
func (l *LegacyStore) UpdateCollectionMapping(m *models.CollectionMapping) error { return l.put(m) }
func (l *LegacyStore) DeleteCollectionMapping(id string) error {
	return l.delete(models.KindCollectionMapping, id)
}

func (l *LegacyStore) DeleteCollectionMappingsBySpec(specID string) error {
	return deleteAll(l, func(tx *Tx) []*models.CollectionMapping { return tx.Mappings(models.SpecScope(specID)) })
}

func (l *LegacyStore) DeleteCollectionMappingsByOperation(operationID string) error {
	return deleteAll(l, func(tx *Tx) []*models.CollectionMapping {
		return tx.Mappings(models.OperationScope(operationID))
	})
}

func (l *LegacyStore) DeleteCollectionMappingsByResponse(responseConfigID string) error {
	return deleteAll(l, func(tx *Tx) []*models.CollectionMapping {
		return tx.Mappings(models.ResponseScope(responseConfigID))
	})
}

// --- validation rules ---

func (l *LegacyStore) ListValidationRulesBySpec(specID string) ([]*models.ValidationRule, error) {
	return l.view().Validations(models.SpecScope(specID)), nil
}

func (l *LegacyStore) ListValidationRulesByOperation(operationID string) ([]*models.ValidationRule, error) {
	return l.view().Validations(models.OperationScope(operationID)), nil
}

func (l *LegacyStore) GetValidationRule(id string) (*models.ValidationRule, error) {
	v, ok := l.view().Validation(id)
	return get(v, ok, models.KindValidationRule, id)
}

func (l *LegacyStore) CreateValidationRule(rule *models.ValidationRule) (*models.ValidationRule, error) {
	if err := l.insert(rule); err != nil {
		return nil, err
	}
	return clone(rule), nil
}

func (l *LegacyStore) UpdateValidationRule(rule *models.ValidationRule) (*models.ValidationRule, error) {
	if err := l.put(rule); err != nil {
		return nil, err
	}
	return clone(rule), nil
}

func (l *LegacyStore) DeleteValidationRule(id string) error {
	return l.delete(models.KindValidationRule, id)
}

// Close closes the catalog and its backend.
func (l *LegacyStore) Close() error {
	if err := l.c.Close(); err != nil {
		return fmt.Errorf("catalog: close: %w", err)
	}
	return nil
}
