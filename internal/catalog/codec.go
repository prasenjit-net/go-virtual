package catalog

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// newEntity returns an empty entity of the given kind.
func newEntity(kind models.Kind) (models.Entity, error) {
	switch kind {
	case models.KindSpec:
		return &models.Spec{}, nil
	case models.KindOperationSettings:
		return &models.OperationSettings{}, nil
	case models.KindResponse:
		return &models.ResponseConfig{}, nil
	case models.KindScript:
		return &models.Script{}, nil
	case models.KindScriptBinding:
		return &models.ScriptBinding{}, nil
	case models.KindCollectionMapping:
		return &models.CollectionMapping{}, nil
	case models.KindValidationRule:
		return &models.ValidationRule{}, nil
	case models.KindTag:
		return &models.Tag{}, nil
	case models.KindAIScenario:
		return &models.AIScenario{}, nil
	case models.KindStateMachine:
		return &models.StateMachine{}, nil
	case models.KindStateMachineBinding:
		return &models.StateMachineBinding{}, nil
	default:
		return nil, fmt.Errorf("unknown kind %q", kind)
	}
}

// decode turns a stored record into an entity. The record's revision wins
// over any rev inside the JSON.
func decode(rec storage.Record) (models.Entity, error) {
	e, err := newEntity(rec.Kind)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(rec.Data, e); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if e.EntityID() != rec.ID {
		return nil, fmt.Errorf("record id %q does not match entity id %q", rec.ID, e.EntityID())
	}
	e.SetRevision(rec.Rev)
	return e, nil
}

// encode turns an entity into a record.
func encode(e models.Entity) (storage.Record, error) {
	data, err := json.Marshal(e)
	if err != nil {
		return storage.Record{}, fmt.Errorf("encode %s/%s: %w", e.EntityKind(), e.EntityID(), err)
	}
	return storage.Record{Kind: e.EntityKind(), ID: e.EntityID(), Rev: e.Revision(), Data: data}, nil
}

// cloneEntity returns a deep copy of e.
func cloneEntity(e models.Entity) models.Entity {
	out, err := newEntity(e.EntityKind())
	if err != nil {
		panic(err)
	}
	copyInto(out, e)
	return out
}

// copyInto deep-copies src into dst, a pointer to the same type. dst is
// cleared first: json.Unmarshal would otherwise merge into maps dst already
// holds (which callers may share) and keep fields src omits.
func copyInto(dst, src any) {
	data, err := json.Marshal(src)
	if err != nil {
		panic(fmt.Sprintf("catalog: copy %T: %v", src, err))
	}
	v := reflect.ValueOf(dst).Elem()
	v.Set(reflect.Zero(v.Type()))
	if err := json.Unmarshal(data, dst); err != nil {
		panic(fmt.Sprintf("catalog: copy %T: %v", src, err))
	}
}

// clone returns a deep copy of v.
func clone[T any](v *T) *T {
	if v == nil {
		return nil
	}
	out := new(T)
	copyInto(out, v)
	return out
}
