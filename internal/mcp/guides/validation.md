# Validation rules through MCP

A rule is a named condition tree at spec or operation scope. It runs before response matching and always gives a result: `_status` is `pass` or `fail`, plus the `onSuccess` or `onFailure` properties. A failing rule skips the rest of its scope's pipeline; the request is still answered by response matching, so add a response for the failure.

```json
{"tool": "upsert_validation_rule", "arguments": {
  "scope": "operation", "targetId": "<operationId>", "name": "body_ok",
  "conditionTree": {"operator": "AND", "children": [
    {"condition": {"source": "body", "key": "email", "operator": "exists"}},
    {"condition": {"source": "body", "key": "age", "operator": "gte", "value": "18"}}
  ]},
  "onFailure": {"error": "email and an age of 18 or more are required"}
}}
{"tool": "upsert_response", "arguments": {
  "operationId": "<operationId>", "name": "invalid", "priority": 0, "statusCode": 400,
  "conditions": [{"source": "validation", "key": "body_ok._status", "operator": "eq", "value": "fail"}],
  "body": "{\"error\": \"{{.Validation.body_ok.error}}\"}"
}}
```

Names must be identifiers (`^[a-zA-Z_][a-zA-Z0-9_]*$`): they are template keys.
