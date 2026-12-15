package mcp

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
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

func TestPrompts(t *testing.T) {
	f := newFixture(t, Options{})
	ctx := context.Background()
	list, err := f.session.ListPrompts(ctx, nil)
	if err != nil || len(list.Prompts) != 4 {
		t.Fatalf("prompts: %v %+v", err, list)
	}
	res, err := f.session.GetPrompt(ctx, &sdk.GetPromptParams{Name: "crud-with-collections", Arguments: map[string]string{"specId": "s1", "resource": "pets"}})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Messages[0].Content.(*sdk.TextContent).Text
	for _, want := range []string{"spec s1", "collection named pets", `outputKey "pet"`, "send_test_request"} {
		if !strings.Contains(text, want) {
			t.Errorf("prompt lacks %q:\n%s", want, text)
		}
	}
	// Every tool a prompt names exists.
	tools, _ := f.session.ListTools(ctx, nil)
	names := map[string]bool{}
	for _, tool := range tools.Tools {
		names[tool.Name] = true
	}
	for _, p := range prompts {
		args := map[string]string{}
		for _, a := range p.args {
			args[a.name] = "x"
		}
		for _, word := range strings.FieldsFunc(p.text(args), func(r rune) bool { return !(r == '_' || r >= 'a' && r <= 'z') }) {
			if strings.Contains(word, "_") && (strings.HasPrefix(word, "get_") || strings.HasPrefix(word, "upsert_") || strings.HasPrefix(word, "send_") || strings.HasPrefix(word, "configure_") || strings.HasPrefix(word, "create_") || strings.HasPrefix(word, "simulate_")) && !names[word] {
				t.Errorf("prompt %s names unknown tool %s", p.name, word)
			}
		}
	}
	if _, err := f.session.GetPrompt(ctx, &sdk.GetPromptParams{Name: "stateful-flow", Arguments: map[string]string{"specId": "s1"}}); err == nil {
		t.Error("missing required argument accepted")
	}
	ro := newFixture(t, Options{ReadOnly: true})
	if list, _ := ro.session.ListPrompts(ctx, nil); list != nil && len(list.Prompts) != 0 {
		t.Errorf("read-only server offers prompts: %+v", list.Prompts)
	}
}
