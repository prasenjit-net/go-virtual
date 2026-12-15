package admin

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
)

func orderMachine() models.StateMachine {
	return models.StateMachine{
		Name: "order", InitialState: "created",
		States:      []models.MachineState{{Name: "created"}, {Name: "paid", Final: true}},
		Attributes:  []models.MachineAttribute{{Name: "total", Type: "number"}},
		Transitions: []models.MachineTransition{{ID: "pay", Event: "pay", From: []string{"created"}, To: "paid"}},
	}
}

func TestStateMachineCreateUpdate(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	spec, _ := createPets(t, s)

	_, err := s.CreateStateMachine(ctx, "nope", orderMachine(), nil)
	wantNotFound(t, err)

	bad := orderMachine()
	bad.InitialState = "missing"
	_, err = s.CreateStateMachine(ctx, spec.ID, bad, nil)
	var inv *InvalidError
	if !errors.As(err, &inv) || inv.Problems == nil {
		t.Fatalf("want *InvalidError with problems, got %v", err)
	}

	off := false
	m, err := s.CreateStateMachine(ctx, spec.ID, orderMachine(), &off)
	if err != nil {
		t.Fatalf("CreateStateMachine: %v", err)
	}
	if m.Enabled || m.SpecID != spec.ID {
		t.Fatalf("machine = %+v", m)
	}

	next := orderMachine()
	next.Name = "order2"
	got, err := s.UpdateStateMachine(ctx, m.ID, m.Rev, next, nil)
	if err != nil {
		t.Fatalf("UpdateStateMachine: %v", err)
	}
	if got.Name != "order2" || got.Enabled || got.SpecID != spec.ID {
		t.Fatalf("enabled and spec must be kept: %+v", got)
	}
	on := true
	if got, err = s.UpdateStateMachine(ctx, m.ID, 0, next, &on); err != nil || !got.Enabled {
		t.Fatalf("enable: %+v %v", got, err)
	}
	_, err = s.UpdateStateMachine(ctx, "nope", 0, next, nil)
	wantNotFound(t, err)
	_, err = s.UpdateStateMachine(ctx, m.ID, 0, bad, nil)
	if !errors.As(err, &inv) {
		t.Fatalf("lint on update: %v", err)
	}
}

func TestSimulate(t *testing.T) {
	s := newService(t)
	spec, _ := createPets(t, s)
	m := createMachine(t, s, spec.ID)

	draft := orderMachine()
	sim, err := s.Simulate(SimulateInput{Machine: &draft, Events: []SimulateEvent{{Event: "pay"}, {Event: "pay"}}})
	if err != nil {
		t.Fatalf("Simulate draft: %v", err)
	}
	if len(sim.Steps) != 2 || sim.Steps[0].Instance.State != "paid" {
		t.Fatalf("steps = %+v", sim.Steps)
	}
	if sim.Steps[1].Result["_status"] == sim.Steps[0].Result["_status"] {
		t.Fatalf("a second pay from a final state must not apply: %+v", sim.Steps[1].Result)
	}
	if sim.Steps[0].Result["candidates"] == nil {
		t.Fatal("result has no candidates")
	}

	sim, err = s.Simulate(SimulateInput{
		MachineID: m.ID, Key: "o-1",
		Start:  &SimulateStart{State: "created", Attributes: map[string]any{"total": "12.5"}},
		Events: []SimulateEvent{{Wait: "30s"}, {Event: "pay"}},
	})
	if err != nil {
		t.Fatalf("Simulate stored: %v", err)
	}
	if sim.Steps[0].Wait != (30*time.Second).String() || sim.Steps[1].Instance.Key != "o-1" {
		t.Fatalf("steps = %+v", sim.Steps)
	}
	if sim.Steps[1].Instance.Attributes["total"] != 12.5 {
		t.Fatalf("attributes = %#v", sim.Steps[1].Instance.Attributes)
	}

	for _, tc := range []struct {
		in   SimulateInput
		want string
	}{
		{SimulateInput{}, "give machine"},
		{SimulateInput{MachineID: m.ID, Start: &SimulateStart{State: "gone"}}, "start.state"},
		{SimulateInput{MachineID: m.ID, Start: &SimulateStart{State: "created", Attributes: map[string]any{"x": 1}}}, "no attribute x"},
		{SimulateInput{MachineID: m.ID, Start: &SimulateStart{State: "created", Attributes: map[string]any{"total": "abc"}}}, "must be a number"},
		{SimulateInput{MachineID: m.ID, Events: []SimulateEvent{{Wait: "soon"}}}, "must be a duration"},
		{SimulateInput{MachineID: m.ID, Events: make([]SimulateEvent, MaxSimulatedEvents+1)}, "at most"},
	} {
		_, err := s.Simulate(tc.in)
		wantInvalid(t, err, tc.want)
	}
	_, err = s.Simulate(SimulateInput{MachineID: "nope"})
	wantNotFound(t, err)
}

func TestNewInstanceView(t *testing.T) {
	m := orderMachine()
	if NewInstanceView(&m, nil) != nil {
		t.Fatal("nil instance must give nil")
	}
	v := NewInstanceView(&m, &models.StateInstance{Key: "k", State: "archived"})
	if !v.UnknownState || v.History == nil {
		t.Fatalf("view = %+v", v)
	}
}
