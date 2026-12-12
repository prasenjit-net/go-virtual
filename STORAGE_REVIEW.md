# Storage Review

Status: findings, December 2026. Covers `internal/storage` (memory, file and mongo backends), the archive export and import that sits on top of it, and the request-path usage in `internal/proxy`. `internal/store` (global store, collections, sessions) is only referenced where it compares.

## Summary

The base design is sound: three backends behind one interface, with the file backend reusing the memory backend. The weak points:

- **Consistency rules live in different places.** Cascade deletes, sort order, not-found errors and upsert behaviour each differ by backend.
- **File writes are not crash-safe.**
- **Archives (backups) leave data out.**

Several items below lose data today. They are not only style issues.

---

## 1. Bugs (data loss or inconsistency)

| # | Problem | Where | Effect |
|---|---|---|---|
| 1 | **Archives leave out most config.** Export writes only tags, the global store, collections, specs, scripts, response configs and operation-level script bindings. | [internal/archive/writer.go](internal/archive/writer.go) | A backup and restore loses AI scenarios, spec-level and response-level script bindings, **all collection mappings**, **all validation rules** and operation signature configs. |
| 2 | **A response body that is cleared comes back.** `saveResponseConfig` writes `<id>.body` only when the body is not empty and never deletes an existing `.body` file. | [internal/storage/file.go](internal/storage/file.go) `saveResponseConfig` | Clear a body, restart, and the old body is loaded again. |
| 3 | **Changing spec format loads old content.** `saveSpec` picks `.yaml` or `.spec.json` from the content's first character. `loadSpecContent` tries `.yaml` first. The file with the other extension is never removed. | `saveSpec` / `loadSpecContent` in file.go | Replace YAML content with JSON, restart, and the old YAML is loaded. The spec re-import feature will hit this directly. |
| 4 | **Writes are not atomic, and load errors are silently skipped.** Every save uses `os.WriteFile` directly. On load, a file that cannot be read or parsed is skipped with `continue`. | All writers and `loadAll` in file.go | A crash or full disk mid-write leaves a broken JSON file, and on the next start that entity silently disappears. `internal/store` (global store, collection files) already uses temp file plus rename, so the two packages are inconsistent. |
| 5 | **Cascade deletes differ by backend.** The file backend's `DeleteResponseConfig` and `DeleteResponseConfigsByOperation` also delete response-level bindings and mappings. Memory and mongo do not. The `DeleteSpec` handler never deletes validation rules or operation-level script bindings. The file backend never deletes `operations/<opId>.json` or `operations/<opId>.scripts.json`. | file, memory and mongo `Delete*`; `DeleteSpec` in [internal/api/handler_specs.go](internal/api/handler_specs.go) | Orphaned records build up, and differently on each backend. |
| 6 | **Memory returns shared pointers.** `GetSpec`, `GetOperation`, `GetResponseConfig`, `GetScript`, the list methods and others return the stored pointer. Handlers change it before calling `Update*`. Only validation rules are cloned. | [internal/storage/memory.go](internal/storage/memory.go) | (a) The proxy engine reads the same structs concurrently, which is a data race. (b) `UpdateSpec` can return 400 (for example from `applySpecMode`) after it has already changed the stored spec, so memory and disk diverge until the next successful save. |
| 7 | **Mongo does not sort.** Specs, tags, operations, scripts, AI scenarios, script bindings (all three scopes) and collection mappings (all three scopes) come back in natural order. Memory sorts all of them. Only response configs and validation rules are sorted on mongo. | [internal/storage/mongo.go](internal/storage/mongo.go) | List order in the UI differs by backend. Helpers that run in storage order (`RunForOperation` in `internal/scripting/engine.go`, the runners in `internal/collection/executor.go`) can run in a different order on mongo. The main pipeline (`runScopePipeline`) uses `sort.Slice`, which is not stable, so items with equal `Order` have no fixed order on any backend. |
| 8 | **Mongo `Update*` upserts.** `UpdateTag`, `UpdateOperation`, `UpdateResponseConfig`, `UpdateScript`, `UpdateAIScenario`, `UpdateScriptBinding` and `UpdateCollectionMapping` use `SetUpsert(true)`. Only `UpdateValidationRule` does not. | mongo.go | An update that races with a delete, for example across instances, brings the record back. Memory returns "not found" for the same call. |
| 9 | **There is no `ErrNotFound`.** Memory returns errors built with `fmt.Errorf`. Mongo `Delete*` returns nil when nothing matched. | everywhere | Handlers cannot map 404 consistently. `DeleteSpec` gives 404 on memory and file, and 200 on mongo. |
| 10 | **`genericDoc.Enabled` is declared but never set.** `GetEnabledSpecs` loads every spec, including its full content, and filters in Go. It runs on every route reload and on **every unmatched request** (`recordUnmatchedTrace` in [internal/proxy/engine.go](internal/proxy/engine.go)). | mongo.go, engine.go | On mongo, each 404 reads every spec document and its content. |

---

## 2. Duplicated data: keep or drop?

Redundancy is acceptable where it makes the design simpler. The test is whether each copy stays consistent.

| Data | Stored where | Verdict |
|---|---|---|
| Spec `Content` in a separate `.yaml` / `.spec.json` file next to the metadata `.json` | file | **Keep.** It is human-readable and diffs well. Fix bug #3: store `contentFormat` in the metadata, or delete the other extensions on save. |
| Response `Body` in `<id>.body`, script `Source` in `<id>.star` | file | **Keep**, for the same reason. Fix bug #2. |
| `Name`, `Description`, `Version` in spec metadata, also present in `Content` | all | **Keep name and description**, because they are user overrides. **Make `Version` derived:** refresh it whenever content changes, so it cannot go stale. |
| **Operations** | file: **not stored**, rebuilt from `Content` on every start. Mongo: **fully stored**, including example responses and declared params. | **This is the real inconsistency.** On mongo the derived fields go stale when the parser improves or the content changes. On file they are always fresh. See the recommendation below. |
| `operations/<opId>.json`, holding only `SignatureConfig` | file | This is a user overlay. **Keep the idea, but fix the gaps:** it is written for every operation even when there is nothing to store (the basePath loop in `UpdateSpec`), and it is never deleted. |
| Bindings and mappings grouped by owner (`specs/<id>.scripts.json`, `operations/<opId>.scripts.json`, `responses/<id>.scripts.json`, and the same for `.mappings.json`), while validation rules and AI scenarios each sit in one global file | file | **Drop the per-owner grouping.** It is why re-keying leaves stale copies behind (constraint 3 in [SPEC_REIMPORT_PLAN.md](SPEC_REIMPORT_PLAN.md)) and why orphan files appear. Use one file per entity, as response configs already do (`bindings/<id>.json`, `mappings/<id>.json`, `validations/<id>.json`). Changing an owner ID then needs one write, and nothing can become a stale duplicate. |
| Mongo: the entity as a JSON **string** in `data`, plus hand-promoted query fields (`spec_id`, `operation_id`, `script_id`, `response_config_id`, `source`) | mongo | **Change this.** Store `data` as a real BSON sub-document (JSON to BSON via `bson.UnmarshalExtJSON`) and index `data.operationId` and similar fields directly. This removes the field-promotion rule in CLAUDE.md, the dead `Enabled` field and the binding backfill migration, and makes documents readable in Compass. `Script.Source` (`json:"-"`) stays a special case. This needs a migration. |
| Archive format = the file-backend directory layout | archive | **Decouple them.** The reader and writer copy the file layout, so changing the file layout breaks archives. Write a versioned, entity-based format through list-all methods that the interface lacks today: `GetAllScriptBindings`, `GetAllCollectionMappings`, `GetAllValidationRules`. The missing list methods are why bug #1 exists. |

### Recommendation for operations

**Make operations derived on every backend.** Only `Spec.Content` and a small overlay would be persisted:

```go
type OperationSettings struct {
    ID              string           // the derived operation ID
    SpecID          string
    SignatureConfig *SignatureConfig
}
```

Parsed operations would be cached in process, keyed by spec ID and content hash, in one shared layer above the backends.

- This matches what the file backend already does.
- Parser upgrades take effect automatically.
- Spec re-import becomes simpler, because there is no operation table to reconcile.

**Acceptable alternative**, if keeping mongo's `operations` collection as a redundant cache is preferred: store `contentHash` and `parserVersion` on the spec. Whenever either value differs, rebuild that spec's operations and keep the overlays.

---

## 3. Structural improvements

1. **A shared conformance test suite.** Write `storagetest.Run(t, newBackend)` once and run it against memory, file, and mongo (integration tag). It would cover sort order, not-found errors, cascades, re-keying, update-without-upsert, copy semantics and file-backend restart round trips. This one suite would have caught #2, #3 and #5–#9, and it is how "all three backends behave identically" in CLAUDE.md gets enforced.

2. **Keep backends simple and put rules in one layer.**
   - Backends implement only primitive create/read/update/delete and queries.
   - A single `storage.Service` wrapper owns cascades (`DeleteSpec`, `DeleteOperation`, `DeleteResponse`, each with all their children), cloning, validation and the derived-operation cache.
   - Handlers stop running cascades by hand, and the file backend stops doing its own.

3. **Atomic, crash-safe file writes.** Add one `writeFileAtomic` helper (temp file, fsync, rename, fsync the directory) shared with `internal/store`. On load, log broken files loudly and move them to `*.corrupt` instead of silently dropping them.

4. **A single-writer lock on the data directory** (`flock` on `data/.lock`). Two processes on the same folder, for example two containers or a dev server next to a real one, currently overwrite each other's writes without any warning.

5. **Copy on read and write in the memory backend**, as validation rules already do. Check with `go test -race -tags unit ./...`.

6. **Optimistic concurrency.** Add a `revision` (or use `updatedAt`) to every entity. Use it in the mongo `ReplaceOne` filter and in a comparison in memory, and return a conflict error when it does not match. This prevents lost updates between two admins or two instances. The re-import plan already needs it for specs.

7. **Transactions for multi-record changes on mongo.** Change streams already require a replica set, so use `session.WithTransaction` for cascades, re-keying and re-import. Polling mode on a standalone server falls back to ordered writes.

8. **An integrity check.** Add `go-virtual doctor` or `GET /_api/system/integrity`. It lists orphans and can optionally fix them:
   - a binding pointing at a missing script, operation or response
   - a mapping or validation rule pointing at a missing owner
   - files on disk for entities that no longer exist
   - children of operations that no longer exist

   It doubles as a test helper.

9. **Schema versioning.** Add `data/meta.json` or a mongo `meta` document with a `schemaVersion` and an ordered list of migrations. Today migrations run ad hoc during load (embedded spec content and response bodies, spec-scoped AI scenarios, the binding backfill in `EnsureIndexes`). Run them at startup for the file backend and in `go-virtual init` for mongo, which fits the existing privilege model.

10. **A read cache for mongo.** A single mock request makes about 10–15 mongo round trips:
    - script bindings, validation rules and collection mappings for each scope
    - response configs
    - a `GetScript` for each binding

    Config changes rarely, so serve it from an in-process cache that the existing change-stream or polling sync (`internal/sync`) invalidates. The watcher would need to cover **all** config collections, not only specs, operations, responses and the global store. This cuts latency and keeps mocks working through a short mongo outage. Also leave `content` out of list queries.

11. **Leave room for planned features.**
    - Admin auth needs to store users and API keys.
    - Workspaces need a `workspace_id` on every entity.
    - History or undo needs revisions.

    Adding `revision` now, and leaving a place for a scope key, avoids a second migration later.

---

## 4. Suggested order

1. **Fix bugs #1–#3.** These lose data now, and each is small.
2. **Build the conformance suite (3.1),** then fix #5–#9 against it.
3. **Make file writes crash-safe and lock the data directory (3.3, 3.4).**
4. **Change the file layout and the operation model:** one file per entity, and derived operations on every backend. Do this **before** spec re-import. It removes most of that plan's special cases: re-keying becomes a field change, and the stale-file issue disappears.
5. **Add `storage.Service`, revisions and mongo transactions (3.2, 3.6, 3.7),** plus the integrity check (3.8).
6. **Switch mongo to BSON sub-documents and add the read cache (section 2, 3.10).** This step needs a migration, so it goes with schema versioning (3.9).

## 5. Impact on SPEC_REIMPORT_PLAN.md

If step 4 above is done first:

- `RekeyOperation` no longer needs file-backend special handling. With one file per entity, it is a field update on each child.
- Constraint 3 (per-operation files) goes away.
- The orphaned-operations list on `Spec` is still needed, because operations stay derived from content.
- Archive export must include orphans' children. With entity-based export (section 2) this works automatically. With today's writer, which walks `GetAllOperations`, they would be dropped.
