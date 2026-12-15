package mcp

import (
	"strings"
	"testing"
)

const shopSpec = `openapi: 3.0.0
info: {title: Shop, version: "1"}
paths:
  /pets:
    post:
      operationId: createPet
      responses:
        "201": {description: created}
  /pets/{id}:
    get:
      operationId: getPet
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
      responses:
        "200": {description: ok}
        "404": {description: missing}
  /orders/{id}/pay:
    post:
      operationId: payOrder
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
      responses:
        "200": {description: ok}
        "409": {description: conflict}
`

// createShop creates shopSpec and returns its operation IDs by
// operationId.
func (f *fixture) createShop() map[string]string {
	f.t.Helper()
	var spec struct {
		Record struct {
			ID         string `json:"id"`
			Operations []struct {
				ID          string `json:"id"`
				OperationID string `json:"operationId"`
			} `json:"operations"`
		} `json:"record"`
	}
	f.callJSON("create_spec", map[string]any{"content": shopSpec, "basePath": "/shop"}, &spec)
	ops := map[string]string{"spec": spec.Record.ID}
	for _, op := range spec.Record.Operations {
		ops[op.OperationID] = op.ID
	}
	return ops
}

func (f *fixture) send(args map[string]any) testResult {
	f.t.Helper()
	var res testResult
	f.callJSON("send_test_request", args, &res)
	return res
}

// The collections guide's flow: insert on POST, find-one on GET, 404 when
// missing.
func TestCollectionGuideFlow(t *testing.T) {
	f := newFixture(t, Options{})
	ops := f.createShop()

	f.call("upsert_collection_mapping", map[string]any{
		"scope": "operation", "targetId": ops["createPet"], "collectionName": "pets",
		"operation": "insert", "outputKey": "pet",
		"dataRules": []map[string]any{{"targetField": "name", "sourceType": "body", "sourceKey": "name"}},
	})
	f.call("upsert_response", map[string]any{"operationId": ops["createPet"], "name": "created", "statusCode": 201,
		"body": `{"id": "{{.Collection.pet._id}}", "name": "{{.Collection.pet.name}}"}`})
	f.call("upsert_collection_mapping", map[string]any{
		"scope": "operation", "targetId": ops["getPet"], "collectionName": "pets",
		"operation": "find-one", "outputKey": "pet",
		"filterRules": []map[string]any{{"targetField": "_id", "sourceType": "path", "sourceKey": "id"}},
	})
	f.call("upsert_response", map[string]any{"operationId": ops["getPet"], "name": "missing", "priority": 0, "statusCode": 404,
		"conditions": []map[string]any{{"source": "collection", "key": "pet._status", "operator": "eq", "value": "not_found"}},
		"body":       `{"error": "not found"}`})
	f.call("upsert_response", map[string]any{"operationId": ops["getPet"], "name": "found", "priority": 10,
		"body": `{"name": "{{.Collection.pet.name}}"}`})

	created := f.send(map[string]any{"method": "POST", "path": "/shop/pets", "session": "s1", "body": `{"name": "Rex"}`})
	if created.Status != 201 || !strings.Contains(created.Body, `"Rex"`) {
		t.Fatalf("create = %+v", created)
	}
	id := between(created.Body, `"id": "`, `"`)
	if got := f.send(map[string]any{"method": "GET", "path": "/shop/pets/" + id, "session": "s1"}); got.Status != 200 || !strings.Contains(got.Body, "Rex") {
		t.Fatalf("get = %+v", got)
	}
	if got := f.send(map[string]any{"method": "GET", "path": "/shop/pets/nope", "session": "s1"}); got.Status != 404 {
		t.Fatalf("missing = %+v", got)
	}
	if got := f.send(map[string]any{"method": "GET", "path": "/shop/pets/" + id, "session": "s2"}); got.Status != 404 {
		t.Fatalf("other session = %+v", got)
	}
}

// The state machines guide's flow: pay once, then a second pay is rejected.
func TestStateMachineGuideFlow(t *testing.T) {
	f := newFixture(t, Options{})
	ops := f.createShop()

	machine := map[string]any{"name": "order", "visibility": "session", "initialState": "created",
		"states": []map[string]any{{"name": "created"}, {"name": "paid"}, {"name": "shipped", "final": true}},
		"transitions": []map[string]any{
			{"event": "pay", "from": []string{"created"}, "to": "paid"},
			{"event": "ship", "from": []string{"paid"}, "to": "shipped"},
		}}
	var sim struct {
		Steps []struct {
			Result map[string]any `json:"result"`
		} `json:"steps"`
	}
	f.callJSON("simulate_state_machine", map[string]any{"machine": machine,
		"events": []map[string]any{{"event": "pay"}, {"event": "ship"}, {"event": "pay"}}}, &sim)
	if len(sim.Steps) != 3 || sim.Steps[2].Result["_status"] != "rejected" {
		t.Fatalf("simulation = %+v", sim)
	}

	var m struct {
		ID string `json:"id"`
	}
	f.callJSON("upsert_state_machine", map[string]any{"specId": ops["spec"], "machine": machine}, &m)
	f.call("upsert_state_binding", map[string]any{
		"scope": "operation", "targetId": ops["payOrder"], "machineId": m.ID, "outputKey": "order",
		"mode": "event", "event": map[string]any{"sourceType": "literal", "sourceKey": "pay"},
		"instanceKey": map[string]any{"sourceType": "path", "sourceKey": "id"},
	})
	f.call("upsert_response", map[string]any{"operationId": ops["payOrder"], "name": "conflict", "priority": 0, "statusCode": 409,
		"conditions": []map[string]any{{"source": "state", "key": "order._status", "operator": "eq", "value": "rejected"}},
		"body":       `{"state": "{{.State.order.state}}"}`})
	f.call("upsert_response", map[string]any{"operationId": ops["payOrder"], "name": "paid", "priority": 10,
		"body": `{"state": "{{.State.order.state}}"}`})

	first := f.send(map[string]any{"method": "POST", "path": "/shop/orders/1/pay", "session": "s1"})
	if first.Status != 200 || !strings.Contains(first.Body, `"paid"`) {
		t.Fatalf("first pay = %+v", first)
	}
	if again := f.send(map[string]any{"method": "POST", "path": "/shop/orders/1/pay", "session": "s1"}); again.Status != 409 {
		t.Fatalf("second pay = %+v", again)
	}
}

func between(s, start, end string) string {
	i := strings.Index(s, start)
	if i < 0 {
		return ""
	}
	s = s[i+len(start):]
	if j := strings.Index(s, end); j >= 0 {
		return s[:j]
	}
	return s
}
