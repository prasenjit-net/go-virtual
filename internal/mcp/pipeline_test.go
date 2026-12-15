package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

type recordResult struct {
	Record struct {
		ID      string `json:"id"`
		Rev     int64  `json:"rev"`
		Order   int    `json:"order"`
		Enabled bool   `json:"enabled"`
	} `json:"record"`
	Warnings []string `json:"warnings"`
}

const nameScript = `def run(req):
    log("id", req.path("id"))
    return {"name": "pet-" + req.path("id")}
`

// A script bound to an operation feeds the response template.
func TestScriptPipelineFlow(t *testing.T) {
	f := newFixture(t, Options{})
	_, opID := f.createPets()

	var script struct {
		ID  string `json:"id"`
		Rev int64  `json:"rev"`
	}
	f.callJSON("upsert_script", map[string]any{"name": "namer", "source": nameScript}, &script)

	var run struct {
		Output map[string]any `json:"output"`
		Logs   []string       `json:"logs"`
		Error  *string        `json:"error"`
	}
	f.callJSON("test_script", map[string]any{"scriptId": script.ID, "request": map[string]any{"path": map[string]string{"id": "7"}}}, &run)
	if run.Error != nil || run.Output["name"] != "pet-7" || len(run.Logs) != 1 {
		t.Fatalf("test_script = %+v", run)
	}

	var b recordResult
	f.callJSON("upsert_script_binding", map[string]any{"scope": "operation", "targetId": opID, "scriptId": script.ID, "outputKey": "calc"}, &b)
	if !b.Record.Enabled || b.Record.Order != 0 {
		t.Fatalf("binding = %+v", b)
	}
	f.call("upsert_response", map[string]any{"operationId": opID, "name": "ok", "body": `{"name": "{{.Script.calc.name}}"}`})

	var res testResult
	f.callJSON("send_test_request", map[string]any{"method": "GET", "path": "/petstore/pets/3"}, &res)
	if res.Status != 200 || !strings.Contains(res.Body, `"pet-3"`) {
		t.Fatalf("test request = %+v", res)
	}

	// A second step with the same output key is warned about and goes last.
	var b2 recordResult
	f.callJSON("upsert_script_binding", map[string]any{"scope": "operation", "targetId": opID, "scriptId": script.ID, "outputKey": "calc", "enabled": false}, &b2)
	if b2.Record.Order != 10 || len(b2.Warnings) != 2 {
		t.Fatalf("second binding = %+v", b2)
	}

	// Update changes only what is given.
	var upd recordResult
	f.callJSON("upsert_script_binding", map[string]any{"bindingId": b2.Record.ID, "outputKey": "other"}, &upd)
	if upd.Record.Enabled || upd.Record.Order != 10 || len(upd.Warnings) != 1 {
		t.Fatalf("updated binding = %+v", upd)
	}

	var pipe struct {
		Steps []struct {
			ID    string `json:"id"`
			Type  string `json:"type"`
			Order int    `json:"order"`
		} `json:"steps"`
	}
	f.callJSON("reorder_pipeline", map[string]any{"scope": "operation", "targetId": opID, "steps": []map[string]string{
		{"type": "script", "id": b2.Record.ID}, {"type": "script", "id": b.Record.ID},
	}}, &pipe)
	if len(pipe.Steps) != 2 || pipe.Steps[0].ID != b2.Record.ID || pipe.Steps[1].Order != 10 {
		t.Fatalf("pipeline = %+v", pipe)
	}

	// A script that does not compile is refused.
	text, isErr := f.try("upsert_script", map[string]any{"scriptId": script.ID, "source": "def run(req)\n"})
	if !isErr || !strings.Contains(text, "does not compile") {
		t.Fatalf("bad source: %v %s", isErr, text)
	}

	// Deleting the script removes its bindings.
	var del struct {
		Removed []removedRecord `json:"removed"`
	}
	f.callJSON("delete_config", map[string]any{"kind": "script", "id": script.ID}, &del)
	if len(del.Removed) != 3 || del.Removed[0].Kind != "script" || del.Removed[1].Kind != "script_binding" {
		t.Fatalf("removed = %+v", del.Removed)
	}
}

// A failing validation rule picks the 400 response.
func TestValidationFlow(t *testing.T) {
	f := newFixture(t, Options{})
	_, opID := f.createPets()

	text, isErr := f.try("upsert_validation_rule", map[string]any{"scope": "response", "targetId": "x", "name": "check"})
	if !isErr || !strings.Contains(text, "enum") && !strings.Contains(text, "spec or operation") {
		t.Fatalf("response scope: %v %s", isErr, text)
	}

	var rule recordResult
	f.callJSON("upsert_validation_rule", map[string]any{
		"scope": "operation", "targetId": opID, "name": "check",
		"conditionTree": map[string]any{"condition": map[string]any{"source": "query", "key": "token", "operator": "exists"}},
		"onFailure":     map[string]string{"error": "token is required"},
	}, &rule)
	f.call("upsert_response", map[string]any{
		"operationId": opID, "name": "bad", "priority": 0, "statusCode": 400,
		"conditions": []map[string]any{{"source": "validation", "key": "check._status", "operator": "eq", "value": "fail"}},
		"body":       `{"error": "{{.Validation.check.error}}"}`,
	})
	f.call("upsert_response", map[string]any{"operationId": opID, "name": "ok", "priority": 10, "body": `{}`})

	var res testResult
	f.callJSON("send_test_request", map[string]any{"method": "GET", "path": "/petstore/pets/1"}, &res)
	if res.Status != 400 || !strings.Contains(res.Body, "token is required") {
		t.Fatalf("without token = %+v", res)
	}
	f.callJSON("send_test_request", map[string]any{"method": "GET", "path": "/petstore/pets/1", "query": map[string]string{"token": "t"}}, &res)
	if res.Status != 200 {
		t.Fatalf("with token = %+v", res)
	}

	// An update keeps the fields it does not name.
	var upd recordResult
	f.callJSON("upsert_validation_rule", map[string]any{"ruleId": rule.Record.ID, "description": "needs a token"}, &upd)
	var stored struct {
		Name          string            `json:"name"`
		Description   string            `json:"description"`
		OnFailure     map[string]string `json:"onFailure"`
		ConditionTree map[string]any    `json:"conditionTree"`
	}
	f.callJSON("get_config", map[string]any{"kind": "validation_rule", "id": rule.Record.ID}, &stored)
	if stored.Name != "check" || stored.Description != "needs a token" || stored.OnFailure["error"] == "" || stored.ConditionTree == nil {
		t.Fatalf("stored rule = %+v", stored)
	}
}

func TestCollectionMappingUpsert(t *testing.T) {
	f := newFixture(t, Options{})
	_, opID := f.createPets()

	text, isErr := f.try("upsert_collection_mapping", map[string]any{"scope": "operation", "targetId": opID, "operation": "find-one", "outputKey": "pet"})
	if !isErr || !strings.Contains(text, "collectionName is required") {
		t.Fatalf("missing collection: %v %s", isErr, text)
	}
	var m recordResult
	f.callJSON("upsert_collection_mapping", map[string]any{
		"scope": "operation", "targetId": opID, "collectionName": "pets", "operation": "find-one", "outputKey": "pet",
		"filterRules": []map[string]any{{"targetField": "id", "sourceType": "path", "sourceKey": "id"}},
	}, &m)
	var upd recordResult
	f.callJSON("upsert_collection_mapping", map[string]any{"mappingId": m.Record.ID, "operation": "delete"}, &upd)
	var stored struct {
		CollectionName string           `json:"collectionName"`
		Operation      string           `json:"operation"`
		FilterRules    []map[string]any `json:"filterRules"`
	}
	f.callJSON("get_config", map[string]any{"kind": "collection_mapping", "id": m.Record.ID}, &stored)
	if stored.CollectionName != "pets" || stored.Operation != "delete" || len(stored.FilterRules) != 1 {
		t.Fatalf("stored mapping = %+v", stored)
	}
	// A stale rev is refused.
	if text, isErr := f.try("upsert_collection_mapping", map[string]any{"mappingId": m.Record.ID, "rev": m.Record.Rev, "name": "x"}); !isErr || !strings.Contains(text, "changed since you read it") {
		t.Fatalf("stale rev: %v %s", isErr, text)
	}
}

const orderMachine = `{
  "name": "order", "visibility": "global", "initialState": "created",
  "states": [{"name": "created"}, {"name": "paid"}],
  "attributes": [{"name": "amount", "type": "number"}],
  "transitions": [{"event": "pay", "from": ["created"], "to": "paid",
    "store": [{"op": "set", "attribute": "amount", "from": "event", "key": "amount"}]}]
}`

func TestStateMachineTools(t *testing.T) {
	f := newFixture(t, Options{})
	specID, opID := f.createPets()

	text, isErr := f.try("upsert_state_machine", map[string]any{"specId": specID, "machine": map[string]any{"name": "x", "initialState": "a", "states": []any{}}})
	if !isErr || !strings.Contains(text, "Problems:") {
		t.Fatalf("lint error: %v %s", isErr, text)
	}

	var m struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	f.callJSON("upsert_state_machine", map[string]any{"specId": specID, "machine": rawJSON(orderMachine)}, &m)
	if m.ID == "" || !m.Enabled {
		t.Fatalf("machine = %+v", m)
	}

	var sim struct {
		Steps []struct {
			Result   map[string]any `json:"result"`
			Instance struct {
				State      string         `json:"state"`
				Attributes map[string]any `json:"attributes"`
			} `json:"instance"`
		} `json:"steps"`
	}
	f.callJSON("simulate_state_machine", map[string]any{"machineId": m.ID, "events": []map[string]any{{"event": "pay", "attributes": map[string]any{"amount": 5}}}}, &sim)
	if len(sim.Steps) != 1 || sim.Steps[0].Instance.State != "paid" || sim.Steps[0].Instance.Attributes["amount"] != float64(5) {
		t.Fatalf("simulation = %+v", sim)
	}

	var b recordResult
	f.callJSON("upsert_state_binding", map[string]any{
		"scope": "operation", "targetId": opID, "machineId": m.ID, "outputKey": "order", "mode": "query",
		"instanceKey": map[string]any{"sourceType": "path", "sourceKey": "id"},
	}, &b)
	if !b.Record.Enabled {
		t.Fatalf("binding = %+v", b)
	}

	var del struct {
		Removed []removedRecord `json:"removed"`
	}
	f.callJSON("delete_config", map[string]any{"kind": "state_machine", "id": m.ID}, &del)
	if len(del.Removed) != 2 || del.Removed[1].Kind != "state_binding" {
		t.Fatalf("removed = %+v", del.Removed)
	}
}

const petsSpecV2 = `openapi: 3.0.0
info: {title: Pets, version: "2"}
paths:
  /pets/{id}:
    get:
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
      responses:
        "200": {description: ok}
  /pets:
    get:
      responses:
        "200": {description: ok}
`

func TestSpecUpdate(t *testing.T) {
	f := newFixture(t, Options{})
	specID, opID := f.createPets()
	f.call("upsert_response", map[string]any{"operationId": opID, "name": "ok", "body": `{}`})

	var preview struct {
		Rev      int64 `json:"rev"`
		PlanHash string
		Summary  struct {
			Unchanged, Modified, Added int
		} `json:"summary"`
	}
	f.callJSON("preview_spec_update", map[string]any{"specId": specID, "content": petsSpecV2}, &preview)
	if preview.PlanHash == "" || preview.Summary.Added != 1 {
		t.Fatalf("preview = %+v", preview)
	}

	if text, isErr := f.try("apply_spec_update", map[string]any{"specId": specID, "content": petsSpecV2, "rev": preview.Rev, "planHash": "stale"}); !isErr || !strings.Contains(text, "plan changed") {
		t.Fatalf("stale plan: %v %s", isErr, text)
	}
	if text, isErr := f.try("apply_spec_update", map[string]any{"specId": specID, "content": petsSpecV2, "rev": 0, "planHash": ""}); !isErr || !strings.Contains(text, "rev is required") {
		t.Fatalf("no rev: %v %s", isErr, text)
	}

	var applied struct {
		Spec struct {
			Record struct {
				Version    string `json:"version"`
				Operations []struct {
					ID        string `json:"id"`
					Responses int    `json:"responses"`
				} `json:"operations"`
			} `json:"record"`
		} `json:"spec"`
	}
	f.callJSON("apply_spec_update", map[string]any{"specId": specID, "content": petsSpecV2, "rev": preview.Rev, "planHash": preview.PlanHash}, &applied)
	ops := applied.Spec.Record.Operations
	if applied.Spec.Record.Version != "2" || len(ops) != 2 {
		t.Fatalf("applied = %+v", applied)
	}
	kept := false
	for _, op := range ops {
		kept = kept || op.ID == opID
	}
	if !kept {
		t.Fatalf("operation %s lost its ID: %+v", opID, ops)
	}
}

func TestAIScenarioUpsert(t *testing.T) {
	f := newFixture(t, Options{})
	var sc struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		ResponseKind string `json:"responseKind"`
		Enabled      bool   `json:"enabled"`
	}
	f.callJSON("upsert_ai_scenario", map[string]any{"name": " outage ", "responseKind": "error", "statusCode": 503, "instructions": "say the service is down"}, &sc)
	if sc.Name != "outage" || sc.ResponseKind != "error" || !sc.Enabled {
		t.Fatalf("scenario = %+v", sc)
	}
	f.callJSON("upsert_ai_scenario", map[string]any{"scenarioId": sc.ID, "enabled": false}, &sc)
	if sc.Name != "outage" || sc.Enabled {
		t.Fatalf("updated = %+v", sc)
	}
	if text, isErr := f.try("upsert_ai_scenario", map[string]any{"name": "OUTAGE"}); !isErr {
		t.Fatalf("duplicate name accepted: %s", text)
	}
}

// rawJSON passes s through as a JSON argument.
func rawJSON(s string) json.RawMessage { return json.RawMessage(s) }
