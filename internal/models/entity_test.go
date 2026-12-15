package models

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestKindValid(t *testing.T) {
	for _, k := range AllKinds {
		if !k.Valid() {
			t.Errorf("%q should be valid", k)
		}
	}
	if Kind("operation").Valid() {
		t.Error("operations are derived, not a stored kind")
	}
	if len(AllKinds) != 11 {
		t.Errorf("AllKinds has %d kinds, want 11", len(AllKinds))
	}
}

func TestScope(t *testing.T) {
	cases := []struct {
		name   string
		scope  Scope
		kind   ScopeKind
		target string
		valid  bool
	}{
		{"spec", SpecScope("s1"), ScopeSpec, "s1", true},
		{"operation", OperationScope("o1"), ScopeOperation, "o1", true},
		{"response", ResponseScope("r1"), ScopeResponse, "r1", true},
		{"empty", Scope{}, ScopeNone, "", false},
		{"two targets", Scope{SpecID: "s1", OperationID: "o1"}, ScopeSpec, "s1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.scope.Kind(); got != tc.kind {
				t.Errorf("Kind() = %q, want %q", got, tc.kind)
			}
			if got := tc.scope.TargetID(); got != tc.target {
				t.Errorf("TargetID() = %q, want %q", got, tc.target)
			}
			if got := tc.scope.Valid(); got != tc.valid {
				t.Errorf("Valid() = %v, want %v", got, tc.valid)
			}
		})
	}
}

func TestScopeAccessors(t *testing.T) {
	b := &ScriptBinding{ResponseConfigID: "r1"}
	if b.Scope() != ResponseScope("r1") {
		t.Errorf("binding scope = %+v", b.Scope())
	}
	m := &CollectionMapping{OperationID: "o1"}
	if m.Scope() != OperationScope("o1") {
		t.Errorf("mapping scope = %+v", m.Scope())
	}
	v := &ValidationRule{SpecID: "s1"}
	if v.Scope() != SpecScope("s1") {
		t.Errorf("validation scope = %+v", v.Scope())
	}
}

func TestEntityIdentity(t *testing.T) {
	entities := []struct {
		e    Entity
		kind Kind
		id   string
	}{
		{&Spec{ID: "a"}, KindSpec, "a"},
		{&OperationSettings{ID: "a"}, KindOperationSettings, "a"},
		{&ResponseConfig{ID: "a"}, KindResponse, "a"},
		{&Script{ID: "a"}, KindScript, "a"},
		{&ScriptBinding{ID: "a"}, KindScriptBinding, "a"},
		{&CollectionMapping{ID: "a"}, KindCollectionMapping, "a"},
		{&ValidationRule{ID: "a"}, KindValidationRule, "a"},
		{&Tag{Name: "a"}, KindTag, "a"},
		{&AIScenario{ID: "a"}, KindAIScenario, "a"},
	}
	for _, tc := range entities {
		if tc.e.EntityKind() != tc.kind || tc.e.EntityID() != tc.id {
			t.Errorf("%T: got (%q, %q), want (%q, %q)", tc.e, tc.e.EntityKind(), tc.e.EntityID(), tc.kind, tc.id)
		}
		tc.e.SetRevision(7)
		if tc.e.Revision() != 7 {
			t.Errorf("%T: revision not stored", tc.e)
		}
	}
}

// The wire format of scoped entities must not change: scope IDs stay flat
// top-level fields and unset ones are omitted.
func TestScopedEntityJSON(t *testing.T) {
	data, err := json.Marshal(&ScriptBinding{ID: "b1", OperationID: "o1", ScriptID: "s1", Rev: 3})
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{`"operationId":"o1"`, `"scriptId":"s1"`, `"rev":3`} {
		if !strings.Contains(got, want) {
			t.Errorf("binding JSON %s missing %s", got, want)
		}
	}
	for _, unwanted := range []string{`"specId"`, `"responseConfigId"`} {
		if strings.Contains(got, unwanted) {
			t.Errorf("binding JSON %s should omit %s", got, unwanted)
		}
	}
}

func TestScriptSourceInJSON(t *testing.T) {
	in := Script{ID: "s1", Name: "n", Source: "def run(): pass"}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out Script
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if out.Source != in.Source {
		t.Errorf("source lost in JSON round trip: %q", out.Source)
	}
}
