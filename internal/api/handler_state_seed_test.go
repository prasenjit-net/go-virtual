package api

import (
	"net/http"
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
)

const seedDraft = `{"name":"order","visibility":"session","initialState":"created",
 "states":[{"name":"created"},{"name":"paid"},{"name":"shipped","final":true}],
 "transitions":[
  {"id":"pay","event":"pay","from":["created"],"to":"paid"},
  {"id":"ship","event":"ship","from":["paid"],"to":"shipped"}]}`

// seed=true addresses a session machine's seeds; a session's event copies
// the seed, and the seed stays.
func TestSeedInstances(t *testing.T) {
	a := newSMAPI(t)
	var m models.StateMachine
	a.want(a.call("POST", "/specs/shop/state-machines", seedDraft, &m), http.StatusCreated)
	base := "/state-machines/" + m.ID + "/instances"

	var inst instanceView
	a.want(a.call("PUT", base+"/o-1?seed=true", `{"state":"paid"}`, &inst), http.StatusOK)
	if inst.Scope != models.StateScopeSeed || inst.State != "paid" {
		t.Fatalf("seed = %+v", inst)
	}
	a.want(a.call("GET", base+"/o-1?seed=1", nil, &inst), http.StatusOK)

	// The admin view of a session is what it stores: no copy yet.
	a.want(a.call("GET", base+"/o-1?session=s1", nil, nil), http.StatusNotFound)
	var res map[string]any
	a.want(a.call("POST", base+"/o-1/events?session=s1", `{"event":"ship"}`, &res), http.StatusOK)
	if res["state"] != "shipped" {
		t.Fatalf("ship through the seed = %v", res)
	}
	a.want(a.call("GET", base+"/o-1?session=s1", nil, &inst), http.StatusOK)
	if inst.State != "shipped" {
		t.Fatalf("session copy = %+v", inst)
	}
	a.want(a.call("GET", base+"/o-1?seed=true", nil, &inst), http.StatusOK)
	if inst.State != "paid" {
		t.Fatalf("the seed moved to %s", inst.State)
	}

	var summary struct {
		Total int `json:"total"`
	}
	a.want(a.call("GET", "/state-machines/"+m.ID+"/summary?seed=true", nil, &summary), http.StatusOK)
	if summary.Total != 1 {
		t.Fatalf("seed summary total = %d", summary.Total)
	}

	// Resetting the seeds leaves the session's copy.
	a.want(a.call("DELETE", base+"?seed=true", nil, nil), http.StatusOK)
	a.want(a.call("GET", base+"/o-1?seed=true", nil, nil), http.StatusNotFound)
	a.want(a.call("GET", base+"/o-1?session=s1", nil, nil), http.StatusOK)

	a.want(a.call("GET", base+"/o-1?seed=true&session=s1", nil, nil), http.StatusBadRequest)
	a.want(a.call("GET", base+"/o-1?seed=maybe", nil, nil), http.StatusBadRequest)

	var global models.StateMachine
	a.want(a.call("POST", "/specs/shop/state-machines", timedDraft, &global), http.StatusCreated)
	a.want(a.call("GET", "/state-machines/"+global.ID+"/instances?seed=true", nil, nil), http.StatusBadRequest)
}
