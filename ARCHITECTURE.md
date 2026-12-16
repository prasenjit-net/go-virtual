# go-virtual architecture

go-virtual is one Go binary that serves mock, AI-generated and proxied responses for OpenAPI 3 specs, with an admin REST API, an MCP server and an embedded React admin UI. This page is the overview. [CLAUDE.md](CLAUDE.md) has the package map, the data models and the rules for changing storage. The user docs are in [docs/](docs/index.html).

## Components

```text
                    ┌────────────────────────────── go-virtual ──────────────────────────────┐
 mock traffic ────▶ │ proxy engine ──▶ pipeline steps ──▶ response matching ──▶ templates    │
                    │     │              (scripting, validation, collection, statemachine)  │
                    │     │                    │                                            │
                    │     ├─▶ upstream backend (proxy mode)   ├─▶ AI provider (AI mode)     │
                    │     ▼                                                                 │
                    │  tracing + contract check ──▶ WebSocket / trace list                  │
 /_api, /_ui ─────▶ │ api ───┐                                                              │
 /_mcp ───────────▶ │ mcp ───┴─▶ admin ──▶ catalog (in-memory snapshot) ──▶ storage backend │
                    │                                     │             (memory/file/mongo) │
                    │                 runtime data: store (global store, sessions,          │
                    │                 collections, state machine instances)                 │
                    └───────────────────────────────────────────────────────────────────────┘
```

- **Proxy engine** (`internal/proxy`) routes each request to an operation and runs the request pipeline below. It reads configuration only from the catalog snapshot.
- **Catalog** (`internal/catalog`) holds all configuration in memory as an immutable snapshot. Every write is a transaction that is validated, cascaded, revision-checked, committed to the backend and only then published.
- **Storage backends** (`internal/storage`) store opaque records keyed by kind and ID. They do no querying. MongoDB also lets several instances share one configuration.
- **Admin facade** (`internal/admin`) holds the write rules shared by the REST handlers (`internal/api`) and the MCP tools (`internal/mcp`), so both behave the same.
- **Runtime stores** (`internal/store`) keep data that requests change: the global key/value store, sessions (memory or Redis), document collections and state machine instances. These are separate from the catalog.
- **Tracing** (`internal/tracing`, `internal/contract`) records traced requests, checks them against the OpenAPI operation, and streams them to the UI.

## Request pipeline

1. Match the route to an operation.
2. Resolve the session from its header.
3. Serve a recorded response that matches the request signature.
4. Run the spec pipeline: scripts, validation rules, collection mappings and state machine bindings, by `order`.
5. Proxy to the backend if proxy mode is on and its conditions match.
6. Run the operation pipeline.
7. Pick the first response config by priority whose conditions match. Conditions can read the pipeline's output.
8. Run the chosen response's pipeline.
9. Render the body and headers as Go templates.

If no response config matches, go-virtual tries AI (when it is on and its conditions match), then the OpenAPI example (when example fallback is on), and otherwise answers 404. AI and proxy responses are recorded as response configs, so step 3 replays them next time.

## Configuration and data

| What | Where it lives | Notes |
| --- | --- | --- |
| Specs, responses, scripts, bindings, mappings, rules, machines, tags, AI scenarios | catalog, then the storage backend | Revisioned. Deletes cascade. Archives snapshot all of it. |
| Operations | derived from spec content | Never stored. Their editable settings are `OperationSettings`. |
| Global store, collections | `data/store.json`, `data/collections/`, or MongoDB | Shared by all requests. |
| Sessions | memory or Redis | Expire after `session.inactivityTimeout`. |
| State machine instances | `data/states/` or MongoDB | Written with compare-and-set. |
| Traces, statistics | memory | Lost on restart. |

## Build

`make build` builds the UI with Vite and then the Go binary, which embeds `ui/dist` and `docs/`. `make dev` serves both from disk instead. See [CLAUDE.md](CLAUDE.md#build--run) for every target and the build tags.
