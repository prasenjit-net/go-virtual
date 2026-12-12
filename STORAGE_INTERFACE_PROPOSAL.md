# Storage Interface Proposal

Status: proposed, December 2026. Follows [STORAGE_REVIEW.md](STORAGE_REVIEW.md). Nothing here is implemented yet.

## Goal

Make the storage interface smaller and focused on what go-virtual actually needs. It should work equally well on the file and MongoDB backends, and all backends should behave the same by construction rather than by careful duplication.

## Key observation

go-virtual's **config data** is specs, response configs, scripts, script bindings, collection mappings, validation rules, tags and AI scenarios. Three things are true of it:

- **It is small**, a few MB in typical use.
- **It is written rarely**, by the admin UI and by proxy recording.
- **It is read on every mock request.**

The file backend already loads all of it into memory. The MongoDB backend instead runs about 10–15 queries per mock request, and needs promoted fields and indexes to do that.

**Proposal:** every backend loads all config into one shared in-memory catalog. The backend only stores documents. Querying, sorting, cascades and derived operations are written once, in the catalog.

**Out of scope:** runtime data. That is collections, sessions and the global store in `internal/store`, and traces in `internal/tracing`. Runtime data is written per request and can grow large, so it keeps its own backends.

---

## Problems with the current interface

- **59 methods**, and 4 are never called outside `internal/storage`:
  - `DeleteOperation`
  - `DeleteScriptBindingsBySpec`
  - `DeleteScriptBindingsByResponse`
  - `DeleteCollectionMappingsByResponse`
- **The same pattern is repeated for each entity:** create, get, list by owner, update, delete. Script bindings and collection mappings repeat it three times, once per scope.
- **Each backend does its own querying, sorting and cascades.** This is the source of bugs #5, #7, #8 and #9 in the storage review.
- **Adding an entity type means changes in many places:** the interface, three backends, the archive writer and reader, the MongoDB promoted fields and `EnsureIndexes`.
- **Almost all callers use the full interface.** `internal/api` does almost all of the writing. `internal/proxy`, `internal/scripting`, `internal/collection` and `internal/collectionresponse` mostly read; the one exception is proxy recording, which also writes response configs. All of them take the whole `storage.Storage`.

---

## Proposed layering

```
api · proxy · scripting · collection · collectionresponse · archive
          │   Catalog: what go-virtual code uses (reads + transactions)
  internal/catalog — in-memory indexes, derived operations, sorting,
                     cascades, revisions, validation (written once)
          │   Backend: documents only (4 methods)
   memory  |  file  |  mongo
```

### Layer 1: Backend (stores documents, nothing else)

```go
package storage

type Kind string

const (
    KindSpec              Kind = "spec"
    KindOperationSettings Kind = "operation_settings"
    KindResponse          Kind = "response"
    KindScript            Kind = "script"
    KindScriptBinding     Kind = "script_binding"
    KindCollectionMapping Kind = "collection_mapping"
    KindValidationRule    Kind = "validation_rule"
    KindTag               Kind = "tag"
    KindAIScenario        Kind = "ai_scenario"
)

type Record struct {
    Kind Kind
    ID   string
    Rev  int64           // revision; 0 means "must not exist yet"
    Data json.RawMessage // the model as JSON
}

type RecordRef struct {
    Kind Kind
    ID   string
}

type Mutation struct {
    Put       *Record    // exactly one of Put or Delete
    Delete    *RecordRef
    ExpectRev int64      // optimistic concurrency check
}

type Backend interface {
    Load(ctx context.Context) ([]Record, error)
    Commit(ctx context.Context, muts []Mutation) error // all or nothing; ErrConflict on a revision mismatch
    Watch(ctx context.Context, fn func(Change)) error  // ErrWatchUnsupported for memory and file
    Close() error
}
```

| Backend | Implementation |
|---|---|
| memory | `Load` returns nothing, `Commit` does nothing, `Watch` is unsupported. It is about 20 lines and used for tests and `storage.type: memory`. |
| file | Stores each record at `<kind>/<id>.json`. A small per-kind codec splits large fields into readable side files: spec content as `.openapi.yaml` or `.openapi.json`, response bodies as `.body`, script source as `.star`. Each file is written atomically (temp file, fsync, rename). `Commit` writes `journal.json` first and replays it at startup, so a batch of writes survives a crash. A lock file (`data/.lock`) enforces a single writer. |
| mongo | **One** `config` collection holding `{_id: "<kind>/<id>", kind, rev, data: <BSON document>}`. `Commit` runs in a transaction on a replica set, and as ordered writes otherwise. `ReplaceOne` filters on `{_id, rev}` to detect conflicts. With a single collection, sync needs one change stream or one polling scan. There are no promoted fields, and no indexes beyond `_id` and `kind`. |

Proposed file layout:

```
data/
  meta.json                         { "schemaVersion": 2 }
  .lock
  journal.json                      only present during a multi-file commit
  spec/<id>.json                    + <id>.openapi.yaml | <id>.openapi.json
  operation_settings/<id>.json
  response/<id>.json                + <id>.body
  script/<id>.json                  + <id>.star
  script_binding/<id>.json
  collection_mapping/<id>.json
  validation_rule/<id>.json
  tag/<name>.json
  ai_scenario/<id>.json
```

### Layer 2: Catalog (the interface go-virtual code uses)

```go
package catalog

// Scope is shared by script bindings, collection mappings and validation rules.
// It is embedded in each model, so their JSON shape does not change.
type Scope struct {
    SpecID      string `json:"specId,omitempty"`
    OperationID string `json:"operationId,omitempty"`
    ResponseID  string `json:"responseConfigId,omitempty"`
}

// Reader is served from memory: no I/O and no error branches in the request path.
type Reader interface {
    Spec(id string) (*models.Spec, bool)
    Specs() []*models.Spec                                 // sorted by name
    Operation(id string) (*models.Operation, bool)         // derived from spec content plus settings
    Operations(specID string) []*models.Operation          // sorted by path, then method
    Response(id string) (*models.ResponseConfig, bool)
    Responses(operationID string) []*models.ResponseConfig // by priority, then ID (stable)
    Script(id string) (*models.Script, bool)
    Scripts() []*models.Script
    Bindings(s Scope) []*models.ScriptBinding              // by order, then ID
    Mappings(s Scope) []*models.CollectionMapping          // by order, then ID
    Validations(s Scope) []*models.ValidationRule          // by order, then ID
    Tags() []*models.Tag
    AIScenarios() []*models.AIScenario
}

type Catalog interface {
    Reader
    Update(ctx context.Context, fn func(tx Tx) error) error // atomic, with revision checks
    Snapshot() *Snapshot                                    // every kind, used by archives
    Restore(ctx context.Context, s *Snapshot, mode RestoreMode) error
    OnChange(fn func(Change)) (cancel func())               // route reload, cache invalidation
}

type Tx interface {
    Reader                             // sees its own writes
    Put(e models.Entity) error         // create or replace
    Delete(kind Kind, id string) error // follows the cascade rules
}
```

```go
package models

// Entity is implemented by every config model.
type Entity interface {
    EntityKind() string
    EntityID() string
    Revision() int64
}
```

That is **about 19 methods for callers and 4 per backend, instead of 59 per backend.** A new entity type, such as admin users or API keys for the auth feature, needs **no backend changes**.

**Mutation rules:**

- Values returned by `Reader` are shared and **read-only**, which keeps the request path free of copying.
- `Tx` hands out copies for editing.
- `Put` stores a deep copy.
- `go test -race` checks the rules.

**Derived operations:** when a spec is loaded or put, the catalog parses its content, keeps the deterministic hashed operation IDs, and merges in the matching `OperationSettings` record. Operations themselves are never stored, so parser improvements take effect automatically.

### Cascade rules, declared once in the catalog

| Deleting | Also deletes or updates |
|---|---|
| spec | its operation settings, response configs, and script bindings, collection mappings and validation rules at spec, operation or response scope |
| response config | its response-scope script bindings and collection mappings |
| script | the script bindings that use it |
| tag (or renaming one) | the response configs that reference it are updated in the same transaction |

### Small model changes

1. **Add `SpecID` to `ResponseConfig`.** It is redundant, but it makes spec-level cascades, re-import and orphan handling simple lookups.
2. **Embed `Scope`** in `ScriptBinding`, `CollectionMapping` and `ValidationRule`. Their JSON stays the same.
3. **Add a `Rev` field** to every entity, for optimistic concurrency across admins and instances.
4. **Replace stored operations with an `OperationSettings` record** (`{ID, SpecID, SignatureConfig}`).
5. **Remove `json:"-"` from `Script.Source`.** It only exists for the file backend, and the file codec handles that instead. Check the script API endpoints so they do not start returning source where they should not.

---

## Coverage of go-virtual's features

| Feature | How it is handled |
|---|---|
| Mock request path | Only `Reader` calls, in memory. The 10–15 MongoDB queries per request go away. |
| Proxy recording | `Update` puts a response config. |
| Admin create, update and delete | `Update` with `Put` and `Delete`. |
| Pipeline reorder | Several `Order` changes in one atomic `Update`. |
| Archives | `Snapshot` and `Restore` cover every kind by construction, which fixes storage-review bug #1 for good. |
| Multi-instance MongoDB sync | `Watch` changes are applied to the catalog record by record, replacing the current "reload routes" approach. |
| Headless read-only mode | The file backend is loaded once and the catalog refuses writes (`ErrReadOnly`). |
| Spec re-import | One transaction does matching, re-keying and orphans. Constraints 2, 3 and 6 in [SPEC_REIMPORT_PLAN.md](SPEC_REIMPORT_PLAN.md) go away, and `RekeyOperation` becomes a transaction helper instead of a storage method. |
| Admin auth, workspaces, history | A new kind, a key prefix, or `Rev` history. No backend changes. |

---

## Trade-offs

- **Each MongoDB instance holds all config in memory.** That is already true for the file backend. MongoDB's 16 MB document limit on spec content is unchanged.
- **Reads on other instances are eventually consistent.** Instance B sees a change after the watch or poll lag, which is already true for routes today. Revision checks stop a stale UI from overwriting newer data. The admin UI may need sticky sessions if read-after-write across instances matters.
- **No server-side queries on MongoDB for config.** go-virtual does not need them.
- **Both storage formats need migrating:** the file layout and the MongoDB documents.
  - Images baked for headless mode must be migrated **in memory at startup without writing**, because their data folder is read-only.
  - This makes the file layout effectively a public format, so it needs a `schemaVersion` in `data/meta.json`.
- **It is a large refactor.** There are about 200 call sites, mostly in `internal/api`, so it should be done in stages.

---

## Migration in stages

1. **Build `internal/catalog`** with the memory backend, plus the shared conformance tests (storage review 3.1).
2. **Add an adapter** that implements today's `storage.Storage` on top of the catalog, so handlers keep working unchanged. Switch `internal/proxy`, `internal/scripting`, `internal/collection` and `internal/collectionresponse` to `Reader`. This is where the MongoDB latency gain shows up.
3. **File backend v2**, plus a loader that reads the old layout (`specs/`, `responses/`, `operations/*.scripts.json`, `*.mappings.json`, `validations.json`, `ai-scenarios.json`, `tags.json`).
4. **MongoDB backend v2** (single `config` collection), plus a migration in `go-virtual init` from today's per-kind collections with JSON-string `data`.
5. **Move handlers to `Update`**, then delete the adapter and the old backends.
6. **Archive v2** built from `Snapshot`, keeping a reader for old archives.

This replaces steps 4–6 of the storage review's suggested order. Its bugs #1–#3 are still worth fixing first in the current code, because they lose data now and each fix is small.

---

## Open questions

1. **Single MongoDB collection or one per kind?** Proposed: a single `config` collection, for one change stream, one polling scan and simple transactions. One per kind is also workable, with no other changes to the design.
2. **Do `Reader` getters return shared read-only pointers, or copies?** Proposed: shared, for request-path speed, enforced by convention and race tests.
3. **Read-after-write across instances for the admin UI:** sticky sessions, or forward admin writes to a leader? Proposed: sticky sessions plus revision conflicts for now.
4. **Should the file journal cover single-record writes too?** Proposed: no. An atomic rename is enough for a single file.
