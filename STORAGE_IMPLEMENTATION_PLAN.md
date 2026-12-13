# Storage Implementation Plan

Status: ready to start, December 2026. Combines [STORAGE_REVIEW.md](STORAGE_REVIEW.md) (findings) and [STORAGE_INTERFACE_PROPOSAL.md](STORAGE_INTERFACE_PROPOSAL.md) (design) into one build plan.

## Ground rules

- **No migration.** All previously stored config data is thrown away: the file `data/` folder, the MongoDB collections and the saved archives. Nothing reads the old file layout, the old MongoDB documents or old archive zips.
- **Old data fails loudly instead of being ignored.** If the server finds old data (for example a `data/specs/` folder or the old MongoDB collections) and no `meta.json` or `meta` record, it refuses to start. The message names what it found and says to delete it or use a different path or database.
- **Runtime data is out of scope.** Collections, sessions and the global store (`internal/store`) and traces (`internal/tracing`) keep their own backends. The only change there is sharing the atomic file-write helper.
- **Every phase is a mergeable step.** `make test` (which already runs `-race -tags unit`) passes after each one. A temporary adapter (Phase 4) lets call sites move over gradually instead of in one huge change.

## Decisions

These resolve the open questions in the proposal. Change them here before starting if you disagree.

| Question | Decision |
|---|---|
| One MongoDB collection or one per kind? | **One `config` collection.** One change stream, one polling scan, simple transactions. |
| Do reads return shared data or copies? | **Shared and read-only.** Readers get an immutable snapshot. Only `Tx` hands out copies for editing. |
| Read-after-write across instances in the admin UI | **Revision conflicts (409) plus sticky sessions**, documented in the clustering guide. There is no leader forwarding. |
| Journal for single-record writes on the file backend? | **No.** An atomic rename is enough for one record. The journal is only for commits that touch several records. |
| MongoDB without a replica set | **Ordered writes with revision checks**, without multi-record atomicity. This is documented as a limitation. Change streams already need a replica set, so polling-mode deployments are the only ones affected. |
| Archive format | **The file-backend layout, zipped**, plus the runtime data files the archive already includes. A backup, a baked headless `data/` folder and an archive then share one format. |

---

## Target architecture

```
api · proxy · scripting · collection · collectionresponse · validation · archive
          │   catalog.Catalog: View() Reader + Update(tx) + Snapshot/Restore + OnChange
  internal/catalog   in-memory immutable state, derived operations, sorting,
                     cascades, reference validation, revisions, defaults
          │   storage.Backend: Load / Commit / Watch / Close
  internal/storage   memory | file | mongo
```

Final packages:

| Package | Contents |
|---|---|
| `internal/storage` | `Backend`, `Record`, `Mutation`, `Change`, error values, the three backends, the backend conformance suite (`storagetest`) |
| `internal/catalog` | `Catalog`, `Reader`, `Tx`, `Scope`, state and indexes, cascade rules, derived-operation cache, snapshot and restore |
| `internal/fsutil` | `WriteFileAtomic`, `RemoveIfExists`, `LockDir` (shared with `internal/store`) |

---

## How each review finding is resolved

| Review item | Resolved by | Phase |
|---|---|---|
| #1 Archives leave data out | `Snapshot` covers every kind, and the archive is built from it | 7 |
| #2 A cleared body comes back | The file codec writes exactly the side files a record produces and deletes the rest | 2 |
| #3 Changing spec format loads old content | Same codec rule: one content file per spec, others removed | 2 |
| #4 Non-atomic writes, silent load errors | `fsutil.WriteFileAtomic`. Load collects errors and refuses to start on a broken record | 2 |
| #5 Cascades differ by backend | Cascade rules live once in the catalog. Backends never cascade | 1 |
| #6 Shared mutable pointers | Immutable snapshot state, and `Tx` edits copies. Memory and disk cannot diverge, because state swaps only after `Commit` succeeds | 1 |
| #7 Sort order differs | Sorting happens once in catalog indexes, with an ID tie-break so it is stable | 1 |
| #8 MongoDB updates upsert | `Commit` uses explicit revisions: rev 0 means insert and fails if the record exists, otherwise replace where the rev matches | 3 |
| #9 No `ErrNotFound` | Readers return `(value, ok)`. `storage.ErrConflict`, `catalog.ErrNotFound`, `catalog.ErrInvalid` and `catalog.ErrReadOnly` are mapped to HTTP status in one helper | 1, 5 |
| #10 Unmatched requests scan every spec | The proxy reads `View()` in memory | 4 |
| Duplicated data: operations stored on MongoDB | Operations are derived in the catalog. Only `OperationSettings` is stored | 0, 1 |
| Duplicated data: bindings and mappings grouped by owner | One file or document per record | 2, 3 |
| Duplicated data: MongoDB JSON string plus promoted fields | `data` is a BSON sub-document, with no promoted fields | 3 |
| Duplicated data: archive tied to the file layout | Kept on purpose: the archive *is* the file layout, from one codec | 7 |
| 3.1 Conformance suite | `storagetest.RunBackend` and catalog tests | 0–3 |
| 3.2 One rules layer | `internal/catalog` | 1 |
| 3.3 Atomic writes | `internal/fsutil` | 2 |
| 3.4 Data folder lock | `fsutil.LockDir` | 2 |
| 3.5 Copy semantics | Immutable state | 1 |
| 3.6 Optimistic concurrency | `Rev` on every entity, end to end through the API | 0, 1, 5 |
| 3.7 Transactions | `Update` → one `Commit`. The file journal and MongoDB transactions make it atomic | 1–3 |
| 3.8 Integrity check | The catalog validates references on every write. Load reports problems instead of dropping records | 1 |
| 3.9 Schema versioning | `meta.json` / `meta` record with `schemaVersion: 1`. There are no migrations yet | 2, 3 |
| 3.10 MongoDB read cache | Inherent: all reads are in memory | 4 |
| 3.11 Room for planned features | New kinds need no backend work, and `Rev` is in place | 0 |

---

## Phase 0: Models

Change the models first, so later phases build against their final shape. This is a fresh start, so storage-only leftovers can simply be deleted.

**`internal/models`:**

1. **Add an `Entity` interface:**
   ```go
   type Entity interface {
       EntityKind() Kind // spec, operation_settings, response, script, script_binding,
                         // collection_mapping, validation_rule, tag, ai_scenario
       EntityID() string
       Revision() int64
       SetRevision(int64)
   }
   ```
   Put `Kind` and its constants in `models`, so neither `storage` nor `catalog` has to import the other just for them.
2. **Add `Rev int64 \`json:"rev"\``** to `Spec`, `ResponseConfig`, `Script`, `ScriptBinding`, `CollectionMapping`, `ValidationRule`, `Tag`, `AIScenario` and the new `OperationSettings`.
3. **Add a `Scope` struct** (`SpecID`, `OperationID`, `ResponseConfigID`, with the existing JSON tags), with `Kind()`, `TargetID()` and `Valid()`.
   - *Implemented differently from the first draft:* `ScriptBinding`, `CollectionMapping` and `ValidationRule` keep their flat scope fields and gain a `Scope() Scope` accessor. Embedding would have broken about 140 struct literals that set the fields by name. The wire JSON is the same either way, and the catalog only needs the accessor.
   - `CollectionMapping.Scope()` now returns a `Scope` instead of a string. Callers use `.Scope().Kind()`.
4. **Add `SpecID` to `ResponseConfig`.** It is set by the catalog on `Put` from the operation's spec, and is never trusted from the client.
5. **Add `OperationSettings{ID, SpecID, SignatureConfig, Rev}`.**
   - `Operation` stays a model but is **not** an `Entity`, because it is never stored.
   - Remove `Operation.Responses`, which is unused for storage. Check UI usage first.
6. **`Script.Source`:** change `json:"-"` to `json:"source"`.
   - Delete `scriptWithSource` in `internal/api/handler_scripts.go`.
   - Check the script list endpoint. If it should not return source, return a summary DTO there.
7. **Delete storage-only leftovers:**
   - `Spec.Operations`
   - `Spec.AIScenarios` and the spec-scoped AI scenario migration
   - `Spec.Content` embedding migration logic
   - response body embedding migration logic
   - `migrateBindingRelationshipFields`

   Leave `Spec.Mode` / `ProxyMode`, because they are part of the API (`/specs/:id/mode`, `/proxy-mode`). Removing those is a separate API cleanup.

**Tests:** model JSON round trips, so `Scope` embedding keeps the wire format. Validate `Scope` (exactly one ID set).

---

## Phase 1: Backend interface, memory backend, catalog

### 1a. `internal/storage` interface and memory backend

```go
type Record struct {
    Kind models.Kind
    ID   string
    Rev  int64
    Data json.RawMessage
}
type RecordRef struct{ Kind models.Kind; ID string }
type Mutation struct {
    Put       *Record
    Delete    *RecordRef
    ExpectRev int64 // Put: 0 = must not exist. Delete: the current rev.
}
type Change struct {
    Put    []Record
    Delete []RecordRef
}

type Backend interface {
    Load(ctx context.Context) ([]Record, error)
    Commit(ctx context.Context, muts []Mutation) error
    Watch(ctx context.Context, fn func(Change)) error // ErrWatchUnsupported
    Close() error
}

var (
    ErrConflict         = errors.New("storage: revision conflict")
    ErrWatchUnsupported = errors.New("storage: watch not supported")
    ErrReadOnly         = errors.New("storage: read-only")
)
```

- **Memory backend:** a map keyed by kind and ID, with revision checks in `Commit`. It is not a no-op, so the conformance suite exercises conflicts. About 60 lines.
- **`internal/storage/storagetest`:** `RunBackend(t, func() (Backend, cleanup))` covers:
  - insert, replace and delete
  - conflict on a stale rev, insert-exists and delete-missing
  - a multi-mutation commit with one bad mutation applies nothing
  - `Load` after `Commit` returns exactly the committed set
  - large data, such as 5 MB spec content
  - IDs with unusual characters (tag names are user input)

### 1b. `internal/catalog`

**State:** an immutable `state` struct holding maps by kind and ID, plus prebuilt indexes:
- `opsBySpec`
- `responsesByOp`, sorted by priority then ID
- `bindingsByScope`, `mappingsByScope`, `validationsByScope`, each sorted by order then ID
- `bindingsByScript`
- `specsSorted`, `scriptsSorted`, `tagsSorted`, `aiScenariosSorted`

It is published through `atomic.Pointer[state]`.

**API:**

```go
type Catalog interface {
    View() Reader                                   // a consistent snapshot; cheap
    Update(ctx context.Context, fn func(tx Tx) error) error
    Snapshot() *Snapshot                            // every record, every kind
    Restore(ctx context.Context, s *Snapshot, replace bool) error
    OnChange(fn func(ChangeSet)) (cancel func())
    Close() error
}
```

`Reader` and `Tx` are as in the proposal. The single addition is `View()`, so one request sees one consistent snapshot.

**Update flow:**

1. Take the writer mutex.
2. Build a `Tx` over the current state. It uses copy-on-write maps, and edits work on deep copies.
3. Run `fn`. Each `Put` validates the record, assigns `Rev = current + 1` and records a mutation. Each `Delete` expands the cascade and records the mutations.
4. If the caller supplied a rev on a `Put` (from the API), compare it with the current rev and fail with `ErrConflict` if they differ.
5. Call `backend.Commit(all mutations)`. On error, discard everything and return the error.
6. Build the new state and its indexes, swap the pointer, and notify `OnChange` with the changed kinds and IDs.

**Validation on Put (this is the integrity check, done up front):**

| Kind | Rules |
|---|---|
| spec | content parses and validates (the parser runs here, and its result goes into the derived-operation cache) |
| operation_settings | the operation exists among the spec's derived operations |
| response | the operation exists. `SpecID` is set from it |
| script_binding | `Scope` is valid, its target exists, and the script exists |
| collection_mapping | `Scope` is valid and its target exists |
| validation_rule | `Scope` is spec or operation (not response) and the target exists |
| tag | the name is not empty. The default tag cannot be deleted |
| ai_scenario | the name is unique, case-insensitive (the current rule) |

**Cascade rules (only in the catalog):**

| Deleting | Also deletes or updates |
|---|---|
| spec | its operation settings, responses, and script bindings, collection mappings and validation rules at spec, operation or response scope |
| response | its response-scope script bindings and collection mappings |
| script | the script bindings that use it |
| tag | responses using it move to the default tag, and it is removed from every `Spec.EnabledTags` |

`Tx.RenameTag(old, new)` is a helper that does the rename and updates the references in the same commit.

**Derived operations:**
- `parser.Parse` runs once per spec content hash. The result is cached as `map[contentHash][]Operation`.
- On state build, the `OperationSettings` overlay is applied.
- IDs remain `generateOperationID(specID, method, path)`.

**Defaults:** when `Load` returns no `meta` record, so the store is empty, the first `Update` also writes the default tag and `models.DefaultAIScenarios()`. This replaces the three places that seed defaults today.

**Load:**
- Decode every record.
- Check references using the same rules as `Put`.
- Records that fail are collected in a `LoadReport`. The server refuses to start and lists them, unless `storage.allowInvalidOnLoad: true` is set, in which case they are skipped and shown at `GET /_api/system/integrity`. This matters most for hand-edited, baked headless data.

**Watch:** a `Change` from the backend is applied to state without calling `Commit`. Indexes are rebuilt and `OnChange` is notified. Changes arriving for records the instance just wrote are recognised by rev and skipped.

**Read-only:** `catalog.Open(backend, Options{ReadOnly: true})`. `Update` returns `ErrReadOnly`. Used in headless mode.

**Tests (`internal/catalog`):**
- Every validation and cascade rule.
- Index sort order, including ties.
- `Tx` reads its own writes.
- A failing backend `Commit` (a fake) leaves the state unchanged.
- Conflict on a stale client rev.
- `View` stays consistent while an `Update` runs (a `-race` test with concurrent readers).
- The derived-operation cache is reused for identical content.
- Watch apply and echo suppression.
- Defaults are seeded exactly once.
- Snapshot then restore round trip, with both `replace` and merge.

---

## Phase 2: File backend

**Layout** (`storage.path`, default `./data`):

```
data/
  meta.json                     {"schemaVersion":1,"createdAt":"…"}
  .lock                         flock while the server runs (not taken in read-only mode)
  journal.json                  only during a multi-record commit
  spec/<id>.json                + <id>.openapi.yaml | <id>.openapi.json
  operation_settings/<id>.json
  response/<id>.json            + <id>.body
  script/<id>.json              + <id>.star
  script_binding/<id>.json
  collection_mapping/<id>.json
  validation_rule/<id>.json
  tag/<escaped-name>.json
  ai_scenario/<id>.json
store.json, collections/        runtime data, unchanged (internal/store)
```

**Codec (`internal/storage/filecodec.go`):** a table of kinds, each with an optional side-file field.

| Kind | JSON field moved to a side file | Side file |
|---|---|---|
| spec | `content` | `.openapi.yaml`, or `.openapi.json` if the content starts with `{` |
| response | `body` | `.body` |
| script | `source` | `.star` |

`Encode(Record) → (json []byte, sides map[filename][]byte)` and `Decode` are the inverse. **Rule:** when writing a record, delete every possible side file for that kind and ID that `Encode` did not produce. This fixes review bugs #2 and #3 by construction.

**Writes:**
- `internal/fsutil.WriteFileAtomic`: temp file in the same folder, fsync, rename, fsync the folder.
- Single-mutation `Commit`: write the side files first, then the JSON, each atomically.
- Multi-mutation `Commit`:
  1. Write `journal.json` atomically, holding all mutations in full.
  2. Apply them in order.
  3. Remove the journal.

  At startup, an existing journal is replayed before `Load`. Puts and deletes are idempotent, so replaying twice is safe. In read-only mode a journal at startup is a fatal error, with a clear message.
- Revision checks use the backend's in-memory rev map, built at `Load`. That is safe because the folder lock guarantees a single writer.

**Load:** read `meta.json`.
- **Missing, with an empty folder:** create it.
- **Missing, with old-layout folders present** (`specs/`, `responses/`, `operations/`): refuse to start.
- **Unknown `schemaVersion`:** refuse to start.

Corrupt files are reported to the catalog's `LoadReport`, never silently skipped.

**`internal/store`:** switch `GlobalStore.save` and `FileCollectionBackend.writeLocked` to `fsutil.WriteFileAtomic`, so there is one implementation.

**Tests:**
- The `storagetest` suite.
- Side-file cleanup, the cases for bugs #2 and #3.
- Crash simulation: write a journal, "crash" before applying, reopen, and check the state.
- A second process blocked by the lock.
- Read-only with a journal present fails.
- Old-layout detection.
- A corrupt JSON file appears in the `LoadReport`.

---

## Phase 3: MongoDB backend

**Documents:** one collection, `<prefix>config`:

```
{ _id: "<kind>/<id>", kind: "<kind>", rev: <int64>, data: { …model as BSON… } }
{ _id: "meta", kind: "_meta", schemaVersion: 1, createdAt: … }
```

- JSON → BSON with an exact converter (`internal/storage/bsonjson.go`), not `bson.UnmarshalExtJSON`: extended JSON would turn user values such as `{"$oid": …}` into BSON types. A record is stored as a sub-document only when converting back gives the same bytes. Otherwise `data` holds the JSON text. Examples are a number written `1.0`, a key starting with `$` or containing `.`, or a duplicate key. Both forms load the same way. Round-trip tests cover every model.
- **Old-data guard:** if any of the old collections (`<prefix>specs`, `<prefix>responses` and so on) exist and `meta` does not, refuse to start.

**Commit:**
- **Replica set** (detected once through `hello.setName`): `session.WithTransaction`.
  - Put with `ExpectRev == 0` → `InsertOne`. A duplicate key is `ErrConflict`.
  - Otherwise `ReplaceOne({_id, rev: ExpectRev})`. Zero matched is `ErrConflict`.
  - Delete → `DeleteOne({_id, rev})`. Zero deleted is `ErrConflict`.
- **Standalone:** the same operations, ordered, outside a transaction. A failure midway returns an error saying which mutations were applied. This limitation is documented.

**Watch:** built into the backend, not taken from `internal/sync`. The polling watcher there fingerprints `data` as a string, so it cannot see changes inside a sub-document.
- Change stream with `fullDocument: updateLookup`, starting at the cluster time captured just before `Load`, so nothing committed between `Load` and `Watch` is lost. If the stream breaks, a refresh scan runs first and a new stream starts from that scan's time.
- Polling scans `{_id, rev}`, then fetches only the documents that changed.
- The backend tracks the revisions it has loaded, committed or reported. It drops echoes of its own commits and replays of what `Load` already returned.
- `auto` falls back to polling on a standalone server. `off` returns `ErrWatchUnsupported`.
- `startMongoSync` in `cmd/server/serve_sync.go` keeps its global-store watch on `internal/sync` and replaces the route-collection watch with `catalog.Run`.

**Indexes:** `go-virtual init` creates one index, on `kind`. Delete the old `EnsureIndexes` list. The server does not need the index to work, because `Load` does a full scan either way.

**Tests:**
- The `storagetest` suite under the integration build (`make test-coverage-integration`).
- Transaction rollback on a forced conflict.
- Watch delivers puts and deletes.
- BSON round trip for every model.
- Old-collection detection.
- Two catalogs on one database stay in sync, including when both start at once on an empty database. `catalog.Open` reloads and retries when seeding the defaults conflicts with another instance.

---

## Phase 4: Wiring, adapter, and read-path switch

**Wiring (`cmd/server/serve.go`):** build `storage.Backend` from `storage.type`, then `catalog.Open(backend, opts)`. In headless mode, open the catalog read-only and use a read-only file backend: no lock, no journal replay, no `meta.json` creation.

**Temporary adapter (`internal/catalog/legacy.go`):** `LegacyStore` implements today's `storage.Storage` on top of the catalog. Reads come from `View()`, and each write method becomes a one-line `Update`. Its cascade methods (`DeleteResponsesByOperation`, `DeleteScriptBindingsByScript`, …) still delete exactly what they name, so callers that rely on them keep working; deleting a parent through the catalog already cascades on its own. Operations are derived from spec content, so `CreateOperation`/`UpdateOperation` only accept operations the spec defines and store their signature settings as `OperationSettings`. This keeps `internal/api`, `internal/archive` and the 136 `NewMemoryStorage()` call sites in tests compiling while consumers move over.

- Swap `storage.NewMemoryStorage()` in tests for `catalogtest.NewLegacyStore(t)`.
- **Delete the old memory, file and mongo backends in this phase.** There is no data to keep, so nothing needs them.

MongoDB route sync through the old change streams is gone; only the global store still uses `internal/sync`. `cmd/server` runs `Catalog.Run` so changes from other instances are applied.

**Read-path consumers switch to `catalog.Reader` (PR 6b):**

| Package | Change |
|---|---|
| `internal/proxy` engine | `NewEngine` takes the `*catalog.Catalog`. Take `View()` once per request in `ServeHTTP` and pass it down. The engine rebuilds its routing table in an `OnChange` listener when a change touches a spec; listeners run before `Update` returns, so a write is served by the next request. `routeSyncLoop`, `StartRouteSync`, `ReloadRoutes` and the handlers' calls to it are gone. A matched route entry is resolved again against the request's view (`resolveRoute`), so the spec and operation (with its settings) always come from the same view as everything else. `recordUnmatchedTrace` reads `View().Specs()`, which fixes #10. Pipeline order is (order, step type, ID). |
| `internal/proxy` recorder | Looks up and writes in one `Update`, so concurrent saves for one signature cannot duplicate; the per-signature locks are gone. Skips read-only catalogs and missing operations. |
| `internal/scripting` engine | No store. `RunOneBinding` and `RunBindings(scope)` take a `Source` (`Script`, `Bindings`), which `catalog.Reader` implements; the three per-scope copies of the binding loop are one. |
| `internal/collection` executor | No store. `Run(src, scope)` replaces `Run`/`RunForSpec`/`RunForOperation`; equal orders keep the catalog's ID order. |
| `internal/collectionresponse` service | No store. `TryMatch`, `ValidateAgainstOperation` and `ResolveTemplateFor` take the spec content; the engine passes it from the request's view. Using the catalog's derived response definitions is left for later. |
| `internal/validation` runner | Already storage-free; the engine passes it `Validations(scope)` from the view. |

**Tests:** the existing engine, scripting and collection tests pass against `catalogtest`. Add a test that a write through `Update` is served by the proxy on the next request, with no explicit route reload.

---

## Phase 5: Admin API

Move `internal/api` from `LegacyStore` to `catalog.Catalog`, one handler file per change.

- **Reads:** `h.cat.View()`. Not found becomes `404` through `ok == false`.
- **Writes:** `h.cat.Update(ctx, func(tx) …)`. **Remove every handwritten cascade:**
  - `DeleteSpec`: the response, mapping and operation loops
  - `DeleteScript`: `DeleteScriptBindingsByScript`
  - tag rename and delete in `handler_system.go`
  - the basePath loop in `UpdateSpec`, which is now derived
- **Multi-record actions become one transaction:**
  - pipeline reorder (`/pipeline/reorder` and the script binding reorder endpoints)
  - response clone with its bindings and mappings
  - tag rename
  - spec create (spec plus default settings)
- **One error mapper**, `writeStoreError(c, err)`:

  | Error | Status |
  |---|---|
  | `ErrNotFound` | 404 |
  | `ErrInvalid` | 400 with the validation message |
  | `ErrConflict` | 409 with the current rev |
  | `ErrReadOnly` | 403 |

- **Revisions in the API:**
  - Every entity response includes `rev`.
  - `PUT` and `DELETE` accept `rev`, in the body or an `If-Match` header.
  - If `rev` is present, it is checked. If absent, last write wins, so scripts and curl keep working.
  - The UI always sends it.
- **Handler `ReloadRoutes` calls are deleted.** `OnChange` handles them.
- `GET /_api/system/integrity` returns the `LoadReport`.

**UI (`ui/src`):**
- Add `rev` to the types.
- Send `rev` on update and delete.
- On 409, show "Changed by someone else. Reload?" and refetch through React Query.
- Script viewers read `source` from the normal payload.

**How the UI does it (PR 10):**
- `services/api.ts`: every update and delete takes the rev the page read and sends it as `If-Match` (`writeRecord`). A `rev` in a request body is moved into that check. Errors are typed: `ApiError` (with `status`) and `ConflictError` (409, with the current rev).
- Pages often still hold the record from before their own save while it refetches. The client remembers which rev each of its own writes produced (from `ETag`, or the body) and moves a stale rev forward along that chain, so a page never conflicts with itself; a change by anyone else is not in the chain and still conflicts.
- Edit forms send the rev from when the form was filled: editors that refill from every new `config` use its current rev; editors that fill once (script editor, collection response editor) keep the rev from then.
- A `MutationCache` handler shows one banner for a 409 ("Changed by someone else. Reload?") or a read-only 403. Reload refetches every query and remounts the page (the outlet is keyed), so forms are filled again from the current records.
- Deleting a tag refetches everything, since it also changes responses and specs.
- Script viewers already read `source` from the normal payload; nothing to change.

When this phase is done, nothing in `internal/api` or `cmd/server` uses `LegacyStore` except the archive manager. `LegacyStore` and `internal/storage/interface.go` are deleted in Phase 7, once archives are built from `Snapshot` (see there).

**Tests:**
- The existing handler tests, moved to `catalogtest`.
- A conflict test per entity type.
- Cascade tests through the API: delete a spec and check that nothing of it remains in `Snapshot()`.
- Pipeline reorder is atomic.

**Specs, operations, responses, scripts and bindings (PR 7–8):**
- These handlers read from `View()` and write in one `Update` each. `Handler` keeps a `LegacyStore` only for the handlers PR 9 moves.
- `rev` checks: `If-Match` (`"3"`, `W/"3"`, or `*` for "any") or `rev` in the body; `DELETE` also takes `?rev=`. A value that is not a positive integer is a 400. `GET` and writes set `ETag`.
- A 409 body is `{"error", "kind", "id", "rev"}`, where `rev` is the current one (`storage.RevisionConflict`). A read-only catalog gives 403.
- An operation's `rev` is that of its `OperationSettings` record, or 0 when there is none. Setting the signature config to `null` deletes the record.
- Spec and response binding handlers share one implementation (`handler_bindings.go`); the per-scope files are gone.
- Response clone copies the response's script bindings and collection mappings in the same transaction.
- Pipeline reorder: an unknown step is a 404 and nothing changes.
- Every `Reader` list is a non-nil slice, so empty lists are `[]` in JSON, as before.

**Mappings, validations, tags and AI scenarios (PR 9):**
- The same pattern: reads from `View()`, one `Update` per write, `rev`/`If-Match`/`ETag`, and the shared error mapper. `Handler` no longer holds a `LegacyStore`.
- Bindings, mappings, validations and the pipeline share one `scopeTarget` (spec, operation or response config, with its 404 message).
- Tag delete is `tx.Delete(KindTag)`, which moves responses to the default tag and removes the tag from specs' enabled tags in the same transaction. The handwritten `replaceTagWithDefault` and `renameTagUsage` are gone. Renaming stays unsupported in the API; `Tx.RenameTag` is there when the UI wants it.
- Creating a tag that exists is a 400, as before.
- AI scenario names are unique ignoring case, checked by the catalog; create and update no longer rebuild the whole list.
- `--setup` seeds the missing default AI scenarios through the catalog, in one transaction.
- `GET /_api/system/integrity` returns `{ok, readOnly, problems: [{kind, id, error}]}` from `LoadProblems`.

---

## Phase 6: Spec re-import builds on this

Not part of this plan, but it is what this plan unlocks. Update [SPEC_REIMPORT_PLAN.md](SPEC_REIMPORT_PLAN.md) once Phase 5 is merged:

- `RekeyOperation` becomes a `Tx` helper in the catalog. No backend work.
- Constraints 2, 3, 4, 6 and 8 in that plan go away. Constraint 1 (deterministic IDs) stays.
- Orphans: allow responses, bindings and mappings whose operation is listed in `Spec.OrphanedOperations` to pass `Put` validation.

---

## Phase 7: Archives

- **Export:** `cat.Snapshot()` → encode each record with the file codec → zip, plus `store.json` and `collections/` from `internal/store`, plus `manifest.json`. The manifest holds:
  - `schemaVersion`
  - `appVersion`
  - counts per kind
  - checksums
- **Restore:** unzip → decode → `cat.Restore(snapshot, replace)`. The catalog validates every record before anything is committed, so a bad archive changes nothing. Then restore the global store and collections as today.
- **Headless bake:** `go-virtual export --out data.zip` and the documented "unzip into `/app/data`" step use the same format. The README's "export `data/`" workflow is unchanged, and `data/` is now a valid archive layout too.
- Delete the old `internal/archive/reader.go` / `writer.go` path logic, and keep `ArchiveManager` (list, create, delete, download, upload).
- **Tests:** snapshot → zip → restore round trip on all three backends, with every kind present. An archive with a broken reference is rejected with no changes made.
- **Then delete `LegacyStore` and `internal/storage/interface.go`.** The archive manager is their last production user. Tests that seed through `catalogtest.NewLegacyStore` (proxy, scripting, collection, collectionresponse, api, archive) move to catalog transactions or small `catalogtest` helpers, and `catalogtest.AddSpec`/`AddOp` take a `*catalog.Catalog`.

**As built (PR 11):**
- `storage/filecodec.go` holds the data folder codec (`EncodeRecordFiles`, `DecodeRecordFiles`, `MetaFile`, `CheckMetaFile`); the file backend and archives both use it.
- Archive format version 2: `meta.json`, every record as `<kind>/<name>.json` plus side files, `store.json`, `collections/<name>.json`, `manifest.json` (counts, including `records` per kind, and a checksum for every other file). Version 1 archives are refused.
- Restore verifies the version and every checksum, refuses files the manifest does not list, decodes every record, then calls `cat.Restore` once: a bad archive changes nothing, the global store and collections included. Store and collection problems after a successful catalog restore are reported, not undone. `created`/`updated` are counted by kind.
- `go-virtual export --out data.zip [--label]` reads the configured storage read-only (no file lock, so it can run next to a server) and writes the same ZIP. Unzipped into an empty `storage.path`, it is served as is, headless included.
- `catalog.CopyView()` returns a Reader of private copies. `LegacyStore` and `storage.Storage` are gone. Tests use `catalogtest.Store`, a test-only record-at-a-time wrapper with the ~35 methods they need (each write one transaction, reads are copies); `AddSpec`/`AddOp` take it.

---

## Phase 8: Cleanup and docs

- **CLAUDE.md:**
  - Rewrite the "Storage backends" section around `Backend` and `Catalog`.
  - **Delete the MongoDB field-promotion rule, its checklist and the table.**
  - Replace "verify all three backends" with "add the kind to the catalog rules and the file codec; run `storagetest`."
  - Update the package map (`internal/catalog`, `internal/fsutil`).
- **Docs:**
  - `docs/configuration.html`: `storage.allowInvalidOnLoad`, and the old-data refusal.
  - `docs/clustering.html`: the single `config` collection, standalone-mode limits, sticky sessions for the admin UI, and 409 behaviour.
  - `docs/admin-api.html`: `rev`, `If-Match`, 409, and `/system/integrity`.
  - README "Storage Backends" and "Horizontal Scaling".
- **Config:** remove keys that only existed for old indexes or migrations, if there are any.
- **`go-virtual init`:** creates `meta` and the `kind` index for MongoDB, and `meta.json` for file storage.

### As built (PR 12)

- `go-virtual init` used to create `data/specs` and `data/responses`, which are old-layout markers, so `serve` refused the folder `init` had just made. It now creates `data/` and `data/collections/` and opens the folder as a file backend, which writes `meta.json` (and refuses a folder that already holds old data). For MongoDB it still opens the backend, which writes the `meta` document, and runs `EnsureIndexes`. `serve --setup` does the same for MongoDB.
- No config keys existed only for the old indexes or migrations, so none were removed.
- Docs also updated beyond the list above: `docs/getting-started.html` (init output, data folder layout, `export` and `--setup` flags) and `docs/collection-mappings.html` (mappings are now in archives).

---

## Pull request breakdown

| PR | Content | Depends on |
|---|---|---|
| 1 | Phase 0 models | — |
| 2 | Phase 1a backend interface, memory backend, `storagetest` | 1 |
| 3 | Phase 1b catalog with full tests | 2 |
| 4 | Phase 2 file backend and `internal/fsutil` (and `internal/store` switched to it) | 2 |
| 5 | Phase 3 MongoDB backend | 2 |
| 6 | Phase 4 wiring, `LegacyStore`, tests on `catalogtest`, old backends deleted | 3, 4, 5 |
| 6b | Phase 4 read-path switch (proxy, scripting, collection, collectionresponse, validation on `catalog.Reader`; fixes #10) | 6 |
| 7–8 | Phase 5 API for specs, operations, responses, scripts and bindings (one PR) | 6b |
| 9 | Phase 5 API for mappings, validations, tags and AI scenarios; `GET /_api/system/integrity`; `internal/api` off `LegacyStore` | 7–8 |
| 10 | Phase 5 UI `rev` and 409 handling | 7 |
| 11 | Phase 7 archives; deletes `LegacyStore` and `internal/storage/interface.go` (test helpers move to the catalog) | 9 |
| 12 | Phase 8 docs and CLAUDE.md | all |

PRs 4 and 5 can be done in parallel after PR 2. PR 11 needs PR 9 (it removes `LegacyStore`) and can run in parallel with PR 10.

---

## Risks

| Risk | Mitigation |
|---|---|
| Copying the state maps on every `Update` costs O(entities) | Config is thousands of records at most. Measure in a benchmark (`BenchmarkUpdate` with 10k responses). If needed, rebuild only the indexes of the kinds that changed. |
| Memory per instance holds all spec content and bodies | Same as the file backend today. Log the total size at startup. |
| BSON round trip changes number types inside `map[string]any` (conditions, mapping defaults) | The round-trip test for every model in Phase 3. If it fails, store `data` as JSON text after all. The rest of the design does not change. |
| A standalone MongoDB server has no multi-record atomicity | Documented. A partial failure names what was applied, and a retry is safe because puts are rev-checked. |
| A large handler rewrite introduces regressions | `LegacyStore` lets PRs 7–9 be small. The existing handler tests stay green throughout. |
| UI and API clients that do not send `rev` | `rev` is optional: last write wins when it is absent. |
