package statemachine

import (
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
)

func sessionMachine(m *models.StateMachine) *models.StateMachine {
	m.Visibility = models.StateMachineSession
	return m
}

// A session reads a seed it has no instance for, and copies it on its first
// applied event; the seed and other sessions are unaffected.
func TestSeedCopyOnWrite(t *testing.T) {
	svc, b, _ := newTestService(t, ServiceOptions{SessionTTL: time.Hour})
	m := ready(t, sessionMachine(orderMachine()))
	seed, err := svc.Set(m, models.StateScopeSeed, "o-1", "paid", map[string]any{"amount": 5}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if seed.ExpiresAt != nil {
		t.Fatalf("a seed expires at %v", seed.ExpiresAt)
	}
	s1, s2 := models.SessionStateScope("s1"), models.SessionStateScope("s2")

	// Reading sees the seed and stores nothing.
	res, _, err := svc.Query(m, s1, "o-1")
	if err != nil || res.Status != StatusFound || res.State != "paid" || res.Attributes["amount"] != 5.0 {
		t.Fatalf("query through the seed: %+v %v", res, err)
	}
	if _, ok, _ := b.Get(m.ID, s1, "o-1"); ok {
		t.Fatal("a read copied the seed")
	}

	// A rejected event leaves the seed where it is.
	if res, _, _ := svc.Send(m, s1, "o-1", ev("deliver")); res.Status != StatusRejected {
		t.Fatalf("deliver from paid: %+v", res)
	}
	if _, ok, _ := b.Get(m.ID, s1, "o-1"); ok {
		t.Fatal("a rejected event copied the seed")
	}

	// An applied one copies it into the session.
	res, inst, err := svc.Send(m, s1, "o-1", ev("ship", "carrier", "ups"))
	if err != nil || res.Status != StatusApplied || res.State != "shipped" || res.Created {
		t.Fatalf("ship: %+v %v", res, err)
	}
	if inst.Scope != s1 || inst.Version != seed.Version+1 || inst.ExpiresAt == nil || inst.Attributes["amount"] != 5.0 {
		t.Fatalf("session copy = %+v", inst)
	}
	if got, _, _ := b.Get(m.ID, models.StateScopeSeed, "o-1"); got.State != "paid" || got.Version != seed.Version {
		t.Fatalf("the seed changed: %+v", got)
	}
	if res, _, _ := svc.Query(m, s2, "o-1"); res.State != "paid" {
		t.Fatalf("another session sees %q, want the seed", res.State)
	}
	if res, _, _ := svc.Query(m, s1, "o-1"); res.State != "shipped" {
		t.Fatalf("the session sees %q, want its copy", res.State)
	}

	// Ending the session keeps the seed: the next reader sees it again.
	if err := svc.EndSession("s1"); err != nil {
		t.Fatal(err)
	}
	if res, _, _ := svc.Query(m, s1, "o-1"); res.State != "paid" {
		t.Fatalf("after the session ended: %q", res.State)
	}

	// Seeds are only a session's fallback.
	if res, _, _ := svc.Query(m, models.StateScopeGlobal, "o-1"); res.Status != StatusNotFound {
		t.Fatalf("global read found a seed: %+v", res)
	}
	if res, _, _ := svc.Query(m, s1, "o-2"); res.Status != StatusNotFound {
		t.Fatalf("a key without a seed: %+v", res)
	}
}

// A session starts with no idempotency keys of its own, whatever the seed
// saw.
func TestSeedIdempotencyIsPerSession(t *testing.T) {
	svc, _, _ := newTestService(t, ServiceOptions{})
	m := ready(t, sessionMachine(orderMachine()))
	e := ev("create", "amount", 3)
	e.IdempotencyKey = "k1"
	if res, _, _ := svc.Send(m, models.StateScopeSeed, "o-1", e); res.Status != StatusApplied {
		t.Fatalf("seed event: %+v", res)
	}
	pay := ev("pay", "amount", 3)
	pay.IdempotencyKey = "k1"
	res, inst, _ := svc.Send(m, models.SessionStateScope("s1"), "o-1", pay)
	if res.Status != StatusApplied || res.State != "paid" {
		t.Fatalf("session event with the seed's key: %+v", res)
	}
	if len(inst.Idempotency) != 1 {
		t.Fatalf("idempotency = %+v", inst.Idempotency)
	}
}

// Timed transitions run on the seed as each session reads it; the session's
// copy starts from where they led.
func TestSeedTimedTransitions(t *testing.T) {
	svc, b, c := newTestService(t, ServiceOptions{})
	m := ready(t, sessionMachine(jobMachine()))
	start := c.t
	if _, err := svc.Set(m, models.StateScopeSeed, "j-1", "queued", nil, 0); err != nil {
		t.Fatal(err)
	}
	s1 := models.SessionStateScope("s1")
	c.t = start.Add(15 * time.Second)
	if res, _, _ := svc.Query(m, s1, "j-1"); res.State != "running" {
		t.Fatalf("after 15s the session sees %q", res.State)
	}
	if got, _, _ := b.Get(m.ID, models.StateScopeSeed, "j-1"); got.State != "queued" {
		t.Fatalf("a session read moved the seed to %q", got.State)
	}
	res, inst, _ := svc.Send(m, s1, "j-1", ev("fail"))
	if res.Status != StatusApplied || res.State != "failed" {
		t.Fatalf("fail while running: %+v", res)
	}
	if n := len(inst.History); n < 2 || inst.History[n-2].To != "running" {
		t.Fatalf("history = %+v", inst.History)
	}
}

// Copying a seed counts against the session's instance cap.
func TestSeedCopyRespectsTheCap(t *testing.T) {
	svc, _, _ := newTestService(t, ServiceOptions{MaxInstances: 1})
	m := ready(t, sessionMachine(orderMachine()))
	if _, err := svc.Set(m, models.StateScopeSeed, "o-1", "paid", nil, 0); err != nil {
		t.Fatal(err)
	}
	s1 := models.SessionStateScope("s1")
	if res, _, _ := svc.Send(m, s1, "o-2", ev("create")); res.Status != StatusApplied {
		t.Fatalf("first instance: %+v", res)
	}
	if res, _, _ := svc.Send(m, s1, "o-1", ev("ship")); res.Status != StatusRejected || res.Reason != ReasonLimitExceeded {
		t.Fatalf("copy past the cap: %+v", res)
	}
}

func TestIsSessionStateScope(t *testing.T) {
	for scope, want := range map[string]bool{
		"session:a": true, "session:": false, "global": false, "seed": false, "": false,
	} {
		if got := models.IsSessionStateScope(scope); got != want {
			t.Errorf("IsSessionStateScope(%q) = %v", scope, got)
		}
	}
}
