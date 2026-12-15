package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/statemachine"
)

const timedDraft = `{"name":"job","visibility":"global","initialState":"queued",
 "states":[{"name":"queued"},{"name":"running"},{"name":"done","final":true}],
 "transitions":[
  {"id":"create","event":"create","from":["queued"],"to":"queued"},
  {"id":"start","after":"10s","from":["queued"],"to":"running"},
  {"id":"finish","after":"1m","from":["running"],"to":"done"}]}`

func TestSimulateWaits(t *testing.T) {
	a := newSMAPI(t)
	var sim struct {
		Steps []struct {
			Event  string                   `json:"event"`
			Wait   string                   `json:"wait"`
			Result map[string]any           `json:"result"`
			Timed  []statemachine.TimedStep `json:"timed"`
		} `json:"steps"`
	}
	a.want(a.call("POST", "/state-machines/simulate",
		`{"machine": `+timedDraft+`, "events": [{"event": "create"}, {"wait": "15s"}, {"wait": "5s"}, {"wait": "1m"}]}`, &sim), http.StatusOK)
	got := []string{}
	for _, s := range sim.Steps {
		got = append(got, s.Wait+"|"+s.Result["_status"].(string)+"|"+s.Result["state"].(string))
	}
	want := []string{"|applied|queued", "15s|applied|running", "5s|skipped|running", "1m0s|applied|done"}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Fatalf("steps %v, want %v", got, want)
		}
	}
	if len(sim.Steps[1].Timed) != 1 || sim.Steps[1].Timed[0].Transition != "start" {
		t.Fatalf("timed = %+v", sim.Steps[1].Timed)
	}

	for _, bad := range []string{`"soon"`, `"-5s"`, `"0s"`} {
		a.want(a.call("POST", "/state-machines/simulate",
			`{"machine": `+timedDraft+`, "events": [{"wait": `+bad+`}]}`, nil), http.StatusBadRequest)
	}
}

// Reading an instance takes the timed transitions that fell due, and
// stores them, so the version it returns is the stored one.
func TestInstanceReadTakesTimedTransitions(t *testing.T) {
	a := newSMAPI(t)
	var m models.StateMachine
	a.want(a.call("POST", "/specs/shop/state-machines", timedDraft, &m), http.StatusCreated)

	since := time.Now().Add(-30 * time.Second)
	if err := a.states.CompareAndSwap(&models.StateInstance{
		MachineID: m.ID, Scope: models.StateScopeGlobal, Key: "j1", State: "queued",
		Attributes: map[string]any{}, Version: 1, CreatedAt: since, UpdatedAt: since, StateSince: &since,
	}, 0); err != nil {
		t.Fatal(err)
	}

	var list struct {
		Instances []instanceView `json:"instances"`
	}
	a.want(a.call("GET", "/state-machines/"+m.ID+"/instances", nil, &list), http.StatusOK)
	if len(list.Instances) != 1 || list.Instances[0].State != "running" {
		t.Fatalf("list = %+v", list.Instances)
	}
	if stored, _, _ := a.states.Get(m.ID, models.StateScopeGlobal, "j1"); stored.State != "queued" {
		t.Fatal("listing stored the instance")
	}

	var inst instanceView
	a.want(a.call("GET", "/state-machines/"+m.ID+"/instances/j1", nil, &inst), http.StatusOK)
	stored, _, _ := a.states.Get(m.ID, models.StateScopeGlobal, "j1")
	if inst.State != "running" || stored.State != "running" || inst.Version != stored.Version || !inst.StateSince.Equal(since.Add(10*time.Second)) {
		t.Fatalf("read %s v%d since %v; stored %s v%d", inst.State, inst.Version, inst.StateSince, stored.State, stored.Version)
	}
}
