package statemachine

import (
	"errors"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/store"
)

// clock is a settable time source. It starts at the real time, because the
// backends check expiry against the real clock.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTestService(t *testing.T, opts ServiceOptions) (*Service, *store.MemoryStateBackend, *clock) {
	t.Helper()
	c := &clock{t: time.Now().UTC().Truncate(time.Second)}
	opts.Now = c.now
	b := store.NewMemoryStateBackend()
	return NewService(b, opts), b, c
}

func TestServiceSendAndQuery(t *testing.T) {
	svc, b, c := newTestService(t, ServiceOptions{SessionTTL: time.Hour})
	start := c.t
	m := ready(t, orderMachine())

	res, inst, err := svc.Send(m, "global", "o-1", ev("create", "amount", 5))
	if err != nil || res.Status != StatusApplied || inst.Scope != "global" || inst.ExpiresAt != nil {
		t.Fatalf("global send: %+v %+v %v", res, inst, err)
	}
	if res, _, _ := svc.Send(m, "global", "o-1", ev("pay", "amount", 5)); res.Status != StatusApplied || res.Version != 2 {
		t.Fatalf("second event: %+v", res)
	}
	if res, _, _ := svc.Query(m, "global", "o-1"); res.Status != StatusFound || res.State != "paid" {
		t.Fatalf("query: %+v", res)
	}
	if res, _, _ := svc.Query(m, "global", "o-2"); res.Status != StatusNotFound {
		t.Fatalf("query missing: %+v", res)
	}
	if res, _, _ := svc.Send(m, "global", "o-1", ev("deliver")); res.Status != StatusRejected || res.Reason != ReasonNoTransition {
		t.Fatalf("rejected event: %+v", res)
	}
	if got, _, _ := b.Get(m.ID, "global", "o-1"); got.Version != 2 {
		t.Fatal("a rejected event was stored")
	}

	// Session instances expire one TTL after their last use.
	scope := models.SessionStateScope("s1")
	_, inst, _ = svc.Send(m, scope, "o-1", ev("create"))
	if inst.ExpiresAt == nil || !inst.ExpiresAt.Equal(start.Add(time.Hour)) {
		t.Fatalf("session expiry = %v", inst.ExpiresAt)
	}
	// A read in the first half of the lifetime does not write.
	c.t = start.Add(20 * time.Minute)
	if _, got, _ := svc.Query(m, scope, "o-1"); !got.ExpiresAt.Equal(start.Add(time.Hour)) {
		t.Fatalf("early read moved the expiry to %v", got.ExpiresAt)
	}
	// A later one keeps the instance alive.
	c.t = start.Add(40 * time.Minute)
	if _, got, _ := svc.Query(m, scope, "o-1"); !got.ExpiresAt.Equal(c.t.Add(time.Hour)) {
		t.Fatalf("late read: expiry %v", got.ExpiresAt)
	}
	if stored, _, _ := b.Get(m.ID, scope, "o-1"); !stored.ExpiresAt.Equal(c.t.Add(time.Hour)) || stored.Version != 1 {
		t.Fatalf("stored after touch: %+v", stored)
	}

	if res, _, _ := svc.Send(m, "global", "", ev("create")); res.Status != StatusError || res.Reason != ReasonNoKey {
		t.Fatalf("no key: %+v", res)
	}
	if res, _, _ := svc.Query(m, "global", ""); res.Reason != ReasonNoKey {
		t.Fatalf("query without key: %+v", res)
	}
	m.Enabled = false
	if res, _, _ := svc.Send(m, "global", "o-1", ev("ship")); res.Status != StatusSkipped || res.Reason != ReasonDisabled {
		t.Fatalf("disabled: %+v", res)
	}
}

func TestScope(t *testing.T) {
	m := ready(t, orderMachine())
	if s, ok := Scope(m, "abc"); !ok || s != "session:abc" {
		t.Errorf("session machine = %q %v", s, ok)
	}
	if _, ok := Scope(m, ""); ok {
		t.Error("a session machine without a session has a scope")
	}
	m.Visibility = models.StateMachineGlobal
	if s, ok := Scope(m, "abc"); !ok || s != "global" {
		t.Errorf("global machine = %q %v", s, ok)
	}
}

func TestServiceInstanceCap(t *testing.T) {
	svc, _, _ := newTestService(t, ServiceOptions{MaxInstances: 2})
	m := ready(t, orderMachine())
	for _, k := range []string{"a", "b"} {
		if res, _, _ := svc.Send(m, "global", k, ev("create")); res.Status != StatusApplied {
			t.Fatalf("%s: %+v", k, res)
		}
	}
	res, _, _ := svc.Send(m, "global", "c", ev("create"))
	if res.Status != StatusRejected || res.Reason != ReasonLimitExceeded || res.Detail != "instances" {
		t.Fatalf("over the cap: %+v", res)
	}
	// Existing instances keep working, and other scopes have their own cap.
	if res, _, _ := svc.Send(m, "global", "a", ev("pay", "amount", 1)); res.Status != StatusApplied {
		t.Fatalf("existing instance: %+v", res)
	}
	if res, _, _ := svc.Send(m, "session:x", "c", ev("create")); res.Status != StatusApplied {
		t.Fatalf("another scope: %+v", res)
	}
	// An event that would not create anything is not refused for the cap.
	if res, _, _ := svc.Send(m, "global", "d", ev("ship")); res.Reason != ReasonNoTransition {
		t.Fatalf("non-creating event: %+v", res)
	}

	unlimited, _, _ := newTestService(t, ServiceOptions{MaxInstances: -1})
	for i := 0; i < 3; i++ {
		if res, _, _ := unlimited.Send(m, "global", string(rune('a'+i)), ev("create")); res.Status != StatusApplied {
			t.Fatalf("no cap: %+v", res)
		}
	}
}

// flaky is a backend whose compare-and-set fails as told.
type flaky struct {
	store.StateBackend
	conflicts int   // fail this many swaps with a conflict
	err       error // then fail with this, if set
	swaps     int
}

func (f *flaky) CompareAndSwap(inst *models.StateInstance, expected int64) error {
	f.swaps++
	if f.conflicts > 0 {
		f.conflicts--
		return store.ErrVersionConflict
	}
	if f.err != nil {
		return f.err
	}
	return f.StateBackend.CompareAndSwap(inst, expected)
}

func TestServiceRetriesConflicts(t *testing.T) {
	m := ready(t, orderMachine())

	f := &flaky{StateBackend: store.NewMemoryStateBackend(), conflicts: 2}
	svc := NewService(f, ServiceOptions{})
	if res, _, err := svc.Send(m, "global", "o", ev("create")); err != nil || res.Status != StatusApplied || f.swaps != 3 {
		t.Fatalf("after two conflicts: %+v %v, %d swaps", res, err, f.swaps)
	}

	f = &flaky{StateBackend: store.NewMemoryStateBackend(), conflicts: 3}
	svc = NewService(f, ServiceOptions{})
	if res, _, err := svc.Send(m, "global", "o", ev("create")); err != nil || res.Status != StatusError || res.Reason != ReasonConflict {
		t.Fatalf("three conflicts: %+v %v", res, err)
	}

	boom := errors.New("disk full")
	f = &flaky{StateBackend: store.NewMemoryStateBackend(), err: boom}
	svc = NewService(f, ServiceOptions{})
	if res, _, err := svc.Send(m, "global", "o", ev("create")); !errors.Is(err, boom) || res.Reason != ReasonStorage {
		t.Fatalf("store error: %+v %v", res, err)
	}
}

// counting is a session registry that records invalidations.
type counting struct {
	store.SessionRegistry
	ended []string
}

func (c *counting) Invalidate(id string) error {
	c.ended = append(c.ended, id)
	return nil
}

func TestServiceCleanup(t *testing.T) {
	svc, b, c := newTestService(t, ServiceOptions{SessionTTL: time.Minute})
	m := ready(t, orderMachine())
	other := ready(t, orderMachine())
	other.ID = "sm2"
	for _, s := range []string{"session:a", "session:b"} {
		_, _, _ = svc.Send(m, s, "o", ev("create"))
	}
	_, _, _ = svc.Send(other, "global", "o", ev("create"))

	reg := &counting{}
	var failed []string
	wrapped := CleanUpSessions(reg, svc, func(id string, err error) { failed = append(failed, id) })
	if err := wrapped.Invalidate("a"); err != nil {
		t.Fatal(err)
	}
	if len(reg.ended) != 1 || reg.ended[0] != "a" || len(failed) != 0 {
		t.Fatalf("invalidate: %v, failures %v", reg.ended, failed)
	}
	if _, ok, _ := b.Get(m.ID, "session:a", "o"); ok {
		t.Fatal("ended session's instance kept")
	}
	if _, ok, _ := b.Get(m.ID, "session:b", "o"); !ok {
		t.Fatal("another session's instance removed")
	}

	c.t = c.t.Add(2 * time.Minute)
	if n, err := svc.Sweep(); err != nil || n != 1 {
		t.Fatalf("Sweep = %d, %v", n, err)
	}
	if err := svc.MachineDeleted("sm2"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := b.Get("sm2", "global", "o"); ok {
		t.Fatal("deleted machine's instance kept")
	}
	if svc.Backend() != store.StateBackend(b) {
		t.Fatal("Backend")
	}
}
