# MCP Server Plan

Status: done (PR 1: MCP1; PR 2: MCP2 + MCP3; PR 3: MCP4 + MCP5; PR 4: MCP6).

## Goal

Let an LLM agent (Claude Code, Codex, or any MCP client) connect to a running go-virtual server and configure it fully: upload or replace specs, set mock/proxy/AI modes, write response configs, build the processing pipeline at spec, operation and response scope, write scripts and state machines, and check the result by sending test requests.

The agent must also arrive knowing how go-virtual works, without the user explaining it. The server teaches it through its instructions, the tool schemas, guides and the errors it returns.

After this plan:

- `go-virtual serve` can expose an MCP endpoint at `/_mcp` (Streamable HTTP), turned on in config and protected by a bearer token.
- About 25 task-shaped tools cover configuration and checking. They are not one per admin route: the admin API has about 150 routes, and that many tools would degrade tool choice and waste context.
- A new `internal/admin` package holds the write logic that today lives in the gin handlers. MCP tools and those handlers both call it, so the two paths cannot drift.
- `send_test_request` runs a request through the real proxy engine and returns the response with its full trace (matched response config, every pipeline step's output, schema check). The agent can check its own work.

## Non-goals (for this plan)

- Runtime data tools (global store, collection documents, state machine instances and seeds, sessions). They can be added later on the same facade.
- Archives, stats and AI provider settings.
- Moving all ~150 admin routes into the facade. Only the logic the MCP tools need moves; the other routes stay as they are.
- OAuth. A static bearer token is enough for a local or internal developer tool. OAuth can come later if go-virtual is ever hosted for many users.
- Changing the admin REST API's behaviour or shapes.

---

## Constraints found in the current code

1. **Business logic sits in the handlers as well as in the catalog.** The catalog (`cat.Update`, `rules.go`) does validation, references, cascades and revisions. But the handlers add steps of their own that the catalog does not:
   - `CreateSpec` (`handler_specs.go`) parses the content with `h.parser.Parse`, applies the name and description overrides and sets `EnabledTags = []string{}`.
   - `UpdateSpec` applies a `models.SpecUpdate` field by field. Clearing `BackendURI` also turns off proxy in the mode policy (`setSpecModePolicy`).
   - Response create and update (`handler_responses.go`) set `Tag = models.DefaultTagName` when it is empty, validate a collection response (`cr.Validate()`) and check it against the operation (`collResponseSvc.ValidateAgainstOperation`).
   - State machine create and update (`handler_state_machines.go`) run `statemachine.Normalize` and `statemachine.Lint`.
   - Pipeline reorder (`handler_pipeline.go`) checks each step's kind and scope, refuses validations at response scope and spaces orders `i*10`.
   - Reimport planning (`handler_specs_reimport.go`, about 500 lines) lives in the handler.

   **An MCP-only copy of this logic would drift.** It has to move into a shared package that the handlers call too.

2. **Handler errors are tied to HTTP.** `notFoundErr` and `badRequestErr` and `writeStoreError` turn errors into status codes. The facade needs error types that neither layer owns.

3. **Revisions come from three places.** `clientRev` reads `If-Match`, or else a `rev` in the body; `deleteRev` reads `If-Match` or `?rev=`. The facade takes a plain `rev int64` (0 = unchecked) and leaves reading it to each transport.

4. **Traces are only made for traced specs.** About eight sites in `internal/proxy/engine.go` check `spec.Tracing` before calling `recordTrace`. `send_test_request` needs a trace for every request it sends, whatever the spec's setting, and must not add it to the trace list when the spec is not traced.

5. **The trace already holds what an agent needs to debug.** `models.Trace` has `MatchedConfigID`, `MatchedConfig`, `Mode`, `ResponseSource`, `ProxySkippedReason`, `AISkippedReason`, `Pipeline` (the ordered step timeline with outputs, and `Aborted` on the failing validation) and `SchemaCheck`. No new capture code is needed, only a way to collect it for one request.

6. **The admin API has no authentication.** It depends on `http.CrossOriginProtection` (`internal/api/cors.go`) to stop browsers from writing config cross-origin. Non-browser clients get through. `/_mcp` is a new way to write config, so it needs its own guard: a token, plus the Origin check the MCP spec requires against DNS rebinding.

7. **`originPolicy` sends unknown paths to mock CORS.** `/_mcp` has to be added beside `/_api`, `/_ui` and `/_docs` as a reserved path, or mock CORS headers would be applied to it.

8. **Headless mode registers no admin routes.** The MCP endpoint must not be mounted there either.

9. **The catalog can be read-only** (`catalog.Options.ReadOnly`, or a backend that reports it). Writes then fail with `ErrReadOnly`. In that mode the MCP server registers only its read tools.

10. **Mode policy is spec-scoped.** `PUT /specs/:id/mode-policy` and `SpecUpdate.ModePolicy` are the only places proxy and AI are configured (`ConditionalModeConfig`: `Enabled`, `DisableRecording`, `Conditions`, `ConditionTree`). `SpecUpdate.Mode` and `ProxyMode` are legacy fields kept for compatibility; the MCP tools leave them out.

11. **The docs are HTML.** `docs/*.html` (15 pages) are served at `/_docs`. The MCP guides should come from the same source, not from a second copy.

---

## Design

### 1. Packages

```
internal/admin/             — no gin, no net/http (except verify.go)
  service.go                — Service struct and constructor
  errors.go                 — NotFound, Invalid, Conflict, ReadOnly
  specs.go                  — CreateSpec, UpdateSpec, PreviewReimport, ApplyReimport
  responses.go              — UpsertResponse, CloneResponse
  pipeline.go               — UpsertScriptBinding, UpsertValidationRule,
                              UpsertCollectionMapping, UpsertStateBinding, ReorderPipeline
  assets.go                 — UpsertScript, TestScript, UpsertStateMachine,
                              SimulateStateMachine, UpsertAIScenario
  delete.go                 — Delete(kind, id, rev) → removed records
  views.go                  — Overview, SpecView, OperationView, PipelineView
  warnings.go               — checks that warn without refusing
  verify.go                 — SendTestRequest
internal/mcp/
  server.go                 — builds the mcp.Server, its instructions and tool set
  http.go                   — Streamable HTTP handler, token and Origin checks
  tools_read.go, tools_specs.go, tools_responses.go,
  tools_pipeline.go, tools_assets.go, tools_verify.go
  guides.go                 — get_guide tool, guide resources
  prompts.go                — workflow prompts
docs/guides/*.md            — the guide text (go:embed)
```

`admin.Service` holds the same things the API handler gets today: the catalog, the parser, the collection-response service, the state machine service, the proxy engine, the tracing service, the script engine and timeout, and the AI generator. `api.NewHandler` builds one and keeps it, so the handlers and MCP share the same instance.

### 2. Facade rules

- **Move, never copy.** Each facade method holds the logic that its handler held. The handler becomes: bind JSON → read the revision → call the method → map the error → write the JSON. The existing handler tests then check the shared logic.
- **Typed inputs, plain Go results.** Methods take `context.Context` and an input struct and return models or view structs. Input structs carry `jsonschema` tags so the MCP layer can use them (or a thin wrapper) as tool inputs.
- **Revision as an argument.** Every write takes `Rev int64`. 0 means unchecked, as today.
- **Errors** (`errors.go`):
  - `*NotFoundError{Kind, ID}`
  - `*InvalidError{Problems []Problem}`, where `Problem` is `{Field, Message}`. Lint output, collection-response validation and catalog rule errors all go through it.
  - `*ConflictError{Kind, ID, Rev}`, wrapping the catalog's revision error.
  - `ErrReadOnly`, the catalog's.

  The API maps them to 404 / 400 / 409 / 403 with the same bodies as today. MCP turns them into tool errors (`isError: true`) whose text tells the model what to do next.
- **Warnings are separate from errors.** Write methods return `Result{Record, Warnings []string}`. Warnings never block a write. See §5.
- **Reads go straight to the catalog.** View methods read from `cat.View()` and only combine data; they hold no rules.

### 3. Transport and security

- The official Go SDK, `github.com/modelcontextprotocol/go-sdk/mcp`. `mcp.NewStreamableHTTPHandler` is mounted with `gin.WrapH` at `/_mcp` in `setupRoutes`, after the headless return.
- Stateless use: each tool call stands alone, so no MCP session state is kept, and any instance behind a load balancer can answer.
- New config section:

  ```yaml
  mcp:
    enabled: false          # GOVIRTUAL_MCP_ENABLED
    token: ""               # GOVIRTUAL_MCP_TOKEN; required when enabled
    readOnly: false         # register only the read tools
    allowedOrigins: []      # browser origins let in; requests with no Origin are allowed
    allowProxyRequests: false  # see send_test_request
  ```

  `serve` refuses to start with `mcp.enabled` and an empty token. The token is compared in constant time. A request with an `Origin` header that is not same-origin and not listed gets 403. The `cfg.MCP` keys are CamelCase, so `serve.go` needs `BindEnv` calls for them.
- `originPolicy` gets a `/_mcp` case that skips mock CORS.
- Logging: one INFO line per tool call (`event: mcp_tool`, tool name, duration, ok or error code). Arguments are not logged: they can hold spec content and scripts.
- Metrics: `govirtual_mcp_tool_calls_total{tool,result}` and a duration histogram.
- Optional, later: `go-virtual mcp --stdio`, which serves the same server over stdio for clients that want a local process. It needs the catalog opened directly, so it cannot run beside a server that holds the file backend's lock. That makes it useful mainly with mongo or memory storage.

How clients connect:

```
claude mcp add --transport http go-virtual http://localhost:8080/_mcp \
  --header "Authorization: Bearer $GOVIRTUAL_MCP_TOKEN"
```

```toml
# ~/.codex/config.toml
[mcp_servers.go-virtual]
url = "http://localhost:8080/_mcp"
bearer_token_env_var = "GOVIRTUAL_MCP_TOKEN"
```

### 4. Tools

Every tool has annotations: `readOnlyHint` for reads, `destructiveHint` for `delete_config` and `apply_spec_update`, and `openWorldHint` for `send_test_request` when proxying is allowed. Every record a tool returns carries its `rev`.

**Orient (read-only)**

| Tool | Input | Returns |
|---|---|---|
| `get_overview` | — | Specs (id, name, basePath, enabled, mode policy summary, operation count, response count), integrity issues, read-only flag, AI provider status |
| `get_spec` | `specId` | The spec's settings, its operations (id, method, full path, number of responses), orphans, spec-scope pipeline |
| `get_operation` | `operationId` | Parameters, request body and response schemas, examples, response configs in priority order, and the **effective pipeline**: spec → operation steps, then each response's own steps |
| `get_pipeline` | `scope`, `targetId` | That scope's steps in run order, with kind, id, order, outputKey or rule name |
| `list_traces` | `specId?`, `operationId?`, `limit` | Trace summaries |
| `get_trace` | `traceId` | The full trace |
| `get_guide` | `topic` | Guide text (§6) |

**Specs**

| Tool | Input | Notes |
|---|---|---|
| `create_spec` | `content`, `basePath?`, `name?`, `description?` | Content is YAML or JSON. Returns the spec and its operations, so the agent need not call `get_spec`. |
| `configure_spec` | `specId`, `rev?`, and any of: `name`, `basePath`, `description`, `enabled`, `tracing`, `useExampleFallback`, `signatureHeaders`, `backendUri`, `modePolicy` | One tool for what the UI spreads over eight endpoints. Uses `admin.UpdateSpec` (the `SpecUpdate` logic without the legacy `mode` and `proxyMode`). |
| `preview_spec_update` | `specId`, `content`, `moves?` | The reimport plan: kept, moved, new and orphaned operations, plus warnings. Returns a `planToken`. |
| `apply_spec_update` | `specId`, `content`, `moves?`, `rev` | Applies the change. Must be given the spec `rev` that the preview showed, so nothing applies over a change made since. |

**Responses**

| Tool | Input | Notes |
|---|---|---|
| `upsert_response` | `operationId`, `id?`, `rev?`, `name`, `priority`, `statusCode`, `conditions?` or `conditionTree?`, `headers?`, `body?`, `tag?`, `delay?`, `collectionResponse?` | No `id` creates the config. With an `id` the input replaces the stored config. Default tag, collection-response validation and template checks run here. |
| `clone_response` | `responseId`, `name?` | |

**Pipeline.** All four upsert tools take `scope` (`spec` / `operation` / `response`) and `targetId`, so the model learns one pattern. `order` is optional; by default the step goes last in its scope.

| Tool | Specific input |
|---|---|
| `upsert_script_binding` | `scriptId`, `outputKey`, `enabled` |
| `upsert_validation_rule` | `name`, `conditionTree`, `onSuccess`, `onFailure` (refused at response scope) |
| `upsert_collection_mapping` | `collectionName`, `operation`, `filterRules`, `dataRules`, `outputKey` |
| `upsert_state_binding` | `machineId`, `mode` (event/query), `event`, `instanceKey`, `idempotencyKey`, `attributes`, `when`, `outputKey` |
| `reorder_pipeline` | `scope`, `targetId`, `steps: [{kind, id}]` in the order wanted |

**Assets**

| Tool | Input | Notes |
|---|---|---|
| `upsert_script` | `id?`, `rev?`, `name`, `source`, `enabled` | Compiles the source and returns syntax errors as an `InvalidError`. |
| `test_script` | `scriptId` or `source`, `request` (method, path, headers, query, body), `specId?` | Same as `/scripts/test-source`. |
| `upsert_state_machine` | `specId`, `id?`, `rev?`, the definition | Normalize and lint; lint problems are returned and block the write as today. |
| `simulate_state_machine` | definition or `machineId`, `events` | Nothing stored. |
| `upsert_ai_scenario` | `id?`, `rev?`, `name`, `instructions`, `statusCode`, `enabled` | |

**Delete**

| Tool | Input | Returns |
|---|---|---|
| `delete_config` | `kind` (spec, response, script_binding, validation_rule, collection_mapping, state_binding, script, state_machine, ai_scenario, orphan), `id`, `rev?` | The records the delete removed, cascades included (e.g. "removed spec X and 14 responses, 3 bindings"). The catalog transaction already tracks changed refs (`Tx.changedRefs`); `catalog.Update` needs a way to hand them back, or the facade diffs the snapshot before and after. |

One delete tool means one destructive tool for the client to gate, and the model does not have to choose among nine.

**Verify**

| Tool | Input | Returns |
|---|---|---|
| `send_test_request` | `method`, `path` (full path, base path included), `query?`, `headers?`, `body?`, `session?`, `aiScenario?` | Status, headers, body (cut at 64 KiB, with a note when cut), and the trace: matched config, mode, response source, skipped reasons, pipeline timeline, schema check |

`admin.SendTestRequest` builds an `http.Request` and runs it through `proxyEngine.ServeHTTP` into a recorder. This is the one place in the facade where an `http.Request` belongs: it is real mock traffic.

Getting the trace (constraint 4): add `proxy.WithTraceCapture(ctx, *models.Trace)`. Each `if spec.Tracing` site becomes `if spec.Tracing || captureRequested(ctx)`. `recordTrace` fills the capture, and only adds the trace to the tracing service (and the WebSocket stream) when `spec.Tracing` is on. The schema check runs for captured requests too.

Proxy traffic: when the request would be forwarded to a real backend, the engine checks a context flag. If `mcp.allowProxyRequests` is off it does not forward, and returns `502` with `ProxySkippedReason = "proxy disabled for MCP test requests"`. Without this, a mock-configuration tool could make the server send arbitrary requests to backends.

### 5. Write-time warnings

These checks never block a write; they make the model's mistakes visible straight away. They run after a successful write, on the new snapshot:

- A condition or template refers to `script.<key>`, `collection.<key>`, `state.<key>` or `validation.<name>`, and no step with that output key or rule name is in a scope that runs before this response.
- A body or header template does not parse (`template` package parse only, no render). This one could be an error rather than a warning; decide in MCP3 by checking whether the UI would ever store an unparseable template on purpose.
- A response has the same priority as another on the same operation, and neither has conditions, so one of them can never match.
- A script binding points at a disabled script.
- A collection mapping's filter refers to a request field that the operation's schema does not have.
- `modePolicy.proxy.enabled` is set and `backendUri` is empty.

Each warning is one sentence that names the record and says how to fix it. These checks are pure functions of the snapshot, so the admin API can return the same warnings later if the UI wants them.

### 6. Teaching the agent

Four layers, because clients show each one differently.

1. **Server instructions** (`instructions` in the initialize result; most clients add them to the system prompt). At most about 60 lines:
   - The mental model: spec → operations (derived from the content, never created directly) → response configs (lower priority matched first, conditions decide).
   - Request pipeline order ①–⑧, as in CLAUDE.md; pipeline steps run by `order` within a scope; a failing validation skips the rest of its scope.
   - Mode policy: mock by default; proxy and AI turned on conditionally per spec.
   - The working rules: call `get_overview` first; call `get_operation` before writing to an operation; pass the `rev` you read; call `get_guide` before writing a template, condition, script, collection mapping or state machine; after every change, check it with `send_test_request` and read the trace.
2. **Tool and field descriptions.** The go-sdk builds each tool's JSON Schema from its Go input type. Every field gets a `jsonschema:"description=..."` tag. Closed sets are enums: condition operators, condition sources, collection operations, pipeline kinds, scopes, state binding modes. Descriptions say what a field does at request time, not just its type, e.g. `priority`: "lower numbers are tried first; the first config whose conditions all match is used".
3. **Guides.** `get_guide(topic)` returns markdown; the same text is listed as resources at `govirtual://guides/<topic>`. Clients that support resources can attach them; the tool works for every client. Topics:
   - `overview`, `conditions`, `templating`, `scripting`, `collection-mappings`, `validation-rules`, `state-machines`, `proxy-and-recording`, `ai-mode`, `sessions-and-store`.

   Each guide starts with two or three complete worked examples (the exact tool input to send) and only then gives the reference. Models copy examples far more reliably than they follow prose.
4. **Prompts.** These appear as slash commands in Claude Code. Each is a short workflow written against the tools:
   - `mock-from-examples`: load a spec and make one response per documented status code, with conditions.
   - `proxy-and-record`: point a spec at a backend, record, then switch back to mock.
   - `crud-with-collections`: back an operation set with collection mappings.
   - `stateful-flow`: a state machine plus bindings for an order or payment lifecycle.

**One source for the docs.** Move the reference content of `docs/*.html` into `docs/guides/*.md`, embedded with `go:embed`, and render the HTML pages from it (or, as a first step, keep the HTML and write the guides as markdown beside it; then merge them in MCP6). The reference tables are generated from the code where a registry exists:

- template functions from the template engine's func map,
- condition operators and sources from `internal/condition`,
- Starlark builtins and modules from `internal/scripting`.

A test fails when one of them is missing from its guide, so the guides cannot fall behind the code.

### 7. Instance and catalog behaviour

Nothing special is needed for several instances. Writes go through `cat.Update`, so other instances learn of them through `Watch` as they do today. Since the MCP server keeps no session state, any instance can answer any call. Trace capture is per request and stays on the instance that served it.

---

## Edge cases

- **Large specs.** `create_spec` takes the content inline. A 2 MB spec is large for a model to send but fine for the server. Cap the request body at the admin API's existing limit and say so in the tool description. A later `content_url` input could fetch it instead (non-goal here; it adds outbound requests).
- **The agent repeats a create.** `upsert_*` without an `id` creates a new record each time. The description tells the model to call `get_operation` first and pass `id` to update. Warnings flag duplicate response priorities.
- **Stale revision.** The tool error says: "`<kind>` `<id>` changed (your rev 4, current 6). Read it again with `<tool>` and retry with rev 6." The model can recover without help.
- **The reimport plan goes stale.** `apply_spec_update` takes the spec `rev`; a change since the preview gives a conflict and the model previews again.
- **Read-only catalog.** Write tools are not registered, and the instructions say the server is read-only. If the catalog becomes read-only while running, writes return a tool error naming `ErrReadOnly`.
- **Spec with base path `/_mcp`.** Would be shadowed, as `/_api`, `/_ui` and `/_docs` are today. The catalog does not refuse reserved base paths now; adding that is a separate small change (open question 3).
- **Disabled specs.** `send_test_request` against a disabled spec returns the normal not-found response. The tool result adds a note that the spec is disabled.
- **Session machines and sessions.** `send_test_request` takes `session` and sends it in the configured session header, so an agent can step a session state machine through its states.

---

## Testing

- **Facade.** Unit tests in `internal/admin` (`-tags unit`, memory backend via `catalogtest`), one file per area. They cover what moved from the handlers plus the new combined methods (`UpdateSpec` with mode policy, `Delete` reporting cascades, `OperationView` with the effective pipeline).
- **Handlers.** The existing `internal/api` tests must pass unchanged after each handler is pointed at the facade. That is the check that the move kept behaviour.
- **MCP.** `internal/mcp` tests use the go-sdk's in-memory transport: list tools, check schemas and annotations, call each tool, check that errors are tool errors with the expected text, check that read-only mode registers no write tools.
- **HTTP.** Token missing, wrong and right; foreign Origin refused; `/_mcp` absent in headless mode and when disabled.
- **Trace capture.** `send_test_request` returns a trace for an untraced spec, and that trace is not in `GET /traces`. With tracing on, it is in both.
- **Proxy guard.** With `allowProxyRequests: false`, a request that would be proxied never reaches an `httptest` backend.
- **Guides.** The registry tests from §6.
- **Evals (not in CI).** `test/mcp-evals/`: about ten tasks written as prompts, e.g. "make `GET /pets/{id}` return 404 when id is 0", "proxy `/orders` to http://localhost:9000 and record", "add an order state machine where POST /orders/{id}/pay moves created → paid". A script starts a memory-storage server, runs each prompt through `claude -p` with the MCP server added, then checks the outcome with real requests. Run before releases and after changing instructions or guides.

---

## Phases

### MCP1: facade foundation

`internal/admin` with `Service`, the error types and their mapping in `internal/api`. Move `CreateSpec`, `UpdateSpec` (with mode policy) and response create/update/clone. Point those handlers at the facade. No MCP yet; behaviour unchanged.

### MCP2: endpoint and read tools

`internal/mcp` with the server, instructions, token and Origin checks, config, the `/_mcp` mount and the `originPolicy` case. Read tools: `get_overview`, `get_spec`, `get_operation`, `get_pipeline`, `list_traces`, `get_trace`. First guides (`overview`, `conditions`, `templating`) and `get_guide`.

### MCP3: verify and first writes

`proxy.WithTraceCapture`, the proxy guard, `send_test_request`. Write tools on the MCP1 facade: `create_spec`, `configure_spec`, `upsert_response`, `clone_response`. The warnings framework with the first checks (template parse, duplicate priority, proxy without backend).

At the end of MCP3 an agent can load a spec, mock it and check it.

### MCP4: pipeline and assets

Move binding, validation, mapping, state binding and reorder logic into the facade; point the handlers at it. Tools: the four `upsert_*` step tools, `reorder_pipeline`, `upsert_script`, `test_script`, `upsert_state_machine`, `simulate_state_machine`, `upsert_ai_scenario`, `delete_config`. Warnings that check output keys across scopes. Guides for scripting, collection mappings, validation rules and state machines.

### MCP5: reimport

Move reimport planning into the facade (the largest move). `preview_spec_update` and `apply_spec_update`. Orphans in `get_spec` and `delete_config`.

As built (MCP4 + MCP5): the step, script, state machine, AI scenario, reimport and orphan writes are in `internal/admin` (`steps.go`, `assets.go`, `machines.go`, `reimport.go`, `delete.go`) and the handlers call them. `upsert_*` tools merge: on update only the fields given change, and a rev of 0 is checked against the rev the tool read, so a merge never overwrites a change made in between (open question 2). Lint problems come back as `InvalidError.Problems`, compile errors as `CompileError` (422 on REST). `get_config` reads any one record. `test_script` and `simulate_state_machine` store nothing and are served in read-only mode too. Step warnings (`admin.StepWarnings`) flag disabled steps and output keys written twice in one scope; cross-scope reference checks stay in the response warnings.

### MCP6: prompts, evals and docs

The four prompts, the eval suite, the code-generated reference tables with their tests, the docs merged into one source. A page in `docs/` on connecting Claude Code and Codex. CLAUDE.md updated (package map, config section, routes).

As built (MCP6): prompts in `internal/mcp/prompts.go` (write servers only). The `reference` guide is generated from documented registries next to the code (`internal/template/reference.go`, `internal/condition/reference.go`, `internal/scripting/reference.go`), each with a completeness test. `internal/mcp/docs_test.go` checks `docs/` against the code, which found the docs missing the date operators, `negate`, condition trees, six template functions and the `datetime`/`validate` modules, and showing scripts that index `req` (which fails at run time); all fixed. Templates now get `.Validation.<rule>._status` as documented (`status` kept). `docs/mcp.html` covers connecting Claude Code and Codex; `mcp` is in `docs/configuration.html`. Evals: ten tasks in `test/mcp-evals/` with `run.sh` (Claude Code against a fresh memory server per task) and a checker; the checker was tried by hand, the full run needs a model.

---

## Open questions

1. **Template parse failures: warn or refuse?** Refusing is safer for agents, but the UI may save templates mid-edit today. Check the UI's save flow before choosing.
2. **Should `upsert_*` replace or merge?** Replace (send the whole record) is predictable and matches the REST PUTs. Merge saves tokens on large bodies but makes "remove this header" ambiguous. Proposal: replace, and `get_operation` returns records in exactly the shape the upsert takes, so a read can be edited and sent back.
3. **Reserve `/_mcp` (and the other `/_` paths) as base paths in the catalog?** A small rule in `rules.go`, but it could refuse existing data at load. It would need `allowInvalidOnLoad` handling.
4. **Token per client?** One token is simple. A list of named tokens would let the log say which agent made a change, and let one be revoked alone.
5. **Should MCP writes be marked in the record?** E.g. an `UpdatedBy: "mcp"` field. Useful for audit, but it is a new stored field on every kind.

---

## Pull request breakdown

| PR | Phase | Content |
|---|---|---|
| 1 | MCP1 | `internal/admin` skeleton, error types and API mapping; specs moved |
| 2 | MCP1 | Responses moved (create, update, clone, collection-response checks) |
| 3 | MCP2 | `internal/mcp` server, config, auth, mount, read tools, first guides |
| 4 | MCP3 | Trace capture and proxy guard in `internal/proxy`; `send_test_request` |
| 5 | MCP3 | Spec and response write tools; warnings framework |
| 6 | MCP4 | Pipeline steps moved; step tools and `reorder_pipeline` |
| 7 | MCP4 | Scripts, state machines, AI scenarios; `delete_config`; remaining guides |
| 8 | MCP5 | Reimport moved; spec update tools |
| 9 | MCP6 | Prompts, generated reference tables, eval suite, docs, CLAUDE.md |
