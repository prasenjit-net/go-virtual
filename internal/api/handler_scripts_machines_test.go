package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
)

// A script test can use a spec's state machines. Its instances last for the
// one test: nothing is stored.
func TestTestScriptSource_StateMachines(t *testing.T) {
	handler, st, r := setupTestHandler(t)
	r.POST("/scripts/test-source", handler.TestScriptSource)
	catalogtest.AddSpec(t, st, &models.Spec{ID: "shop", Name: "Shop", BasePath: "/shop", Enabled: true},
		&models.Operation{Method: "GET", Path: "/orders"})
	if err := st.Insert(&models.StateMachine{
		ID: "sm-order", SpecID: "shop", Name: "order", Enabled: true, InitialState: "created",
		States:      []models.MachineState{{Name: "created"}, {Name: "paid", Final: true}},
		Transitions: []models.MachineTransition{{ID: "pay", Event: "pay", From: []string{"created"}, To: "paid"}},
	}); err != nil {
		t.Fatal(err)
	}

	run := func(specID string) (int, map[string]any) {
		body, _ := json.Marshal(map[string]any{
			"specId": specID,
			"source": "def run(req):\n" +
				"    a = state_machine.send(\"order\", \"o-1\", \"pay\")\n" +
				"    b = state_machine.send(\"order\", \"o-1\", \"pay\")\n" +
				"    return {\"first\": a[\"_status\"], \"second\": b[\"reason\"]}",
		})
		req := httptest.NewRequest(http.MethodPost, "/scripts/test-source", bytes.NewReader(body))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	for i := 0; i < 2; i++ { // the second run starts from no instance again
		code, out := run("shop")
		output, _ := out["output"].(map[string]any)
		if code != http.StatusOK || out["error"] != nil || output["first"] != "applied" || output["second"] != "final_state" {
			t.Fatalf("run %d: %d %v", i, code, out)
		}
	}

	if code, out := run(""); code != http.StatusOK || !strings.Contains(out["error"].(string), "no spec here") {
		t.Fatalf("without a spec: %d %v", code, out)
	}
	if code, _ := run("nope"); code != http.StatusBadRequest {
		t.Fatalf("unknown spec: %d", code)
	}
}
