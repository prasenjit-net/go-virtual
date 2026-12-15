// Package statetest is the contract suite every store.StateBackend must
// pass.
package statetest

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/store"
)

// Run runs the suite. open returns an empty backend.
func Run(t *testing.T, open func(t *testing.T) store.StateBackend) {
	tests := []struct {
		name string
		fn   func(t *testing.T, b store.StateBackend)
	}{
		{"CompareAndSwap", testCompareAndSwap},
		{"Copies", testCopies},
		{"Expiry", testExpiry},
		{"Delete", testDelete},
		{"List", testList},
		{"CountByState", testCountByState},
		{"Keys", testKeys},
		{"ConcurrentWriters", testConcurrentWriters},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { tc.fn(t, open(t)) })
	}
}

// at is a fixed time without a monotonic reading, so instances compare
// equal after a JSON round trip.
var at = time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

func instance(machine, scope, key, state string, version int64) *models.StateInstance {
	return &models.StateInstance{
		MachineID: machine, Scope: scope, Key: key, State: state, Version: version, EventCount: version,
		MachineRev: 3,
		Attributes: map[string]any{"n": 1.5, "s": "x", "b": true, "z": nil},
		History:    []models.StateHistoryEntry{{At: at, Event: "e", Transition: "t0", From: "a", To: state}},
		Idempotency: []models.IdempotencyRecord{
			{Key: "k", Hash: "h", Event: "e", Transition: "t0", PreviousState: "a", State: state, At: at},
		},
		CreatedAt: at, UpdatedAt: at,
	}
}

func put(t *testing.T, b store.StateBackend, inst *models.StateInstance, expected int64) {
	t.Helper()
	if err := b.CompareAndSwap(inst, expected); err != nil {
		t.Fatalf("CompareAndSwap(%s %s v%d, %d): %v", inst.Scope, inst.Key, inst.Version, expected, err)
	}
}

func get(t *testing.T, b store.StateBackend, machine, scope, key string) *models.StateInstance {
	t.Helper()
	inst, ok, err := b.Get(machine, scope, key)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !ok {
		return nil
	}
	return inst
}

func conflict(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("err = %v, want ErrVersionConflict", err)
	}
}

func testCompareAndSwap(t *testing.T, b store.StateBackend) {
	if inst := get(t, b, "m1", "global", "o-1"); inst != nil {
		t.Fatalf("Get on an empty store = %+v", inst)
	}
	conflict(t, b.CompareAndSwap(instance("m1", "global", "o-1", "a", 2), 1))

	v1 := instance("m1", "global", "o-1", "a", 1)
	put(t, b, v1, 0)
	if got := get(t, b, "m1", "global", "o-1"); !reflect.DeepEqual(got, v1) {
		t.Fatalf("Get = %+v\nwant %+v", got, v1)
	}
	conflict(t, b.CompareAndSwap(instance("m1", "global", "o-1", "b", 1), 0))

	v2 := instance("m1", "global", "o-1", "b", 2)
	v2.Attributes = map[string]any{}
	put(t, b, v2, 1)
	conflict(t, b.CompareAndSwap(instance("m1", "global", "o-1", "c", 3), 1))
	if got := get(t, b, "m1", "global", "o-1"); got.State != "b" || got.Version != 2 || len(got.Attributes) != 0 {
		t.Fatalf("after update: %+v", got)
	}

	// The same key in another scope or machine is another instance.
	put(t, b, instance("m1", "session:s1", "o-1", "x", 1), 0)
	put(t, b, instance("m2", "global", "o-1", "y", 1), 0)
	if got := get(t, b, "m1", "global", "o-1"); got.State != "b" {
		t.Fatalf("instances share storage: %+v", got)
	}

	for _, bad := range []struct {
		inst     *models.StateInstance
		expected int64
	}{
		{nil, 0},
		{instance("", "global", "k", "a", 1), 0},
		{instance("m1", "", "k", "a", 1), 0},
		{instance("m1", "global", "", "a", 1), 0},
		{instance("m1", "global", "k", "a", 1), 1},
	} {
		if err := b.CompareAndSwap(bad.inst, bad.expected); err == nil || errors.Is(err, store.ErrVersionConflict) {
			t.Errorf("CompareAndSwap(%+v, %d) = %v, want an argument error", bad.inst, bad.expected, err)
		}
	}
}

func testCopies(t *testing.T, b store.StateBackend) {
	inst := instance("m1", "global", "k", "a", 1)
	put(t, b, inst, 0)
	inst.Attributes["n"] = 99.0
	inst.History[0].Event = "changed"

	got := get(t, b, "m1", "global", "k")
	if got.Attributes["n"] != 1.5 || got.History[0].Event != "e" {
		t.Fatalf("the store keeps the caller's instance: %+v", got)
	}
	got.Attributes["n"] = 42.0
	if again := get(t, b, "m1", "global", "k"); again.Attributes["n"] != 1.5 {
		t.Fatal("Get returns the stored instance itself")
	}
}

func testExpiry(t *testing.T, b store.StateBackend) {
	past, future := time.Now().Add(-time.Minute).UTC().Round(time.Millisecond), time.Now().Add(time.Hour).UTC().Round(time.Millisecond)

	gone := instance("m1", "session:s1", "gone", "a", 1)
	gone.ExpiresAt = &past
	put(t, b, gone, 0)
	kept := instance("m1", "session:s1", "kept", "a", 1)
	kept.ExpiresAt = &future
	put(t, b, kept, 0)

	if get(t, b, "m1", "session:s1", "gone") != nil {
		t.Fatal("an expired instance is returned")
	}
	if got := get(t, b, "m1", "session:s1", "kept"); got == nil || !got.ExpiresAt.Equal(future) {
		t.Fatalf("live instance = %+v", got)
	}
	if list, _, _ := b.List("m1", store.StateFilter{}, "", 0); len(list) != 1 || list[0].Key != "kept" {
		t.Fatalf("List = %v", keys(list))
	}
	if n, _ := b.CountByState("m1", ""); n["a"] != 1 {
		t.Fatalf("CountByState = %v", n)
	}
	// An expired instance is missing: it can be created again, and not updated.
	conflict(t, b.CompareAndSwap(instance("m1", "session:s1", "gone", "b", 2), 1))
	put(t, b, instance("m1", "session:s1", "gone", "fresh", 1), 0)
	if got := get(t, b, "m1", "session:s1", "gone"); got == nil || got.State != "fresh" || got.ExpiresAt != nil {
		t.Fatalf("recreated = %+v", got)
	}

	// Touch moves the expiry of a live instance and keeps its version.
	later := future.Add(time.Hour)
	if err := b.Touch("m1", "session:s1", "kept", later); err != nil {
		t.Fatal(err)
	}
	if got := get(t, b, "m1", "session:s1", "kept"); !got.ExpiresAt.Equal(later) || got.Version != 1 {
		t.Fatalf("touched = %+v", got)
	}
	if err := b.Touch("m1", "session:s1", "missing", later); err != nil {
		t.Fatalf("Touch on a missing instance: %v", err)
	}
	if get(t, b, "m1", "session:s1", "missing") != nil {
		t.Fatal("Touch created an instance")
	}

	// SweepExpired removes what expired before the time it is given.
	old := instance("m2", "session:s2", "old", "a", 1)
	old.ExpiresAt = &past
	put(t, b, old, 0)
	n, err := b.SweepExpired(time.Now())
	if err != nil || n != 1 {
		t.Fatalf("SweepExpired = %d, %v; want 1", n, err)
	}
	if n, _ := b.SweepExpired(later.Add(time.Second)); n != 1 {
		t.Fatalf("second sweep removed %d, want 1 (kept)", n)
	}
	if get(t, b, "m1", "session:s1", "gone") == nil {
		t.Fatal("the sweep removed an instance without expiry")
	}
}

func testDelete(t *testing.T, b store.StateBackend) {
	for _, inst := range []*models.StateInstance{
		instance("m1", "global", "a", "s", 1),
		instance("m1", "session:s1", "a", "s", 1),
		instance("m1", "session:s1", "b", "s", 1),
		instance("m2", "session:s1", "a", "s", 1),
		instance("m2", "session:s2", "a", "s", 1),
	} {
		put(t, b, inst, 0)
	}
	if err := b.Delete("m1", "global", "a"); err != nil {
		t.Fatal(err)
	}
	if err := b.Delete("m1", "global", "a"); err != nil {
		t.Fatalf("deleting a missing instance: %v", err)
	}
	if get(t, b, "m1", "global", "a") != nil {
		t.Fatal("Delete left the instance")
	}
	// A deleted instance can be created again.
	put(t, b, instance("m1", "global", "a", "s", 1), 0)

	if err := b.DeleteScope("session:s1"); err != nil {
		t.Fatal(err)
	}
	for _, id := range [][3]string{{"m1", "session:s1", "a"}, {"m1", "session:s1", "b"}, {"m2", "session:s1", "a"}} {
		if get(t, b, id[0], id[1], id[2]) != nil {
			t.Errorf("DeleteScope left %v", id)
		}
	}
	if get(t, b, "m2", "session:s2", "a") == nil || get(t, b, "m1", "global", "a") == nil {
		t.Fatal("DeleteScope removed another scope")
	}

	if err := b.DeleteMachine("m1"); err != nil {
		t.Fatal(err)
	}
	if get(t, b, "m1", "global", "a") != nil {
		t.Fatal("DeleteMachine left an instance")
	}
	if get(t, b, "m2", "session:s2", "a") == nil {
		t.Fatal("DeleteMachine removed another machine's instance")
	}
	if err := b.DeleteMachine("nothing"); err != nil {
		t.Fatalf("deleting a machine without instances: %v", err)
	}
}

func keys(list []*models.StateInstance) []string {
	out := make([]string, len(list))
	for i, inst := range list {
		out[i] = inst.Key + "@" + inst.Scope
	}
	return out
}

func testList(t *testing.T, b store.StateBackend) {
	var want []string
	for i := 0; i < 7; i++ {
		for _, scope := range []string{"global", "session:s1"} {
			state := "open"
			if i%2 == 1 {
				state = "closed"
			}
			key := fmt.Sprintf("order-%d", i)
			put(t, b, instance("m1", scope, key, state, 1), 0)
			want = append(want, key+"@"+scope)
		}
	}
	put(t, b, instance("m2", "global", "order-0", "open", 1), 0)
	sort.Strings(want)

	// Pages of 3 walk every instance once, in key then scope order.
	var got []string
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 10 {
			t.Fatal("List does not end")
		}
		list, next, err := b.List("m1", store.StateFilter{}, cursor, 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) > 3 {
			t.Fatalf("page of %d", len(list))
		}
		got = append(got, keys(list)...)
		if next == "" {
			break
		}
		cursor = next
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pages = %v\nwant    %v", got, want)
	}

	cases := []struct {
		filter store.StateFilter
		want   int
	}{
		{store.StateFilter{Scope: "global"}, 7},
		{store.StateFilter{State: "closed"}, 6},
		{store.StateFilter{Scope: "session:s1", State: "open"}, 4},
		{store.StateFilter{KeyPrefix: "order-1"}, 2},
		{store.StateFilter{KeyPrefix: "order-."}, 0},
		{store.StateFilter{KeyPrefix: "nope"}, 0},
	}
	for _, tc := range cases {
		list, next, err := b.List("m1", tc.filter, "", 0)
		if err != nil || len(list) != tc.want || next != "" {
			t.Errorf("List(%+v) = %v, %q, %v; want %d", tc.filter, keys(list), next, err, tc.want)
		}
	}
	if list, _, _ := b.List("none", store.StateFilter{}, "", 0); len(list) != 0 {
		t.Errorf("List of an unknown machine = %v", keys(list))
	}
	if _, _, err := b.List("m1", store.StateFilter{}, "not a cursor!", 0); !errors.Is(err, store.ErrBadCursor) {
		t.Errorf("bad cursor: %v", err)
	}
}

func testCountByState(t *testing.T, b store.StateBackend) {
	put(t, b, instance("m1", "global", "a", "open", 1), 0)
	put(t, b, instance("m1", "global", "b", "open", 1), 0)
	put(t, b, instance("m1", "session:s1", "a", "closed", 1), 0)
	put(t, b, instance("m2", "global", "a", "open", 1), 0)

	if got, err := b.CountByState("m1", ""); err != nil || !reflect.DeepEqual(got, map[string]int{"open": 2, "closed": 1}) {
		t.Errorf("all scopes = %v, %v", got, err)
	}
	if got, _ := b.CountByState("m1", "session:s1"); !reflect.DeepEqual(got, map[string]int{"closed": 1}) {
		t.Errorf("one scope = %v", got)
	}
	if got, _ := b.CountByState("none", ""); len(got) != 0 {
		t.Errorf("unknown machine = %v", got)
	}
}

func testKeys(t *testing.T, b store.StateBackend) {
	odd := []string{"a/b", "../../etc/passwd", "Key", "key", "ключ", "a\x00b", "a b?c*", "x|y"}
	for i, k := range odd {
		put(t, b, instance("m/1", "session:a|b", k, fmt.Sprint("s", i), 1), 0)
	}
	for i, k := range odd {
		got := get(t, b, "m/1", "session:a|b", k)
		if got == nil || got.Key != k || got.State != fmt.Sprint("s", i) {
			t.Errorf("key %q: %+v", k, got)
		}
	}
	if list, _, _ := b.List("m/1", store.StateFilter{}, "", 0); len(list) != len(odd) {
		t.Errorf("List = %d instances, want %d", len(list), len(odd))
	}
}

// testConcurrentWriters runs writers that each read, change and
// compare-and-set one counter until they succeed: none may be lost.
func testConcurrentWriters(t *testing.T, b store.StateBackend) {
	const writers = 16
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for attempt := 0; attempt < 1000; attempt++ {
				cur, ok, err := b.Get("m1", "global", "counter")
				if err != nil {
					errs <- err
					return
				}
				next := instance("m1", "global", "counter", "s", 1)
				next.Attributes = map[string]any{"n": 1.0}
				var expected int64
				if ok {
					expected = cur.Version
					next.Version = cur.Version + 1
					next.Attributes["n"] = cur.Attributes["n"].(float64) + 1
				}
				err = b.CompareAndSwap(next, expected)
				if err == nil {
					return
				}
				if !errors.Is(err, store.ErrVersionConflict) {
					errs <- err
					return
				}
			}
			errs <- errors.New("a writer never succeeded")
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	got := get(t, b, "m1", "global", "counter")
	if got.Version != writers || got.Attributes["n"] != float64(writers) {
		t.Fatalf("counter = version %d, n %v; want %d", got.Version, got.Attributes["n"], writers)
	}
}
