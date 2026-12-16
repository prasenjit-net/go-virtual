<p align="center">
  <img src="assets/logo-banner.svg" alt="go-virtual logo" width="520" />
</p>

<p align="center">
  <strong>API Mock, AI, and Proxy Virtualization for OpenAPI 3</strong><br/>
  Run manual mocks, AI-generated fallbacks, upstream proxy recording, tracing, scripting, sessions, and admin tooling from one Go service.
</p>

<p align="center">
  <a href="#quick-start">Quick Start</a> ·
  <a href="#execution-modes">Execution Modes</a> ·
  <a href="#features">Features</a> ·
  <a href="#build-and-development">Build & Development</a> ·
  <a href="#api-surface">API Surface</a>
</p>

---

## What it does

Go-Virtual virtualizes OpenAPI 3 specifications and serves them under configurable base paths. For each operation, it can:

- serve manually configured responses
- replay previously generated responses
- fall back to OpenAPI examples
- generate a structured response with AI
- proxy to a real backend and record the result

The admin UI lives under `/_ui/`, the admin API under `/_api/`, docs under `/_docs/`, and Prometheus metrics under `/_prometheus`.

**Documentation:** the full guide is in [`docs/`](docs/index.html) and is served by every running instance at `/_docs/`. Start with [Getting Started](docs/getting-started.html); the [Admin API reference](docs/admin-api.html) and [Configuration reference](docs/configuration.html) list every endpoint and setting.

## Execution Modes

Each spec runs in one of three modes:

| Mode | Behavior after saved responses miss |
| --- | --- |
| `standard` | Uses OpenAPI example/default fallback when enabled |
| `ai` | Generates a structured response from request + schema, then records it |
| `proxy` | Forwards to the configured upstream backend, then records it |

In **all modes**, existing response configs are checked first. Recorded/generated responses are stored as normal replayable responses with an origin of:

- `manual`
- `ai`
- `proxy`

## Features

- **OpenAPI 3 virtualization** with dynamic route mounting
- **Manual response design** with conditions, priorities, delays, headers, and body templates
- **Generated response management** with operation-scoped pages for recorded AI/proxy responses
- **AI fallback mode** for runtime structured generation from the request and response schema, with OpenAI, Claude or GitHub Copilot as the provider ([AI Mode](docs/ai-mode.html))
- **Global AI scenarios** shared across specs and managed from a sidebar-linked admin page
- **Proxy fallback mode** with upstream forwarding and response capture
- **Tracing** with response source and mode awareness, and a spec conformance check of each traced request and response
- **Starlark scripting** with per-spec, per-operation, and per-response bindings
- **Collection Mappings** — session-scoped document CRUD (insert/find/update/delete) without scripting, at spec, operation, or response level
- **Validation Rules** — named condition trees (AND/OR/NOT) that run before response matching and expose pass/fail results to conditions and templates
- **State machines** — states, events and timed transitions bound to specs, operations or responses, so requests move persisted instances (an order from `created` to `paid`) without a script ([State Machines](docs/state-machines.html))
- **Spec re-import** — replace a spec's content and keep its configuration; renamed operations are matched and removed ones kept as orphans
- **MCP server** at `/_mcp` — lets an LLM agent read and change the configuration and send test requests ([MCP Server](docs/mcp.html))
- **Session-aware store** with a global store and per-request session snapshots
- **Prometheus metrics** and statistics dashboards
- **Archive import/export** for instance state backup and restore
- **Embedded React admin UI** served from `/_ui/`

## Quick Start

### Prerequisites

- Go 1.21+
- Node.js 18+
- npm

### Build and run

```bash
make install-deps
make build
make run
```

Open:

- Admin UI: `http://localhost:8080/_ui/`
- Admin API: `http://localhost:8080/_api/`
- Docs: `http://localhost:8080/_docs/`
- Metrics: `http://localhost:8080/_prometheus`

### Try the sample spec

Upload `test/petstore.yaml` from the admin UI, or post it through the admin API with any JSON-capable client.

Then call the virtualized endpoint:

```bash
curl http://localhost:8080/pets
```

To try updating a spec, `test/` has a second version of each sample spec (`petstore-v2.yaml`, `employee-api-v2.yaml`, `openapi-spec-v2.yaml`). Load the original, open it, and use **Update spec…** with the v2 file. Each v2 file starts with a comment listing what changed, what the review should show, and what to configure first to see the warnings.

## Request Matching Model

For a matched operation, Go-Virtual runs the following pipeline:

1. **Route** — match path + method to an operation
2. **Session** — resolve per-client session from header
3. **Recorded responses** — serve signature-matched pre-recorded responses
4. **Spec pipeline** — the spec's scripts, validation rules, collection mappings and state machine bindings, run together by `order`
5. **Proxy** — forward to the backend when proxy mode is on and its conditions match
6. **Operation pipeline** — the same step types at operation level
7. **Response config matching** — evaluate configs in priority order; conditions can read pipeline output
8. **Response pipeline** — the chosen response's scripts, collection mappings and state machine bindings
9. **Template render** — render body and headers with full context

When no response config matches: AI (if on and its conditions match), then the OpenAPI example (if example fallback is on), then 404. A failing validation rule skips the rest of its scope's pipeline.

Conditions are ANDed (or use a full AND/OR/NOT tree). Supported condition sources:

- `path`, `query`, `header`, `body` — request fields
- `signature` — request fingerprint for recorded/generated responses
- `script` — Starlark script output (`outputKey.fieldPath`)
- `collection` — spec/operation collection mapping output (`outputKey.fieldPath`)
- `validation` — validation rule result (`ruleName._status` or `ruleName.propertyName`)
- `state` — state machine binding result (`outputKey.state`, `outputKey._status`, …)

Supported operators: `eq`, `ne`, `contains`, `notContains`, `startsWith`, `endsWith`, `regex`, `exists`, `notExists`, `gt`, `gte`, `lt`, `lte`, plus date operators (`dateEq`, `dateBefore`, `dateAfter`, `dateBetween`, etc.)

## Collection Responses

Collection responses use a primary query to select a response, optionally update the selected document, and render a JSON template from primary and additional mapper results. Additional mappers support all six collection operations; field overrides select which additional output values appear in the body.

See [Collection Responses](docs/collection-responses.html) for the execution flow, template and status-code selection, a complete Update example, and troubleshooting.

## Template and Scripting

Response bodies use Go `text/template` helpers. Key template variables:

- `{{.Path.id}}` / `{{path "id"}}` — URL path parameter
- `{{.Query.status}}` / `{{query "status"}}` — query string
- `{{.Header.authorization}}` / `{{header "authorization"}}` — HTTP header
- `{{.Body.user.name}}` / `{{body "user.name"}}` — JSON request body field
- `{{random "uuid"}}`, `{{faker "email"}}`, `{{timestamp "iso"}}` — generated values
- `{{.Script.pricing.total}}` — Starlark script output (`outputKey.fieldPath`)
- `{{.Collection.user.email}}` — Collection Mapping result (`outputKey.fieldPath`)
- `{{.Collection.user._status}}` — Collection status: `"success"`, `"not_found"`, `"error"`
- `{{.Validation.authCheck._status}}` — Validation Rule result: `"pass"` or `"fail"`
- `{{.Validation.authCheck.userRole}}` — On-pass/on-fail property from a validation rule

Scripts are written in **Starlark** and attached to specs, operations, or responses through ordered script bindings. A script:

- must expose `def run(req):`
- receives `path`, `query`, `header`, and `body`
- can use `store` for session-scoped state
- can use `log(...)` for trace-visible diagnostics

**Collection Mappings** are a no-code alternative for common CRUD patterns. Attach them at the spec, operation, or response level; configure filter rules (which request field to match on) and data rules (which request fields to write), then reference the output in templates and conditions without writing any Starlark.

**Validation Rules** evaluate nested AND/OR/NOT condition trees and expose named pass/fail results. Attach them at the spec or operation level; configure On Pass and On Fail property sets, then reference the result via `source=validation` in conditions or `{{.Validation.*}}` in templates.

## Session and Store Model

- **Global store**: persistent application-wide key/value store
- **Session store**: private per-session copy seeded from the global store
- **Session backend**: in-memory by default, or Redis when multiple instances need shared sessions
- **Session header**: configurable, default `X-Virtual-Session-Id`
- **Script testing**: runs against an ephemeral session snapshot and does not persist mutations

## Tracing and Recording

Tracing is enabled per spec. Trace records include:

- request/response payloads
- matched response config
- spec mode
- final response source (`config`, `example`, `ai`, `proxy`)
- matched config origin (`manual`, `ai`, `proxy`)
- proxy/backend details when applicable
- script traces and session activity when present
- spec conformance: where the request and response differ from the OpenAPI spec. This is checked after the response is sent and never changes it; a request with issues also logs one `WARN` line (`event=schema_validation_issues`)

AI-generated and proxy-recorded responses are shown together on the operation’s generated responses page and remain editable like manual responses.

## AI Scenarios

AI runtime generation can be steered with the `X-Virtual-AI-Scenario` request header.

- scenarios are **application-scoped** and shared across all specs
- the admin UI manages them from the **AI Scenarios** page in the sidebar
- default scenarios are seeded automatically:
  - `success`
  - `client_error`
  - `server_error`

When a request reaches AI fallback mode, the runtime looks up the named scenario and applies its
kind, optional status code, optional count hint, and free-form instructions. If no enabled scenario
matches, AI generation continues without scenario overrides.

All `X-Virtual-*` headers are excluded from recorded-response signature hashing, so control headers
like `X-Virtual-AI-Scenario` and `X-Virtual-Session-Id` do not fragment replayed recordings.

## Build and Development

### Common commands

```bash
make build          # build UI + Go binary
make build-ui       # build UI only
make build-go       # rebuild UI, then build Go binary
make dev            # run Go server in dev mode
make dev-ui         # run Vite dev server
make dev-all        # run Go server + Vite together
make test           # run Go tests
make clean          # remove build artifacts and node_modules
```

### Notes

- `make build-go` rebuilds the UI first so embedded assets stay current.
- In dev mode (`make dev`), the UI is served from `./ui/dist`.
- In headless mode, the admin API and admin UI are disabled; only proxy routing and metrics remain available.

## Configuration

The default config file is `config.yaml`. Important sections include:

```yaml
server:
  host: "127.0.0.1"
  port: 8080

storage:
  type: "file"
  path: "./data"

logging:
  level: "info"   # debug, info, warn, error
  format: "json"  # json or text

session:
  storeType: "memory"  # memory or redis
  headerName: "X-Virtual-Session-Id"
  inactivityTimeout: "30m"
  maxSessions: 10000
  redis:
    addr: "127.0.0.1:6379"
    username: ""
    password: ""
    db: 0
    keyPrefix: "go-virtual:sessions"

proxy:
  timeoutSeconds: 30
  insecureSkipVerify: false

scripting:
  defaultTimeoutMs: 100

cors:
  admin:
    allowedOrigins: []      # the admin API answers only its own page; list other origins here
  mock:
    enabled: true
    allowedOrigins: ["*"]   # mocks may be called from any origin

ai:
  provider: "openai"  # or "claude"
  openai:
    apiKey: ""
    model: "gpt-4o-mini"
    baseUrl: ""
  claude:
    apiKey: ""
    model: "claude-sonnet-4-6"
    baseUrl: ""
    apiVersion: "2023-06-01"
```

Legacy OpenAI aliases (`ai.openaiApiKey`, `ai.openaiModel`, `ai.openaiBaseUrl`) are still supported for backward compatibility. Use environment variables or local config overrides for secrets and provider-specific AI settings.

Use `logging.level: "debug"` during troubleshooting to include debug-level request noise such as health, metrics, and static asset access logs. For production, `info` with `json` is the recommended default.

The admin API (`/_api`, including the trace WebSocket) only answers the admin UI's own page: other sites cannot read its responses, and their writes are refused with `403`. curl and scripts are not affected. Mock traffic sends CORS headers for any origin by default; `cors.mock` narrows that. See [Configuration: cors](docs/configuration.html#cors).

Use `session.storeType: "redis"` only when you need shared session state across multiple Go-Virtual instances. Specs, responses, archives, and the global store still use the normal `storage.*` configuration; Redis support is scoped to sessions only.

## Storage Backends

Go-Virtual supports three storage backends configured via `storage.type`:

| Type | Description |
|------|-------------|
| `file` | (default) Persists everything to the local filesystem under `storage.path`, one JSON file per record. |
| `memory` | Keeps all data in RAM. Data is lost on restart. Useful for testing or ephemeral environments. |
| `mongo` | Uses MongoDB for all persistent data and the global store. Suitable for multi-instance deployments. |

Every instance keeps all configuration in memory and serves requests from there; the backend is only read at startup and written on changes. Each record has a revision (`rev`). Admin writes that send the revision they read (`If-Match` or a `rev` field) get `409 Conflict` instead of overwriting someone else's change; see the [Admin API docs](docs/admin-api.html#revisions).

At startup every stored record is validated. By default an invalid record stops the server and the error lists every problem. With `storage.allowInvalidOnLoad: true` the server starts without those records and lists them at `GET /_api/system/integrity`.

**No migration from older versions.** This version uses a new storage layout. A data folder or MongoDB database written by an older version is refused at startup with a message naming what it found; delete it or point the server at an empty location. Old archives cannot be restored.

### File storage (default)

```yaml
storage:
  type: file
  path: ./data
```

```
data/
  meta.json                    # layout version
  spec/<id>.json               # record (with rev)
  spec/<id>.openapi.yaml       # spec content
  response/<id>.json
  response/<id>.body           # response body
  script/<id>.json
  script/<id>.star             # script source
  script_binding/ collection_mapping/ validation_rule/ tag/ ai_scenario/ operation_settings/
  store.json                   # global store
  collections/                 # collection mapping documents
```

Files are written atomically, and multi-record changes are journaled, so a crash never leaves a half-applied change. The folder is locked to one writing process. `go-virtual init` creates an empty data folder.

### Memory storage

```yaml
storage:
  type: memory
```

### MongoDB storage

```yaml
storage:
  type: mongo
  mongo:
    uri: "mongodb://localhost:27017"
    database: "go-virtual"          # default
    collectionPrefix: "gv_"         # default; prefix for all collection names
    connectTimeoutSeconds: 10        # default
    sync:
      mode: "auto"                  # auto | change_stream | polling | off
      pollIntervalSeconds: 10       # used by polling and auto-fallback
```

When `storage.type` is `mongo`, all configuration lives in one collection, `gv_config`, with one document per record (`{_id: "<kind>/<id>", kind, rev, data}`). The global key-value store uses `gv_global_store`. On a replica set, multi-record changes run in a transaction; on a standalone server they are revision-checked and applied in order (see the [Clustering guide](docs/clustering.html#concurrency)).

The server does not create indexes at startup. Run `go-virtual init` with MongoDB storage, or start once with `go-virtual serve --setup`, as a user with the `createIndex` privilege, to create the index on `kind`. It is optional.

The `sync` subsection controls cross-instance synchronisation. See [Horizontal Scaling](#horizontal-scaling) below for details.

The MongoDB URI, database name, collection prefix, and connection timeout can also be provided via environment variables using the `GOVIRTUAL_` prefix with underscores replacing dots:

```
GOVIRTUAL_STORAGE_MONGO_URI=mongodb://host:27017
GOVIRTUAL_STORAGE_MONGO_DATABASE=myapp
GOVIRTUAL_STORAGE_MONGO_SYNC_MODE=auto
```

## Horizontal Scaling

Two clustering patterns are supported:

### Pattern 1: Read-Only Headless (no MongoDB required)

If specs and responses do not change during a deployment, run all instances with `server.headless: true` and `storage.type: file`. In headless mode the entire `/_api/` and `/_ui/` are not registered — no mutations can reach the storage layer, so every instance's in-memory route table is permanently consistent with the baked-in data.

```yaml
server:
  headless: true
storage:
  type: file
  path: /app/data        # pre-populated at image build time
session:
  storeType: redis       # only needed if using X-Virtual-Session-Id
  redis:
    addr: redis:6379
```

Workflow: author locally → `go-virtual export --out mocks.zip` (or download an archive from the UI) → `unzip mocks.zip -d data/` → bake into the container image → roll out N headless replicas. An archive unzips into a ready data folder, and headless servers open it read-only.

### Pattern 2: MongoDB Live Sync

When specs and responses need to be updated at runtime across all instances without a redeploy, use MongoDB storage with the sync subsystem enabled.

- **Configuration** — held in memory by each instance's catalog; routes are rebuilt from it when a spec changes. Without sync, uploading a spec to Instance A leaves Instance B serving 404 for the new routes.
- **Global store cache** (`MongoGlobalStore.cache`) — write-through in-memory map. Without sync, values written by scripts on Instance A are invisible on Instance B.

The `storage.mongo.sync` subsystem solves both by watching MongoDB for changes:

| Sync mode | Mechanism | Latency | MongoDB requirement |
|-----------|-----------|---------|---------------------|
| `change_stream` | MongoDB change stream cursors | Sub-second | Replica set or Atlas |
| `polling` | Revision scan (config), fingerprint scan (global store) | Up to `pollIntervalSeconds` | Any deployment |
| `auto` | Change streams, fallback to polling | Sub-second (or poll interval) | Any deployment |
| `off` | No sync | — | Single-instance only |

**Concurrent edits** are safe across instances: revision checks happen in MongoDB, so a stale write gets `409`. Because another instance may lag behind a write for a moment, put the admin UI (`/_ui/`, `/_api/`) behind **sticky sessions**, or a single admin instance, so users do not see spurious conflicts.

**Session state** is not synced through MongoDB. Use `session.storeType: redis` for shared sessions across instances.

**Tracing and metrics** are per-instance by design. Point Prometheus at all instances to aggregate metrics.

See the full [Clustering guide](docs/clustering.html) for architecture details, Docker Compose and Kubernetes examples, and a deployment checklist.

## API Surface

Every endpoint is documented, with request and response bodies, in the [Admin API reference](docs/admin-api.html) (also at `/_docs/admin-api.html` on a running server). In short:

| Area | Base routes |
| --- | --- |
| Specs, re-import, orphans, mode policy, tags | `/_api/specs`, `/_api/specs/:id/...` |
| Operations, signatures, responses | `/_api/operations/:id/...`, `/_api/responses/:id` |
| Pipeline steps | `/_api/.../scripts`, `/_api/.../mappings`, `/_api/.../validations`, `/_api/.../state-machine-bindings`, `/_api/.../pipeline` |
| Scripts, state machines, tags, AI scenarios | `/_api/scripts`, `/_api/state-machines`, `/_api/tags`, `/_api/ai-scenarios` |
| AI helpers | `/_api/ai/status`, `/_api/operations/:id/ai-response`, `/_api/scripts/ai-generate` |
| Store, collections, sessions | `/_api/store`, `/_api/store/collections`, `/_api/sessions` |
| Traces, statistics, archives | `/_api/traces` (and `WS /_api/traces/stream`), `/_api/stats`, `/_api/archives` |
| System | `/_api/system/integrity`, `/_api/health`, `/_api/version`, `/_health`, `/_prometheus` |

The MCP server is at `/_mcp` when `mcp.enabled` is set; see [MCP Server](docs/mcp.html).

## Project Structure

```text
go-virtual/
├── cmd/server/          # CLI entry point (serve, init, export, reimport, healthcheck)
├── internal/api/        # Admin API handlers and router
├── internal/proxy/      # Runtime request engine, recorder, signature logic
├── internal/scripting/  # Starlark engine and script bindings
├── internal/store/      # Global store and session management
├── internal/template/   # Response template engine
├── internal/tracing/    # Trace capture and WebSocket streaming
├── internal/catalog/    # In-memory config: validation, cascades, revisions
├── internal/storage/    # Storage backends: memory, file, MongoDB
├── internal/archive/    # Archive ZIP build and restore
├── internal/admin/      # Config write logic shared by the admin API and MCP
├── internal/mcp/        # MCP server at /_mcp
├── internal/statemachine/ # State machine lint, engine and instances
├── docs/                # User documentation (served at /_docs/)
├── ui/                  # React/Vite admin UI
├── test/                # Sample specs and test data
├── config.yaml          # Default configuration
└── Makefile
```

## License

MIT
