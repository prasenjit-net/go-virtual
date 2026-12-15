# Scripts through MCP

A script is stored once and run by bindings. It defines `run(req)` and returns a dict; the binding's `outputKey` names the result.

1. Try the source first; nothing is stored:

```json
{"tool": "test_script", "arguments": {
  "source": "def run(req):\n    qty = int(req.query(\"qty\", \"1\"))\n    return {\"total\": qty * 5}\n",
  "request": {"query": {"qty": "3"}}
}}
```

2. Store it, then attach it where it should run (spec, operation or response scope):

```json
{"tool": "upsert_script", "arguments": {"name": "price", "source": "<the source>"}}
{"tool": "upsert_script_binding", "arguments": {"scope": "operation", "targetId": "<operationId>", "scriptId": "<id>", "outputKey": "price"}}
```

3. Use the result: `{{.Script.price.total}}` in a body, or a condition `{"source": "script", "key": "price.total", "operator": "gt", "value": "10"}`. Check with `send_test_request`.

`req.path(name, default)`, `req.query(...)`, `req.header(...)` and `req.body(path, default)` read the request; `log(...)` lines show in `test_script` and in traces.
