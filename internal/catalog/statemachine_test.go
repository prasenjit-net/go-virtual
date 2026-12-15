package catalog

import (
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
)

// testMachine returns a small valid machine: open → closed.
func testMachine(id, specID, name string) *models.StateMachine {
	return &models.StateMachine{
		ID: id, SpecID: specID, Name: name, Enabled: true,
		InitialState: "open",
		States:       []models.MachineState{{Name: "open"}, {Name: "closed", Final: true}},
		Attributes:   []models.MachineAttribute{{Name: "reason", Type: models.AttrString}},
		Transitions: []models.MachineTransition{{
			Event: "close", From: []string{"open"}, To: "closed",
			Store: []models.StoreRule{{Op: models.StoreSet, Attribute: "reason", From: models.StoreFromEvent, Key: "reason"}},
		}},
	}
}

// testBinding returns a valid event binding of machine machineID in scope.
func testBinding(id, machineID string, scope models.Scope, outputKey string) *models.StateMachineBinding {
	return &models.StateMachineBinding{
		ID: id, MachineID: machineID, OutputKey: outputKey, Enabled: true,
		SpecID: scope.SpecID, OperationID: scope.OperationID, ResponseConfigID: scope.ResponseConfigID,
		Mode:        models.BindingModeEvent,
		Event:       &models.FieldMappingRule{SourceType: "literal", SourceKey: "close"},
		InstanceKey: models.FieldMappingRule{SourceType: "path", SourceKey: "id"},
		Attributes:  []models.FieldMappingRule{{TargetField: "reason", SourceType: "body", SourceKey: "reason"}},
	}
}

func put(c *Catalog, e models.Entity) error {
	return c.Update(ctx, func(tx *Tx) error { return tx.Put(e) })
}

func TestStateMachineRules(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	addSpec(t, c, "s2")

	mustErr(t, put(c, testMachine("m0", "nope", "orders")), ErrInvalid)

	broken := testMachine("m0", "s1", "orders")
	broken.InitialState = "missing"
	mustErr(t, put(c, broken), ErrInvalid)

	if err := put(c, testMachine("m1", "s1", " orders ")); err != nil {
		t.Fatal(err)
	}
	m, _ := c.View().StateMachine("m1")
	if m.Name != "orders" || m.Visibility != models.StateMachineSession || m.OnMissingInstance != models.OnMissingCreate {
		t.Errorf("machine not normalised: %+v", m)
	}
	if m.Transitions[0].ID == "" {
		t.Error("transition ID not assigned")
	}

	// Names are unique per spec, ignoring case.
	mustErr(t, put(c, testMachine("m2", "s1", "ORDERS")), ErrInvalid)
	if err := put(c, testMachine("m2", "s2", "orders")); err != nil {
		t.Fatalf("same name in another spec: %v", err)
	}

	// A machine stays in its spec.
	mustErr(t, put(c, testMachine("m1", "s2", "other")), ErrInvalid)
}

func TestMachineBindingRules(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	addSpec(t, c, "s2")
	getPet := opID(t, c.View(), "s1", "GET", "/pets/{id}")
	update(t, c, func(tx *Tx) error {
		for _, e := range []models.Entity{
			testMachine("m1", "s1", "orders"),
			testMachine("m2", "s2", "orders"),
			&models.ResponseConfig{ID: "r1", OperationID: getPet, StatusCode: 200},
		} {
			if err := tx.Put(e); err != nil {
				return err
			}
		}
		return nil
	})
	op := models.Scope{OperationID: getPet}

	bad := []struct {
		name string
		edit func(b *models.StateMachineBinding)
	}{
		{"no scope", func(b *models.StateMachineBinding) { b.OperationID = "" }},
		{"two scopes", func(b *models.StateMachineBinding) { b.SpecID = "s1" }},
		{"unknown operation", func(b *models.StateMachineBinding) { b.OperationID = "nope" }},
		{"unknown machine", func(b *models.StateMachineBinding) { b.MachineID = "nope" }},
		{"machine of another spec", func(b *models.StateMachineBinding) { b.MachineID = "m2" }},
		{"bad output key", func(b *models.StateMachineBinding) { b.OutputKey = "a-b" }},
		{"empty output key", func(b *models.StateMachineBinding) { b.OutputKey = " " }},
		{"bad mode", func(b *models.StateMachineBinding) { b.Mode = "write" }},
		{"no instance key source", func(b *models.StateMachineBinding) { b.InstanceKey.SourceType = "cookie" }},
		{"no instance key", func(b *models.StateMachineBinding) { b.InstanceKey.SourceKey = "" }},
		{"no event", func(b *models.StateMachineBinding) { b.Event = nil }},
		{"bad literal event", func(b *models.StateMachineBinding) { b.Event.SourceKey = "1close" }},
		{"empty event key", func(b *models.StateMachineBinding) { b.Event = &models.FieldMappingRule{SourceType: "body"} }},
		{"bad idempotency key", func(b *models.StateMachineBinding) {
			b.IdempotencyKey = &models.FieldMappingRule{SourceType: "header"}
		}},
		{"bad attribute name", func(b *models.StateMachineBinding) { b.Attributes[0].TargetField = "a.b" }},
		{"attribute twice", func(b *models.StateMachineBinding) {
			b.Attributes = append(b.Attributes, models.FieldMappingRule{TargetField: "reason", SourceType: "literal"})
		}},
		{"attribute without key", func(b *models.StateMachineBinding) { b.Attributes[0].SourceKey = "" }},
		{"bad when", func(b *models.StateMachineBinding) {
			b.When = &models.ConditionNode{Operator: "NOT"}
		}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			b := testBinding("b1", "m1", op, "order")
			tc.edit(b)
			mustErr(t, put(c, b), ErrInvalid)
		})
	}

	// An empty literal attribute is allowed: it sends "".
	b := testBinding("b1", "m1", op, "order")
	b.Attributes = append(b.Attributes, models.FieldMappingRule{TargetField: "note", SourceType: "literal"})
	if err := put(c, b); err != nil {
		t.Fatal(err)
	}

	// A query binding keeps only what a query uses.
	q := testBinding("b2", "m1", models.Scope{ResponseConfigID: "r1"}, "current")
	q.Mode = " Query "
	q.IdempotencyKey = &models.FieldMappingRule{SourceType: "header", SourceKey: "Idempotency-Key"}
	if err := put(c, q); err != nil {
		t.Fatal(err)
	}
	got, _ := c.View().StateMachineBinding("b2")
	if got.Mode != models.BindingModeQuery || got.Event != nil || got.IdempotencyKey != nil || got.Attributes != nil {
		t.Errorf("query binding = %+v", got)
	}
	// An empty mode means event.
	e := testBinding("b3", "m1", models.Scope{SpecID: "s1"}, "spec_wide")
	e.Mode = ""
	if err := put(c, e); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.View().StateMachineBinding("b3"); got.Mode != models.BindingModeEvent {
		t.Errorf("mode = %q, want event", got.Mode)
	}
}

func TestMachineBindingOutputKeys(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	addSpec(t, c, "s2")
	v := c.View()
	getPet := opID(t, v, "s1", "GET", "/pets/{id}")
	listPets := opID(t, v, "s1", "GET", "/pets")
	update(t, c, func(tx *Tx) error {
		for _, e := range []models.Entity{
			testMachine("m1", "s1", "orders"),
			testMachine("m2", "s2", "orders"),
			&models.ResponseConfig{ID: "r1", OperationID: getPet, StatusCode: 200},
			&models.ResponseConfig{ID: "r2", OperationID: getPet, StatusCode: 404},
			&models.ResponseConfig{ID: "r3", OperationID: listPets, StatusCode: 200},
			testBinding("op", "m1", models.Scope{OperationID: getPet}, "order"),
		} {
			if err := tx.Put(e); err != nil {
				return err
			}
		}
		return nil
	})

	cases := []struct {
		name  string
		scope models.Scope
		ok    bool
	}{
		{"same operation", models.Scope{OperationID: getPet}, false},
		{"spec of the operation", models.Scope{SpecID: "s1"}, false},
		{"response of the operation", models.Scope{ResponseConfigID: "r1"}, false},
		{"another operation", models.Scope{OperationID: listPets}, true},
		{"response of another operation", models.Scope{ResponseConfigID: "r3"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := put(c, testBinding("other", "m1", tc.scope, "order"))
			if tc.ok && err != nil {
				t.Fatalf("refused: %v", err)
			}
			if !tc.ok {
				mustErr(t, err, ErrInvalid)
			}
			if tc.ok {
				update(t, c, func(tx *Tx) error { return tx.Delete(models.KindStateMachineBinding, "other") })
			}
		})
	}

	// Two responses of one operation never run together.
	update(t, c, func(tx *Tx) error {
		if err := tx.Delete(models.KindStateMachineBinding, "op"); err != nil {
			return err
		}
		if err := tx.Put(testBinding("x1", "m1", models.Scope{ResponseConfigID: "r1"}, "order")); err != nil {
			return err
		}
		return tx.Put(testBinding("x2", "m1", models.Scope{ResponseConfigID: "r2"}, "order"))
	})
	// Another spec is never in the same request.
	if err := put(c, testBinding("y", "m2", models.Scope{SpecID: "s2"}, "order")); err != nil {
		t.Fatalf("another spec: %v", err)
	}
	// Updating a binding does not collide with itself.
	if err := put(c, testBinding("x1", "m1", models.Scope{ResponseConfigID: "r1"}, "order")); err != nil {
		t.Fatalf("update: %v", err)
	}
}

func TestStateMachineCascades(t *testing.T) {
	c, b := newCatalog(t)
	addSpec(t, c, "s1")
	getPet := opID(t, c.View(), "s1", "GET", "/pets/{id}")
	update(t, c, func(tx *Tx) error {
		for _, e := range []models.Entity{
			testMachine("m1", "s1", "orders"),
			testMachine("m2", "s1", "payments"),
			&models.ResponseConfig{ID: "r1", OperationID: getPet, StatusCode: 200},
			testBinding("b-spec", "m1", models.Scope{SpecID: "s1"}, "spec_order"),
			testBinding("b-op", "m2", models.Scope{OperationID: getPet}, "payment"),
			testBinding("b-resp", "m2", models.Scope{ResponseConfigID: "r1"}, "resp_payment"),
		} {
			if err := tx.Put(e); err != nil {
				return err
			}
		}
		return nil
	})

	// Deleting a response deletes its bindings.
	update(t, c, func(tx *Tx) error { return tx.Delete(models.KindResponse, "r1") })
	if _, ok := c.View().StateMachineBinding("b-resp"); ok {
		t.Error("response binding kept")
	}

	// Deleting a machine deletes its bindings, and only those.
	update(t, c, func(tx *Tx) error { return tx.Delete(models.KindStateMachine, "m1") })
	v := c.View()
	if _, ok := v.StateMachineBinding("b-spec"); ok {
		t.Error("binding of a deleted machine kept")
	}
	if _, ok := v.StateMachineBinding("b-op"); !ok {
		t.Error("binding of another machine deleted")
	}

	// Deleting the spec deletes its machines and bindings.
	update(t, c, func(tx *Tx) error { return tx.Delete(models.KindSpec, "s1") })
	for r := range backendRefs(t, b) {
		if r.Kind == models.KindStateMachine || r.Kind == models.KindStateMachineBinding {
			t.Errorf("%s still stored", r)
		}
	}
}

func TestStateMachineReaders(t *testing.T) {
	c, _ := newCatalog(t)
	addSpec(t, c, "s1")
	addSpec(t, c, "s2")
	getPet := opID(t, c.View(), "s1", "GET", "/pets/{id}")
	op := models.Scope{OperationID: getPet}
	update(t, c, func(tx *Tx) error {
		second := testBinding("b-a", "m1", op, "second")
		second.Order = 2
		first := testBinding("b-b", "m2", op, "first")
		first.Order = 1
		for _, e := range []models.Entity{
			testMachine("m1", "s1", "zebra"),
			testMachine("m2", "s1", "Alpha"),
			testMachine("m3", "s2", "other"),
			second, first,
			testBinding("b-c", "m1", models.Scope{SpecID: "s1"}, "spec_wide"),
		} {
			if err := tx.Put(e); err != nil {
				return err
			}
		}
		return nil
	})
	v := c.View()

	ms := v.StateMachines("s1")
	if len(ms) != 2 || ms[0].ID != "m2" || ms[1].ID != "m1" {
		t.Errorf("StateMachines = %v, want m2 (Alpha), m1 (zebra)", ids(ms))
	}
	if m, ok := v.StateMachineByName("s1", "ALPHA"); !ok || m.ID != "m2" {
		t.Errorf("StateMachineByName = %v, %v", m, ok)
	}
	if _, ok := v.StateMachineByName("s1", "other"); ok {
		t.Error("found a machine of another spec")
	}
	if bs := v.StateMachineBindings(op); len(bs) != 2 || bs[0].ID != "b-b" || bs[1].ID != "b-a" {
		t.Errorf("StateMachineBindings = %v, want by order", ids(bs))
	}
	if bs := v.MachineBindings("m1"); len(bs) != 2 || bs[0].ID != "b-a" || bs[1].ID != "b-c" {
		t.Errorf("MachineBindings = %v", ids(bs))
	}

	// A Tx reads private copies.
	update(t, c, func(tx *Tx) error {
		m, _ := tx.StateMachine("m1")
		m.States[0].Name = "changed"
		return nil
	})
	if again, _ := c.View().StateMachine("m1"); again.States[0].Name != "open" {
		t.Error("a Tx's machine shares memory with the snapshot")
	}
}

func ids[E models.Entity](es []E) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.EntityID()
	}
	return out
}
