package specdiff

import (
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
)

func TestStateBindingRefs(t *testing.T) {
	b := &models.StateMachineBinding{
		ID: "smb", Name: "pay", OperationID: "op",
		InstanceKey:    models.FieldMappingRule{SourceType: "path", SourceKey: "id"},
		Event:          &models.FieldMappingRule{SourceType: "path", SourceKey: "action"},
		IdempotencyKey: &models.FieldMappingRule{SourceType: "header", SourceKey: "Idempotency-Key"},
		Attributes:     []models.FieldMappingRule{{TargetField: "who", SourceType: "path", SourceKey: "id"}},
		When:           &models.ConditionNode{Condition: &models.Condition{Source: "path", Key: "tenant", Operator: "exists"}},
	}
	other := &models.StateMachineBinding{ID: "other", ResponseConfigID: "r1",
		InstanceKey: models.FieldMappingRule{SourceType: "query", SourceKey: "id"}}
	spec := &models.StateMachineBinding{ID: "spec", SpecID: "s",
		InstanceKey: models.FieldMappingRule{SourceType: "header", SourceKey: "X-Tenant"}}
	cfg := Config{StateBindings: []*models.StateMachineBinding{b, other}}
	sc := SpecConfig{StateBindings: []*models.StateMachineBinding{spec}}

	for _, tc := range []struct {
		source, key string
		want        []string
	}{
		{SourcePath, "id", []string{"smb"}},
		{SourcePath, "action", []string{"smb"}},
		{SourcePath, "tenant", []string{"smb"}},
		{SourceQuery, "id", []string{"other"}},
		{SourceHeader, "x-tenant", []string{"spec"}},
		{SourceHeader, "idempotency-key", []string{"smb"}},
	} {
		refs := FindRefs(cfg, sc, tc.source, tc.key)
		if len(refs) != len(tc.want) || refs[0].ID != tc.want[0] || refs[0].Type != RefStateBinding {
			t.Errorf("%s %s: %+v", tc.source, tc.key, refs)
		}
	}
	if refs := FindRefs(cfg, sc, SourceHeader, "x-tenant"); !refs[0].Spec {
		t.Error("spec-level binding not marked")
	}

	changed := RewritePathParams(cfg, map[string]string{"id": "orderId", "tenant": "org"})
	if len(changed) != 1 || changed[0].EntityID() != "smb" {
		t.Fatalf("changed = %v", changed)
	}
	if b.InstanceKey.SourceKey != "orderId" || b.Attributes[0].SourceKey != "orderId" || b.Event.SourceKey != "action" ||
		b.When.Condition.Key != "org" || other.InstanceKey.SourceKey != "id" {
		t.Errorf("rewritten = %+v", b)
	}
}
