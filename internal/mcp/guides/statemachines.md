# State machines through MCP

Design the machine, check it with `simulate_state_machine` (nothing is stored), store it with `upsert_state_machine`, then connect requests with `upsert_state_binding`.

```json
{"tool": "simulate_state_machine", "arguments": {
  "machine": {"name": "order", "visibility": "session", "initialState": "created",
    "states": [{"name": "created"}, {"name": "paid"}, {"name": "shipped", "final": true}],
    "transitions": [
      {"event": "pay", "from": ["created"], "to": "paid"},
      {"event": "ship", "from": ["paid"], "to": "shipped"}
    ]},
  "events": [{"event": "pay"}, {"event": "ship"}, {"event": "pay"}]
}}
```

A binding in `event` mode sends an event (here on `POST /orders/{id}/pay`); `query` mode only reads the instance (on `GET /orders/{id}`):

```json
{"tool": "upsert_state_binding", "arguments": {
  "scope": "operation", "targetId": "<operationId>", "machineId": "<id>", "outputKey": "order",
  "mode": "event", "event": {"sourceType": "literal", "sourceKey": "pay"},
  "instanceKey": {"sourceType": "path", "sourceKey": "id"}
}}
```

Answer with `{{.State.order.state}}`, and add a 409 response for `{"source": "state", "key": "order._status", "operator": "eq", "value": "rejected"}`. Session machines keep instances per session: pass a `session` to `send_test_request`.
