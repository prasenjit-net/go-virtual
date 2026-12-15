# Working with go-virtual through MCP

## The loop

1. `get_overview`: which specs exist, their base paths and modes.
2. `get_spec` → operation IDs. `get_operation` → parameters, the responses the document declares, the response configs in match order, the effective pipeline.
3. Change one thing (`upsert_response`, `configure_spec`, ...). Read the `warnings` in the result.
4. `send_test_request` with a request that should hit the change. Read `status`, `body` and `trace.matchedConfigId`. Repeat until the test shows the behaviour.

## Example: mock GET /pets/{id} with a 404 for id 0

Upload the document (or find the spec with `get_overview`):

```json
{"tool": "create_spec", "arguments": {"content": "openapi: 3.0.0\n...", "basePath": "/petstore"}}
```

The result lists operations; say `GET /pets/{id}` has ID `op-123`. The specific case goes first (lower priority number):

```json
{"tool": "upsert_response", "arguments": {
  "operationId": "op-123", "name": "missing pet", "priority": 0, "statusCode": 404,
  "conditions": [{"source": "path", "key": "id", "operator": "eq", "value": "0"}],
  "headers": {"Content-Type": "application/json"},
  "body": "{\"error\": \"pet {{.Path.id}} not found\"}"
}}
```

Then the general case, without conditions:

```json
{"tool": "upsert_response", "arguments": {
  "operationId": "op-123", "name": "found", "priority": 10, "statusCode": 200,
  "headers": {"Content-Type": "application/json"},
  "body": "{\"id\": {{.Path.id}}, \"name\": \"{{faker \"name.first\"}}\"}"
}}
```

Check both:

```json
{"tool": "send_test_request", "arguments": {"method": "GET", "path": "/petstore/pets/0"}}
{"tool": "send_test_request", "arguments": {"method": "GET", "path": "/petstore/pets/7"}}
```

## Example: proxy to a real backend, then mock

```json
{"tool": "configure_spec", "arguments": {"specId": "spec-1", "backendUri": "http://localhost:9000",
  "proxy": {"enabled": true}}}
```

Every request no response config answers is forwarded and, unless `disableRecording`, recorded as a response config. Turn it off with `"proxy": {"enabled": false}`. Test requests are only forwarded when the server allows it (`mcp.allowProxyRequests`).

## Rules of thumb

- Operations come from the document. To add an endpoint, change the document (re-import), not the operation list.
- Priorities: leave gaps (0, 10, 20) so a case can be put in between later.
- Updates change only the fields you send. `[]` and `{}` clear a list or map.
- Pass the `rev` you read. On a conflict, read again.
- Paths in `send_test_request` include the spec's base path.
