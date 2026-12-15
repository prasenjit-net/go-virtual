package mcp

// instructions is sent to every client at initialize; most put it in the
// model's system prompt. Keep it short: details live in get_guide.
func instructions(readOnly bool) string {
	text := `go-virtual is an API virtualisation server. You configure it through these tools; it then serves mock traffic on every path outside /_api, /_ui, /_docs and /_mcp.

Mental model
- A spec is an OpenAPI 3 document with a basePath. Its operations (method + path) are derived from the document: you never create operations, you change the document.
- Each operation has response configs. A request is answered by the first enabled response, in ascending priority order (0 first), whose conditions all match. A response's body and headers are Go templates ({{.Path.id}}, {{.Query.page}}, {{.Body.user.name}}, {{faker "name.full"}}, ...).
- No response matched: the spec's example (if useExampleFallback is on), else 404.
- Modes: mock by default. A spec's modePolicy can turn proxy (forward to backendUri, optionally record responses) or AI (generate a response) on, each conditionally.
- Pipelines run before matching: script bindings (Starlark), validation rules, collection mappings (CRUD on session-backed collections) and state machine bindings, at spec scope, then operation scope, ordered by "order". Their results are condition sources (script, validation, collection, state) and template data (.Script.<outputKey>, .Validation.<rule>, .Collection.<outputKey>, .State.<outputKey>). A response's own pipeline runs after it is chosen, before its template renders.

Request order: route match -> session -> recorded response -> spec pipeline -> proxy check -> operation pipeline -> response matching -> response pipeline -> template render.

How to work
1. Start with get_overview. Before changing an operation, call get_operation: it shows parameters, the responses the spec declares, the response configs in match order and the effective pipeline.
2. Before writing templates, conditions, scripts, collection mappings, validation rules or state machines, read the matching guide with get_guide. Copy its examples.
3. Every record carries "rev". Pass the rev you read when you update; a conflict means someone changed it: read again and retry.
4. Write results include "warnings". Fix them: they mean the configuration will not do what you probably meant.
5. After every change, call send_test_request with a real request and read the result and its trace (matchedConfigId, pipeline, schemaCheck). Do not report success until a test request shows it.
6. IDs: specs and responses have generated IDs; operation IDs come from get_spec. Paths in send_test_request include the spec's basePath.

Which tool
- Responses: upsert_response, clone_response. Spec settings, proxy and AI mode: configure_spec.
- Pipeline steps (scope + targetId to create, the step's ID to update): upsert_script_binding (after upsert_script), upsert_validation_rule, upsert_collection_mapping, upsert_state_binding (after upsert_state_machine). Order them with reorder_pipeline.
- Try before storing: test_script runs a script, simulate_state_machine runs a machine; neither stores anything.
- Change a spec's document with preview_spec_update, then apply_spec_update with its rev and planHash: configuration follows renamed operations. Never delete and recreate a spec to change its document.
- Read any one record in full with get_config; delete with delete_config (it lists everything removed with it).
- Collections and session state machines are per session: pass the same session to every send_test_request of a flow.`
	if readOnly {
		text += `

This server is read-only: you can inspect configuration and send test requests, but not change anything.`
	}
	return text
}
