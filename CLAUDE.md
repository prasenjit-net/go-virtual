# go-virtual — Claude Code guidance

## What this project is

go-virtual is an OpenAPI 3 API virtualisation server. It lets developers load OpenAPI specs, configure mock responses with conditions and templates, and optionally proxy requests to a real backend. Key capabilities:

- **Mock mode** — return configured responses matched by priority + conditions
- **Proxy mode** — forward to a real backend and optionally record responses
- **AI mode** — generate responses on-the-fly via OpenAI, Claude, or Copilot
- **Scripting** — Starlark scripts attached to specs, operations, or responses for dynamic logic
- **Collection Mappings** — no-code CRUD (insert/find-one/find-many/update/upsert/delete) against session-backed document collections; available at spec, operation, or response scope
- **Validation Rules** — named condition trees (AND/OR/NOT) that run before response matching; expose pass/fail + configurable properties to templates and conditions
- **Sessions** — per-client session state via a header, backed by memory or Redis
- **Global store** — shared key/value store accessible from scripts and templates
- **Tracing** — full request/response capture, streamed live over WebSocket
- **Admin UI** — React/Vite SPA embedded in the binary, served at `/_ui/`

---

## Package map

```
cmd/server/           — CLI entry point (Cobra). Commands: serve, init, export, reimport, healthcheck
internal/
  admin/              — Config writes shared by the admin API and the MCP server (parse, defaults, mode policy, cross-checks); typed errors, no HTTP
  api/                — Admin REST API handlers + Gin router (all routes at /_api/*)
  archive/            — Archive ZIPs (backup/restore) built from the catalog snapshot
  catalog/            — In-memory config store: validation, cascades, revisions, reads; catalogtest/ holds test helpers
  ai/                 — AI provider abstraction (OpenAI, Claude, Copilot)
  collection/         — Collection Mapping executor (RunForSpec, RunForOperation, Run, RunMappings)
  contract/           — Checks traced requests/responses against the OpenAPI operation (kin-openapi); reports only
  condition/          — Condition evaluator (eq, contains, regex, exists, gt, lt, AND/OR/NOT)
  config/             — Config struct + loader (YAML + env vars via Viper)
  fsutil/             — Atomic file writes and the data-folder lock
  logging/            — Structured logger setup (slog)
  mcp/                — MCP server at /_mcp (Streamable HTTP): task-shaped tools over admin/, prompts, guides made from docs/*.html plus a generated reference, token + Origin guard
  metrics/            — Prometheus metrics
  models/             — All data models (Spec, Operation, ResponseConfig, Script, CollectionMapping, ValidationRule, …)
  parser/             — OpenAPI 3 parser (extracts operations, params, examples)
  proxy/              — Core proxy engine: request routing, response matching, recording
  scripting/          — Starlark script engine
  specdiff/           — Spec re-import planner: matches old and new operations (pure, no storage)
  statemachine/       — State machine lint, pure engine (Apply/Simulate) and the instance Service
  stats/              — In-memory request stats collector
  storage/            — storage.Backend + 3 backends (memory, file, mongo), the data-folder codec, storagetest/ suite
  store/              — Global key/value store, session management, state machine instance backends (StateBackend)
  sync/               — Watchers that keep the Mongo global store in step across instances
  template/           — Go-template engine for response bodies/headers
  tlsutil/            — TLS cert generation helpers
  tracing/            — Trace capture + WebSocket streaming
  version/            — Version string (injected at build time via ldflags)
ui/                   — React + Vite frontend (TypeScript, Tailwind, Zustand, React Query)
```

---

## Key data models

| Model | Key fields | Notes |
|---|---|---|
| `Spec` | `ID`, `Content` (raw YAML/JSON), `BasePath`, `Enabled`, `ModePolicy` | Owns Operations. `ModePolicy` replaces the old `Mode`/`ProxyMode` fields (kept for compat). |
| `Operation` | `ID`, `SpecID`, `Method`, `Path`, `FullPath` | **Not stored**: derived from spec content by the catalog. Owns ResponseConfigs. |
| `OperationSettings` | `ID` (= operation ID), `SpecID`, `SignatureConfig` | The stored, editable part of an operation. |
| `OrphanedOperation` | `ID`, `Method`, `Path` | Listed on `Spec.OrphanedOperations`: an operation removed from the content whose configuration is kept. Configuration may point at it; it is never routed. Content changes that rename or remove operations go through `Tx.ReplaceSpec`. |
| `ResponseConfig` | `ID`, `OperationID`, `Priority`, `Conditions`, `StatusCode`, `Body`, `Headers` | Lower `Priority` = matched first. Body/headers are Go templates. |
| `Script` | `ID`, `Name`, `Source`, `Enabled` | The file backend keeps `Source` in a `.star` side file. |
| `ScriptBinding` | `ID`, `SpecID`/`OperationID`/`ResponseConfigID`, `ScriptID`, `OutputKey`, `Order` | Exactly one of the three target IDs is set. |
| `CollectionMapping` | `ID`, `SpecID`/`OperationID`/`ResponseConfigID`, `CollectionName`, `Operation`, `FilterRules`, `DataRules`, `OutputKey`, `Order` | Exactly one scope ID is set. `Scope()` returns `"spec"/"operation"/"response"`. Result always has `_status`. |
| `ValidationRule` | `ID`, `SpecID`/`OperationID`, `Name`, `ConditionTree`, `OnSuccess`, `OnFailure`, `Order` | Exactly one scope ID. `ConditionTree` is `ConditionNode` (AND/OR/NOT). Result always has `_status: "pass"/"fail"`. |
| `StateMachine` | `ID`, `SpecID`, `Name`, `Visibility`, `OnMissingInstance`, `InitialState`, `States`, `Attributes`, `Transitions`, `Enabled` | Belongs to one spec. Definition is linted by `statemachine.Lint`. `Visibility` is `session` (default) or `global`. |
| `StateMachineBinding` | `ID`, `SpecID`/`OperationID`/`ResponseConfigID`, `MachineID`, `Mode` (event/query), `Event`, `InstanceKey`, `IdempotencyKey`, `Attributes`, `When`, `OutputKey`, `Order` | Exactly one scope ID. Result goes to `.State.<outputKey>` (always has `_status`). |
| `AIScenario` | `ID`, `Name`, `Instructions`, `StatusCode`, `Enabled` | Global (not per-spec). Selected via `X-Virtual-AI-Scenario` request header. |
| `Tag` | `Name` | Simple label applied to ResponseConfigs for filtering. |

Model files live in `internal/models/`. Every stored model implements `models.Entity` (`EntityKind`, `EntityID`, `Revision`, `SetRevision`) and has a `Rev int64` field. `models.AllKinds` lists the stored kinds in dependency order.

---

## Storage: catalog and backends

Config (every kind in `models.AllKinds`) lives in two layers:

- **`internal/catalog`** holds all config in memory as an immutable snapshot behind an atomic pointer. All reads (`cat.View()`, the `catalog.Reader` used by the proxy, scripting, collection and validation code) come from that snapshot and never touch the backend. All writes go through `cat.Update(ctx, func(tx *catalog.Tx) error)`, which validates them (`rules.go`), applies cascades (deleting a spec removes its responses, bindings, mappings, rules and settings; deleting a tag retags responses), checks revisions, commits to the backend as one unit, and only then publishes the new snapshot. `Snapshot()`/`Restore()` serve archives. `OnChange` listeners rebuild routes when something changes.
- **`internal/storage`** backends implement the small `storage.Backend` interface (`backend.go`): `Load`, `Commit`, `Watch`, `Capabilities`, `Close`. A backend stores opaque JSON records keyed by `(kind, id)` with an `int64` rev. It does no querying and knows no rules.

| Backend | File | Layout |
|---|---|---|
| `memory` | `internal/storage/backend_memory.go` | Go map; nothing persists |
| `file` | `internal/storage/backend_file.go` | `data/meta.json` + `data/<kind>/<id>.json`; spec content and previous content, response bodies and script source go in side files (`.openapi.yaml`, `.previous.openapi.yaml`, `.body`, `.star`). Commits are journaled; the folder is locked to one process. Codec in `filecodec.go`. |
| `mongo` | `internal/storage/backend_mongo.go` (`!unit`) | One collection `<prefix>config`, one document per record `{_id: "<kind>/<id>", kind, rev, data}`, plus a `meta` document. Transactions on a replica set; on a standalone server writes are rev-checked and applied in order. |

All three backends refuse data in the pre-catalog layout (`storage.ErrOldLayout`); there is no migration.

**When you add a stored kind or field:**
1. Add the model to `internal/models` (implement `models.Entity`, add a `Rev` field, add it to `models.AllKinds` in the right order).
2. Add it to the catalog: `newEntity` in `codec.go`, validation and references in `rules.go`, cascades in `cascadeTargets`, plus any index in `state.go`.
3. If it has a large text field, add a side file to `sideFields` in `backend_file.go`.
4. Run the backend contract suite (`internal/storage/storagetest`) and the catalog tests. The suite runs against every backend, including MongoDB when `MONGO_URI` is set (untagged build).

Never add queries to a backend: query the catalog snapshot instead.

The only MongoDB index is `kind` on the config collection, created by `go-virtual init` or `serve --setup` (`EnsureIndexes`), **not** at normal server startup — the runtime user in prod may lack the `createIndex` privilege. Everything works without it.

Writes in the admin API take an optional revision (`If-Match` header, a `rev` field in the body, or `?rev=` on DELETE). A stale one returns `409` with `{error, kind, id, rev}`; a read-only catalog returns `403`. Responses carry an `ETag`. `GET /_api/system/integrity` lists records skipped at load (`storage.allowInvalidOnLoad`).

The global key/value store and collection documents are separate from the catalog (`internal/store`), stored in `data/store.json` and `data/collections/`, or in MongoDB. State machine instances (`models.StateInstance`) are runtime data too: `store.StateBackend`, stored in `data/states/` or the `<prefix>states` collection, written with compare-and-set on `Version`. A session machine's seeds live in scope `seed` (`?seed=true` on the admin API): a session without the key reads the seed, and its first applied event copies it (`Service.load`). Archives carry global machines' instances and seeds; session instances are left out.

### Archives and `export`

`internal/archive` builds an archive ZIP from the catalog snapshot. Its config records use the same layout as the data folder, so an unzipped archive is a valid data folder. It also holds `store.json`, `collections/`, `states/` (global machine instances and seeds, at `store.StateFilePath`) and `manifest.json` (version `"2"`, with checksums). `archive.Data` names the runtime backends; a nil `Collections` or `States` is skipped. Restoring makes one `cat.Restore` call (all or nothing) and then restores the store, collections and global instances. `go-virtual export --out file.zip` writes the same archive straight from the configured storage, without a running server (for baking a headless image).

---

## Build & run

```bash
make build           # build UI (Vite) then Go binary → build/go-virtual
make dev             # go run in dev mode (--dev serves UI from ui/dist on disk)
make dev-ui          # start Vite dev server (proxies API calls to :8080)
make dev-all         # both above in parallel (requires 'concurrently')

make test            # go test -tags unit ./...   (no MongoDB needed)
make test-coverage   # same, produces coverage.html
make test-coverage-integration  # includes Mongo integration tests (needs $MONGO_URI)
make test-ui         # UI unit tests (Vitest: ui/src/**/*.test.ts)
make test-e2e        # build the UI, then Playwright smoke tests (ui/e2e/*.e2e.ts) against a memory-storage server
test/mcp-evals/run.sh # MCP eval tasks through Claude Code (needs the claude CLI; not in CI)

make compose-up-build  # docker-compose build + run (file storage, :8080)
make compose-down

make lint            # golangci-lint
make fmt             # gofmt
```

Build tags:
- `-tags unit` — excludes `mongo.go` and other `!unit` files; all unit tests use this
- No tag / integration — includes MongoDB backend; requires a live instance

Version info is injected at build time:
```
-X github.com/prasenjit/go-virtual/internal/version.Version=...
-X github.com/prasenjit/go-virtual/internal/version.Commit=...
-X github.com/prasenjit/go-virtual/internal/version.BuildDate=...
```

---

## Configuration

Loaded from `config.yaml` (current directory) or `--config` flag. All keys also available as env vars with prefix `GOVIRTUAL_` and `_` separators (e.g. `GOVIRTUAL_STORAGE_TYPE`). CamelCase viper keys need explicit `BindEnv` calls — see `serve.go`.

Top-level sections: `server`, `storage`, `tracing`, `logging`, `branding`, `scripting`, `session`, `stateMachines`, `proxy`, `ai`, `cors`, `mcp`.

`mcp` (off by default): `enabled`, `token` (required when enabled), `readOnly`, `allowedOrigins`, `allowProxyRequests`. Never mounted in headless mode.

Storage types: `file` (default), `memory`, `mongo`.
AI providers: `openai`, `claude`, `copilot`.
Session stores: `memory` (default), `redis`.

---

## Admin API routes (`/_api/`)

| Method | Path | Handler |
|---|---|---|
| GET/POST | `/specs` | list / create spec |
| GET/PUT/DELETE | `/specs/:id` | get / update / delete spec |
| POST | `/specs/:id/reimport/preview`, `/specs/:id/reimport` | plan / apply a content change (configuration kept, renames moved, removed ops orphaned) |
| GET/DELETE | `/specs/:id/orphans/:orphanId` | view / delete an orphaned operation and its configuration |
| POST | `/specs/:id/orphans/:orphanId/reattach` | move an orphan's configuration to an operation |
| GET | `/specs/:id/operations` | list operations for spec |
| GET | `/operations/:id` | get operation |
| GET | `/operations/:id/responses` | list response configs |
| POST | `/operations/:id/responses` | create response config |
| GET/PUT/DELETE | `/responses/:id` | get / update / delete response config |
| POST | `/responses/:id/clone` | clone response config |
| GET/POST | `/specs/:id/scripts` | list / create spec-level script bindings |
| GET/POST | `/operations/:id/scripts` | list / create operation-level script bindings |
| GET/POST | `/operations/:id/responses/:respId/scripts` | response-level script bindings |
| GET/POST | `/specs/:id/mappings` | list / create spec-level collection mappings |
| GET/POST | `/operations/:id/mappings` | list / create operation-level collection mappings |
| GET/POST | `/operations/:id/responses/:respId/mappings` | response-level collection mappings |
| GET/PUT/DELETE | `/mappings/:id` | get / update / delete collection mapping |
| GET/POST | `/specs/:id/validations` | list / create spec-level validation rules |
| GET/POST | `/operations/:id/validations` | list / create operation-level validation rules |
| GET/PUT/DELETE | `/validations/:id` | get / update / delete validation rule |
| GET/POST | `/specs/:id/state-machines` | list / create state machines |
| GET/PUT/DELETE | `/state-machines/:id` | get / update / delete state machine |
| POST | `/state-machines/lint`, `/state-machines/simulate` | lint / dry-run a definition (nothing stored) |
| GET/POST | `/specs/:id/state-machine-bindings`, `/operations/:id/state-machine-bindings`, `/operations/:id/responses/:respId/state-machine-bindings` | state machine bindings |
| GET/PUT/DELETE | `/state-machine-bindings/:id` | get / update / delete binding |
| GET/DELETE | `/state-machines/:id/instances` (also `/specs/:id/state-machines/:machine/...`) | list / delete instances (`?session=` for session machines) |
| GET | `/state-machines/:id/summary` | instance counts per state |
| GET/PUT/DELETE | `/state-machines/:id/instances/:key` | get / set (If-Match = version) / delete instance |
| POST | `/state-machines/:id/instances/:key/events` | send an event |
| GET/POST | `/scripts` | list / create scripts |
| GET/PUT/DELETE | `/scripts/:id` | get / update / delete script |
| GET/POST | `/ai-scenarios` | list / create AI scenarios |
| GET/PUT/DELETE | `/ai-scenarios/:id` | manage AI scenario |
| GET | `/stats`, `/stats/specs/:id`, `/stats/operations/:id` | statistics |
| GET | `/traces`, `/traces/:id` | traces |
| GET/POST | `/store`, `/store/:key` | global key/value store |
| GET | `/sessions`, `/sessions/:id` | active sessions |
| GET/POST | `/archives` | snapshot archives |
| GET | `/health`, `/version`, `/branding` | system |
| GET | `/system/integrity` | records skipped at load, read-only flag |

Proxy/mock traffic is served on all other paths (non-`/_api/`, non-`/_ui/`, non-`/_mcp`).

Docs drift tests: `internal/api/docs_test.go` fails when a `/_api` route has no endpoint entry in `docs/admin-api.html`, or a page in `docs/` is missing from another page's sidebar; `internal/config/docs_test.go` fails when a `Config` key is not in `docs/configuration.html` by its full dotted path. When you add a route, a config field or a docs page, document it. Every page shares one sidebar and the footer links follow its order.

## MCP server (`/_mcp`)

`internal/mcp` serves the configuration to LLM agents. Tools call `internal/admin`, the same write logic the admin handlers use: when a handler gains a rule, move it into `admin` rather than copying it. Each write tool returns `{record, warnings}`; warnings (`admin/warnings.go`) never block a write. `send_test_request` runs a request through the proxy engine with `proxy.WithTraceCapture`, which traces it whatever the spec's setting (stored in the trace list only for traced specs) and, unless `mcp.allowProxyRequests`, answers 502 instead of forwarding to a backend. Pipeline steps, scripts, state machines, AI scenarios, deletes and re-imports go through `admin` too (`steps.go`, `assets.go`, `machines.go`, `delete.go`, `reimport.go`); update tools merge the given fields onto the record they read and check its rev. `get_guide` turns the embedded `docs/*.html` pages into markdown behind short prefaces in `internal/mcp/guides/*.md`; the server instructions are in `internal/mcp/instructions.go` and the prompts in `prompts.go`. The `reference` guide is generated from code (`template.FuncDocs`/`DataDocs`, `condition.OperatorDocs`/`SourceDocs`, `scripting.BuiltinDocs`); each registry has a test that fails on an undocumented entry. `internal/mcp/docs_test.go` fails when `docs/` misses a template function, operator, source, Starlark builtin, MCP tool or `mcp` config key: when you add one, document it. Script docs use `req.path(...)`/`req.body(...)`: `req` cannot be indexed. Evals (need a model, not in CI): `test/mcp-evals/run.sh`. User docs: `docs/mcp.html`. Plan: `MCP_SERVER_PLAN.md`.

CORS (`internal/api/cors.go`): the admin API is same-origin only. It sends no CORS headers, and `http.CrossOriginProtection` refuses cross-origin writes with 403. The trace WebSocket uses the same origin rule. Origins in `cors.admin.allowedOrigins` are let in. Mock traffic gets the `cors.mock` headers, which allow any origin by default; only a real preflight is answered there, and any other OPTIONS reaches the mock. Never send `Access-Control-Allow-Origin: *` on `/_api`: the handlers decode JSON whatever the Content-Type, so a text/plain POST from any page would otherwise write config.

---

## Request pipeline (ServeHTTP)

① Route match → ② Session resolve → ③ Recorded-response check → ④ Spec pipeline → ⑤ Proxy mode check → ⑥ Operation pipeline → ⑦ Response config matching (conditions can use script/validation/collection/state output) → ⑦.5 Response pipeline (the chosen response's) → ⑧ Template render.

A pipeline (`runScopePipeline`) is one scope's scripts, validation rules (not at response scope), collection mappings and state machine bindings, run together by `Order`; ties go by `models.PipelineStepRank` (script, validation, collection, state), then ID. Each step sees the earlier steps' results; a failing validation skips the rest of its scope. The `/pipeline` admin routes list and reorder the same steps, and the UI's Processing Pipeline panel (`ui/src/components/Pipeline`) manages them, state machine bindings included.

On a traced spec, `recordTrace` then checks the request and the response against the spec (`internal/contract`), stores the issues on the trace as `schemaCheck` and logs one WARN line when there are any. The response has already been written: never let this check change it. go-virtual's own error responses get only the request checked.

Condition sources available at step ⑦: `path`, `query`, `header`, `body`, `signature`, `script` (outputKey.field), `collection` (outputKey.field), `validation` (ruleName.field or ruleName._status), `state` (outputKey.field, e.g. `order.state`).

Template variables: `.Script.<outputKey>.*`, `.Collection.<outputKey>.*` (always has `_status`), `.Validation.<ruleName>.*` (always has `_status`), `.State.<outputKey>.*` (always has `_status`, `state`, `reason`, …).

---

## Scripting

Scripts are written in Starlark (a deterministic Python subset). A `ScriptBinding` attaches a script to a spec, operation, or response config with an `outputKey`. The script result is available in templates as `{{.Script.<outputKey>.*}}`.

`Script.Source` is a normal JSON field. The file backend writes it to a companion `.star` side file.

The `state_machine` module (`internal/scripting/statemachine.go`) gives scripts the request's spec's machines: `state_machine.send(name, key, event, attributes?, idempotency_key?)` and `state_machine.get(name, key)`, returning the same result maps as bindings. It reaches them through `ScriptInput.Machines` (`statemachine.ScriptMachines`, set by the proxy). Script tests get an ephemeral in-memory instance store when the request names a `specId`.

---

## Multi-instance sync

When storage is `mongo`, several instances can share one database:
- **Config** is synchronised by the catalog: `MongoBackend.Watch` uses a change stream (replica set) or polls, and the catalog applies remote changes to its snapshot. Revision checks mean concurrent writers get `409` rather than overwriting each other.
- **Global store** is synchronised by the watchers in `internal/sync/` (`cmd/server/serve_sync.go`).

Configured via `storage.mongo.sync.mode` (`auto`, `change_stream`, `polling` or `off`) and `storage.mongo.sync.pollIntervalSeconds`.

---

## UI

React SPA (TypeScript, Vite, Tailwind CSS, Zustand for state, React Query for server state).
Source in `ui/src/`. Built output embedded in the binary via `go:embed`. In `--dev` mode the binary serves from `ui/dist` on disk (no rebuild needed for UI changes during Go development).

Main UI sections: Specs, Operations, Responses, Scripts, AI Scenarios, Store, Sessions, Archives, Traces.

The Processing Pipeline panel (scripts, validation rules, collection mappings, state machine bindings) appears on Spec Detail, Operation Detail, and inside the Response Config editor.
