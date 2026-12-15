# Response configs through MCP

A request to an operation is answered by the first **enabled** response config, in ascending `priority`, whose conditions all match. A `conditionTree` (AND/OR/NOT) replaces the flat `conditions` list when set. If none matches: the document's example when the spec has `useExampleFallback`, else 404.

## Create

```json
{"tool": "upsert_response", "arguments": {
  "operationId": "<from get_spec>", "name": "admin user", "priority": 0, "statusCode": 200,
  "conditions": [{"source": "header", "key": "x-role", "operator": "eq", "value": "admin"}],
  "headers": {"Content-Type": "application/json"},
  "body": "{\"id\": \"{{.Path.id}}\", \"role\": \"admin\"}"
}}
```

## Update only some fields

```json
{"tool": "upsert_response", "arguments": {"responseId": "<id>", "rev": 3, "statusCode": 201, "delay": 250}}
```

## OR conditions

```json
{"conditionTree": {"operator": "OR", "children": [
  {"condition": {"source": "query", "key": "status", "operator": "eq", "value": "sold"}},
  {"condition": {"source": "query", "key": "status", "operator": "eq", "value": "pending"}}
]}}
```

Remove a tree with `"clearConditionTree": true`.

## Tags

Responses carry a tag (default `default`). A spec's `enabledTags` limits which tagged responses are served, which lets one spec hold several scenarios.
