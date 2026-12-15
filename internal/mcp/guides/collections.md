# Collection mappings through MCP

Collections are per-session document lists, so pass the same `session` to every `send_test_request` of a flow. A mapping runs one operation and puts the result under `.Collection.<outputKey>`: the document's fields plus `_status` (`success`, `not_found`, `error`), or for `find-many` a list of documents.

A create-then-read pair on `POST /pets` and `GET /pets/{id}`:

```json
{"tool": "upsert_collection_mapping", "arguments": {
  "scope": "operation", "targetId": "<POST /pets operationId>", "collectionName": "pets",
  "operation": "insert", "outputKey": "pet",
  "dataRules": [{"targetField": "name", "sourceType": "body", "sourceKey": "name"}]
}}
{"tool": "upsert_collection_mapping", "arguments": {
  "scope": "operation", "targetId": "<GET /pets/{id} operationId>", "collectionName": "pets",
  "operation": "find-one", "outputKey": "pet",
  "filterRules": [{"targetField": "_id", "sourceType": "path", "sourceKey": "id"}]
}}
```

Then respond with `{{.Collection.pet._id}}` / `{{.Collection.pet.name}}`, and add a 404 response with condition `{"source": "collection", "key": "pet._status", "operator": "eq", "value": "not_found"}` at a lower priority number. `insert` creates `_id`.
