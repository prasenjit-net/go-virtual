# Spec Re-import Plan

Status: in progress. Idea #2 in FEATURE_IDEAS.md.

Revised after the storage rework (STORAGE_IMPLEMENTATION_PLAN.md, PRs #66–#77). The first version assumed per-backend storage methods and no transactions. Config now lives in the catalog, so re-import is one catalog transaction, and most of the old failure-safety design is gone.

## Goal

Let a user replace the OpenAPI content of an existing spec without losing their work. Today the only route is delete and recreate, which loses every response config, script binding, collection mapping, validation rule, signature config and the spec's settings (mode policy, backend URI, tags, base path).

After re-import:

- Operations whose method and path did not change keep everything attached to them.
- Operations that were renamed (path or path-param change) can be matched to their old version and keep their attachments.
- Operations that disappeared do not lose their attachments silently. They become **orphans** that the user can reattach or delete.
- New operations appear with no configs, as they would on a fresh upload.
- The user sees a diff and confirms it before anything changes.

## Non-goals (for this plan)

- Fetching the spec from a URL or watching a file. This can be added later on top of the same endpoint.
- Rewriting conditions or templates automatically when a request body schema changes. We only warn.
- Full revision history for spec content. Phase 3 keeps one previous version for undo; more can come later.

---

## Constraints found in the current code

These decide the design and must not be broken.

1. **Operations are derived, not stored.** The catalog parses each spec's content (`opCache` in `internal/catalog/state.go`) and gives each operation the ID `parser.OperationID(specID, method, path)`, a hash of the spec ID, method and raw path pattern. The base path is not part of it. The same method and path always give the same ID. What a user edits on an operation (the signature config) is stored separately as an `OperationSettings` record whose ID is the operation ID.

   Consequences:
   - **A renamed operation cannot keep its old ID.** Its children must be **re-keyed** from the old ID to the new one.
   - **An orphaned operation cannot be stored as an operation.** Its description must live on the `Spec`.

2. **The catalog rejects stranded config.** `prepareSpec` (`internal/catalog/rules.go`) refuses new content that removes an operation which still has responses, settings, or op-scoped bindings, mappings or validation rules. The scope checks (`checkScope`, `prepareResponse`, `prepareSettings`) refuse children whose operation does not exist. Re-import has to work with these rules; it must not switch them off.

3. **A `Tx.Put` is checked straight away against the transaction's state so far.** So neither order works for a rename inside a plain transaction: the new content cannot be put while children still point at the old operation, and the children cannot move until the new operation exists. As with `RenameTag`, this needs a dedicated `Tx` method that makes all the changes and then checks the result.

4. **One `catalog.Update` is one unit.** It is atomic on the file backend (journal) and on a MongoDB replica set (transaction). On a standalone MongoDB server every revision is checked before anything is written, and a failure midway says what was applied. No backend-specific code is needed, and there is no crash window to design around.

5. **Revisions replace timestamps.** Every record has a `rev`; a stale one gives `409`. The spec's `rev` is the optimistic lock for re-import.

6. **Deletes already cascade** (`Tx.Delete` and `cascadeTargets`), so no separate cascade helper is needed. The cascade must include orphans.

7. **`PUT /specs/:id` cannot change `Content`.** Re-import gets its own endpoints.

8. **Routes follow the catalog.** The proxy engine rebuilds routes in an `OnChange` listener whenever a spec changes, and other instances apply remote changes through the catalog. Nothing extra is needed for reloading or multi-instance sync.

---

## Design

### 1. Matching old and new operations

Input: the existing operations for the spec (`old`) and the operations parsed from the new content with the **same spec ID** (`new`).

Matching runs in passes. Each pass only looks at operations not matched by an earlier pass.

| Pass | Rule | Result kind |
|---|---|---|
| 1. Exact | Same method and same raw path. The hashed ID is identical. | `unchanged` or `modified` |
| 2. Param rename | Same method, and the path is identical once each `{param}` is replaced with `{}`. For example `/users/{id}` and `/users/{userId}`. | `renamed` (auto) |
| 3. operationId | Same method and same **explicit** OpenAPI `operationId`. Skip the generated `get_users_id` style IDs, because they change with the path. | `renamed` (auto) |
| 4. User override | Pairs supplied in the apply request (`renames`). These win over passes 2 and 3. | `renamed` (manual) |
| — | Old operations still unmatched | `removed` → orphan, or deleted if the user asks |
| — | New operations still unmatched | `added` |

Rules for automatic renames:

- Only propose a pair when it is unique in **both** directions. If two old operations could map to one new one (or the other way round), propose nothing and list the candidates under `ambiguous`, so the user decides.
- A method change is never matched automatically. The user can still pair them manually.

`modified` means the hashed ID matched but something the user cares about changed:

- summary or description
- tags
- declared path, query or header parameters
- declared body fields
- `hasRequestBody`
- the example response

The diff lists each changed field, so the user can see why a mock might now be stale.

### 2. Impact and warnings

For every `unchanged`, `modified` and `renamed` operation, count what is attached: response configs, op-level script bindings, op-level collection mappings, validation rules, response-level bindings and mappings, and whether a signature config exists. Show the counts in the diff.

Then scan for references that the change breaks:

| Change | What to scan | Warning |
|---|---|---|
| Path param renamed (pass 2: `{id}` → `{userId}`) | Response `Conditions` and `ConditionTree` with `source: path, key: id`; response `Body` and `Headers` for `.Path.id` and `pathParam "id"`; collection mapping filter and data rules and collection-response rules with `ValueSourcePath` key `id`; validation rule condition trees; mode-policy AI/proxy conditions on the spec | "3 conditions and 1 template still reference path param `id`" |
| Query, header or body field removed from the declared inputs | Conditions and rules with that source and key | "Condition references query param `page`, which the spec no longer declares" |
| Operation tag removed | `Spec.EnabledTags` and response `Tag` values | Informational only |
| `servers[0]` URL changed | `Spec.BackendURI` | "Spec server URL changed. Backend URI kept as `…`." Never overwrite it automatically. |

Phase 2 adds an opt-in `rewritePathParams: true` that applies the param renames to everything in the first row. Phase 1 only warns.

Put the scanner in a new package, `internal/specdiff/refs.go`, so it can be unit tested without the API layer. Template scanning is text-based (a regex over `.Path.<name>` and `pathParam "<name>"`), so it may show false positives. Say so in the warning text.

### 3. Orphans

Removed operations keep their children. Because an operation cannot be stored (constraint 1), the orphan's description lives on the spec:

```go
// internal/models/spec.go
type OrphanedOperation struct {
    ID          string    `json:"id"`          // the old hashed operation ID that children still reference
    Method      string    `json:"method"`
    Path        string    `json:"path"`
    OperationID string    `json:"operationId"` // OpenAPI operationId, for display
    Summary     string    `json:"summary"`
    OrphanedAt  time.Time `json:"orphanedAt"`
}

type Spec struct {
    // ...existing fields
    OrphanedOperations []OrphanedOperation `json:"orphanedOperations,omitempty"`
}
```

Catalog rules:

- An orphan ID is an **attachable operation ID** for its spec, like a derived operation ID. Responses, operation settings, and op-scoped bindings, mappings and validation rules may point at it. `prepareResponse` takes `SpecID` from the orphan's spec.
- Orphans are not operations. `Operation(id)` and `Operations(specID)` do not return them, so they are never routed and the UI does not list them as operations. The catalog reader gets `Orphan(id) (spec, orphan, ok)` for lookups.
- `prepareSpec` checks orphans: each ID must be a valid ID, unique in the list, and **not** an ID that the content derives (an orphan whose method and path come back must be restored, not kept twice). Method and path must be set.
- The stranded-config check becomes: every attachable ID that has children before the write must still be attachable after it. Removing an orphan that still has children is refused, just like removing an operation.
- Deleting a spec cascades to everything under its orphans as well.

Behaviour:

- Children keep their `OperationID`, so `Responses(orphanID)`, `Bindings(scope)` and the rest keep working for "View configs".
- If a later re-import brings the same method and path back, pass 1 matches the orphan ID, because the hash is the same. The orphan is dropped from the list and its children are live again. To make this work, the planner adds orphans to `old` before matching.
- Orphans are part of the spec record, so archives, `export` and restore carry them, and restore validates them with the same rules.

### 4. Re-keying children: `Tx.ReplaceSpec`

One new transaction method does the whole change:

```go
// internal/catalog/tx.go
// ReplaceSpec stores spec (typically with new Content and OrphanedOperations)
// and moves everything attached to each key of moves onto its value:
// responses, operation settings, and op-scoped script bindings, collection
// mappings and validation rules. Response-scoped bindings and mappings follow
// their response, whose ID does not change. The result must satisfy every
// catalog rule; otherwise nothing is changed.
func (tx *Tx) ReplaceSpec(spec *models.Spec, moves map[string]string) error
```

Steps inside the transaction:

1. Check `spec.Rev` against the stored spec (0 skips the check), and run the spec rules except the stranded-config check.
2. Store the spec. The derived operations and the attachable IDs now come from the new content and orphan list.
3. For each move `from → to` (sorted, for stable output): `to` must be attachable in the new state and `from` must not still be attachable, unless `from == to`. Re-put every response and op-scoped binding, mapping and rule with `OperationID = to`. Move operation settings: if `to` has none, insert a copy under ID `to`, then delete `from`; if `to` already has settings, they win and `from`'s are dropped.
4. Run the stranded-config check against the final state: no child may point at an ID that is no longer attachable. This also catches a forgotten move.

Reattaching an orphan is `ReplaceSpec` with the same content, the orphan removed from the list and `orphanID → target` in `moves`. Deleting an orphan deletes its children (responses through `Tx.Delete`, so their own bindings and mappings go too; then its op-scoped bindings, mappings, rules and settings) and then puts the spec without the orphan, all in one transaction. A `Tx.DeleteOperationConfig(opID)` helper does the deleting and is also used by `removedPolicy: delete`.

### 5. API

Two endpoints: preview, which never writes, and apply.

#### `POST /_api/specs/:id/reimport/preview`

Request:

```json
{ "content": "<openapi yaml or json>" }
```

Response `200`:

```json
{
  "specId": "…",
  "rev": 7,
  "planHash": "sha256:…",
  "info": { "oldVersion": "1.2.0", "newVersion": "1.3.0", "titleChanged": false },
  "summary": { "unchanged": 14, "modified": 3, "renamed": 2, "added": 4, "removed": 1, "ambiguous": 0 },
  "operations": [
    {
      "kind": "renamed",
      "how": "param-rename",
      "old": { "id": "…", "method": "GET", "path": "/users/{id}" },
      "new": { "id": "…", "method": "GET", "path": "/users/{userId}" },
      "changes": ["declaredPathParams"],
      "attached": { "responses": 5, "scriptBindings": 1, "collectionMappings": 2, "validationRules": 1, "signatureConfig": true },
      "paramRenames": { "id": "userId" }
    },
    { "kind": "removed", "old": { "…": "…" }, "attached": { "responses": 2 } },
    { "kind": "added",   "new": { "…": "…" } }
  ],
  "ambiguous": [
    { "old": ["…"], "candidates": ["…"] }
  ],
  "warnings": [
    { "operation": "GET /users/{userId}", "kind": "staleParamRef", "message": "…", "refs": [{ "type": "responseCondition", "id": "…", "name": "Not found" }] }
  ]
}
```

`400` if the content does not parse or validate. Use the same message format as `CreateSpec`.

#### `POST /_api/specs/:id/reimport`

Request:

```json
{
  "content": "<openapi yaml or json>",
  "rev": 7,
  "planHash": "sha256:…",
  "renames": [ { "fromId": "<old op id>", "toMethod": "GET", "toPath": "/users/{userId}" } ],
  "rejectRenames": [ "<old op id>" ],
  "removedPolicy": "orphan",
  "updateInfo": true,
  "rewritePathParams": false
}
```

- `rev` (or `If-Match`): the spec revision the preview was made from. A different stored revision gives the usual `409` with the spec's current `rev`, so another admin's change is not overwritten. The same check also covers changes to the spec's children, because the plan hash (below) includes the attached counts.
- `planHash`: the server recomputes the plan with the overrides applied and returns `409` with the fresh preview if the hash differs. This guarantees the user applies what they reviewed. When `renames` or `rejectRenames` are given, the UI calls preview again with the same overrides first. Preview therefore accepts the same override fields.
- `removedPolicy`: `orphan` (default) or `delete`.
- `updateInfo`: take `version` from the new document (default `true`). The title and description are only overwritten when the user had not customized them, meaning the stored name still equals the old document's `info.title`.
- Never changed by re-import: `BasePath`, `Enabled`, `Tracing`, `UseExampleFallback`, `EnabledTags`, `SignatureHeaders`, `ModePolicy`, `BackendURI`, spec-level bindings, mappings and validations.

Response `200`: the updated spec (`specResponse`, with its new `rev` and `ETag`) and the applied summary.

Add both routes to the route table in [CLAUDE.md](CLAUDE.md) and to [docs/admin-api.html](docs/admin-api.html).

### 6. Apply

The planner (`internal/specdiff`) is pure: `Plan(oldOps, orphans, newOps, overrides) → Plan`, where `oldOps` are the spec's current derived operations and `newOps` are parsed from the new content with the same spec ID. The handler adds attached counts from the catalog reader, which keeps the planner free of storage.

Apply is one `catalog.Update`:

1. Parse the new content (`400` if it does not parse or validate, as on create).
2. Inside the transaction, read the spec, check `rev`, and compute the plan from the transaction's view. Compare its hash with `planHash` and return `409` with the fresh preview if it differs. Computing inside the transaction means nothing can change between the check and the write on this instance; across instances the revision checks in the backend catch it.
3. Build the new spec: `Content`, `Version` and (when `updateInfo`) name and description, `OrphanedOperations` (old orphans minus restored ones, plus removed operations when `removedPolicy` is `orphan`), and `UpdatedAt`.
4. For `removedPolicy: delete`, call `tx.DeleteOperationConfig(old.ID)` for each removed operation.
5. Call `tx.ReplaceSpec(newSpec, moves)`, where `moves` holds every rename (`old.ID → new.ID`). Unchanged and modified operations keep their IDs and need no move.
6. Optional path-param rewrite (Phase 2), in the same transaction.

When the transaction commits, the `OnChange` listener rebuilds routes, and other instances receive the change through the catalog. If anything fails, nothing is applied and the handler returns the error (`400` for a rule violation, `409` for a conflict, `500` otherwise).

There is no pre-import backup archive: the change is atomic, and Phase 3's `PreviousContent` gives undo. Users who want a backup can make an archive first.

Caches that depend on spec content: derived operations are cached by content hash, so they update by themselves. Check at implementation time whether anything else (the AI operation context, collection-response schema lookups) caches per operation ID and needs to listen to `OnChange`.

### 7. Multi-instance (MongoDB)

- Config sync is the catalog's job: other instances apply the change and rebuild their routes. On a replica set the change is one transaction.
- On a standalone server the records are written one by one after every revision has been checked. Another instance polling in the middle may briefly see some children moved before the spec content changed. Its catalog applies remote changes without re-validating them, so it serves what it has; requests in that window may fall back to examples or AI or proxy, as configured. This is the documented standalone limit, not something re-import adds.

### 8. UI

**Spec Detail** ([ui/src/components/SpecManager/SpecDetail.tsx](ui/src/components/SpecManager/SpecDetail.tsx)):

- Add an **"Update spec…"** button next to the existing actions. It opens `ReimportSpecModal`.
- Add an **"Orphaned operations"** section, shown only when the list is not empty. Each row shows method, path, orphaned time, attached counts and the actions **Reattach to…** (an operation picker), **View** and **Delete**.

**`ReimportSpecModal`** (new, in `ui/src/components/SpecManager/`):

1. **Source step.** Paste or upload a file, reusing the input from `UploadSpecModal`. Call preview.
2. **Review step.**
   - Summary chips (unchanged, modified, renamed, added, removed).
   - A grouped list, each row expandable to show changed fields and attached counts.
   - Renamed rows have a "Not a rename" toggle (adds the ID to `rejectRenames`).
   - Removed rows have a "Match to…" picker listing the added operations with the same method first (adds to `renames`).
   - Ambiguous groups must be resolved, or explicitly left as removed plus added, before Apply is enabled.
   - Warnings are shown inline on the affected rows, with links to the response config.
   - A radio for removed operations: "Keep as orphans" (default) or "Delete with their configs". The delete option shows the total count of configs that will be lost.
   - Any override change calls preview again and refreshes `planHash`.
3. **Apply.** Send the request and show the result toast (including the backup archive name). Invalidate the React Query keys for the spec, its operations and its pipeline.

Add to `ui/src/services/api.ts`:

- `specsApi.previewReimport(id, body)`
- `specsApi.reimport(id, body)`
- `specsApi.reattachOrphan(id, orphanId, targetOpId)`
- `specsApi.deleteOrphan(id, orphanId)`

Add the types to `ui/src/types/index.ts`.

Orphan endpoints:

- `POST /_api/specs/:id/orphans/:orphanId/reattach` with `{ "operationId": "<target>" }`. This runs `ReplaceSpec` with the orphan removed and `orphanId → target` as the move. Takes `rev` like other writes.
- `DELETE /_api/specs/:id/orphans/:orphanId` deletes the orphan's config and removes the entry, in one transaction.

If the target operation already has response configs, reattach merges: priorities are kept, so moved configs may interleave. The UI warns about this.

---

## Edge cases

| Case | Handling |
|---|---|
| New content is identical | Preview returns all `unchanged`. Apply still bumps `UpdatedAt`. The UI disables Apply with "No changes". |
| New content is a different API (nearly everything removed) | Works. The UI shows a strong warning when `removed` is more than 50% of the old operations. |
| Same path, method changed (`PUT` → `PATCH`) | Not auto-matched. Shows as removed plus added, and the user can pair them manually. |
| Path moved under a different prefix (`/v1/users` → `/v2/users`) | Not auto-matched unless the explicit `operationId` matches (pass 3). This is common in practice, so pass 3 matters. |
| One operation split into two, or two merged into one | Ambiguous. The user picks one pair, and the rest become added or removed. |
| Recorded responses (`Recorded: true`) on a renamed operation | Re-keyed like the others. The request signature includes the path, so recordings may stop matching. Warn when an operation has recorded responses and its path changed. |
| Spec-level script, collection or validation items | Untouched. They key on `SpecID`. |
| Stats and traces keyed on the old operation ID | Not migrated. History for renamed operations starts fresh. Document this. Traces already store the method and path, so they stay readable. |
| `BasePath` changed in the same request | Not supported here. Use the existing `PUT /specs/:id`. |
| Spec is currently disabled | Re-import is allowed, and it stays disabled. |
| Content contains `$ref` to external files | Same behaviour as create (`IsExternalRefsAllowed = true`). Nothing new. |
| Collection-response configs that read spec response schemas | They resolve from `spec.Content` at runtime, so they pick up the new schema automatically. Add a warning if the operation's declared response status codes changed. |

---

## Testing

All tests run with `-tags unit` unless noted.

**`internal/specdiff` (pure, table-driven):**

- Each pass: exact, param rename, explicit operationId, user override, reject override.
- Ambiguity: 2→1, 1→2, and the generated-operationId exclusion.
- A method change is not matched.
- An orphan restored by pass 1 when the same path returns.
- Dangling-children seeding.
- `modified` field detection, one case per field.
- Reference scanner: conditions, condition trees, templates (`.Path.x`, `pathParam "x"`), collection mapping rules, collection-response rules, validation trees, mode-policy conditions.
- `planHash` is stable across map iteration order. Sort everything before hashing.

**Catalog (`internal/catalog`, against the memory backend, plus the existing file and Mongo catalog tests):**

- Orphan rules: children may point at an orphan; orphan IDs that the content derives, duplicates or bad IDs are refused; removing an orphan with children is refused; spec delete cascades through orphans.
- `ReplaceSpec`: a rename moves responses, settings, and op-scoped bindings, mappings and rules; response-scoped children follow their response; settings collision (target's win); a missing move is refused and nothing changes; a stale `rev` gives a conflict.
- Reload: after `ReplaceSpec`, closing and reopening a file-backed catalog loads everything under the new IDs, and restoring a snapshot with orphans works.

**API handler tests (`internal/api/handler_specs_reimport_test.go`):**

- Preview writes nothing (catalog snapshot unchanged).
- Apply happy path: configs survive and routes are reloaded.
- `409` on a stale `rev` and on a `planHash` mismatch.
- `removedPolicy: delete` cascades fully, including response-level bindings, mappings and validation rules.
- Orphan reattach and orphan delete.
- Invalid content returns `400` and changes nothing.

**Engine test:** after re-import, a request to the renamed path is served by the moved response config, and the old path returns 404 (or the unmatched behaviour).

**Archive:** export with orphans, restore, and the orphans and their children are intact (covered by the catalog snapshot test, plus one archive round trip).

**UI:** component test for the review step (override toggles call preview again, and Apply is disabled while ambiguity remains). Manual browser check via `make dev-all`.

---

## Phases

### Phase 1: core re-import (MVP)

- `OrphanedOperations` on `Spec`; catalog orphan rules, `Tx.ReplaceSpec` and `Tx.DeleteOperationConfig`.
- `internal/specdiff` planner with passes 1–4, `modified` detection and `planHash`.
- Preview and apply endpoints, and the orphan reattach and delete endpoints.
- UI: `ReimportSpecModal` and the orphan section.
- Docs: `docs/specs-and-responses.html`, `docs/admin-api.html`, README API surface, CLAUDE.md route table.

### Phase 2: reference safety

- Reference scanner warnings in preview.
- `rewritePathParams` opt-in rewrite.
- Recorded-response and status-code-change warnings.

### Phase 3: undo and convenience

- `Spec.PreviousContent` and `PreviousContentAt`, with an "Undo last update" action that runs a re-import of the previous content through the same preview flow.
- `go-virtual reimport --spec <id> --file openapi.yaml [--yes]` CLI command for CI, calling the API. Non-interactive mode fails if the plan has ambiguity or removals, unless `--allow-removals` is given.
- Optional: `POST /reimport/preview` accepts `url`, to fetch the spec from a URL.

---

## Open questions

1. **Should a matched operation's `OperationID` display name follow the new document?** Proposed: yes, always take it from the new content.
2. **Should orphans expire?** Proposed: no. They are explicit, and the user deletes them.
3. ~~Should a pre-import backup be mandatory?~~ Dropped: apply is atomic, and Phase 3 adds undo.
4. **For reattach onto an operation that already has configs: merge, or refuse?** Proposed: merge, with a UI warning. Operation settings are the exception: the target's are kept.

---

## As built

**R1 (#79).** As designed. `Tx.ReplaceSpec` refuses a move whose source the spec still has, so configuration cannot be merged from one live operation into another. That isn't needed for re-import.

**R2 (#80).** `KindRestored` was added for an orphan matched by pass 1. Manual renames run right after pass 1, so they win over the automatic passes. An ambiguity group that a later pass partly resolves is still reported if at least one old and one new member are left.

**R3.**
- Apply does not refuse a plan with ambiguity: ambiguous operations are applied as removed plus added, and the plan hash ensures that is what the user reviewed. The UI (R4) asks the user to resolve or confirm.
- `planHash` is optional on apply, for scripted use. When it is given, the server recomputes the plan inside the transaction and answers `409` with `kind: "plan"` and a fresh `preview` if it differs. The hash covers the plan, the attached counts and the title/version info.
- `GET /specs/:id/orphans/:orphanId` returns an orphan with its configuration, for "View configs". Configuration on an orphan is otherwise read-only: operation-scoped endpoints answer 404 for orphan IDs, while `GET/PUT /responses/:id` still work.
- Reattach and orphan delete take the spec's `rev`.
- `updateInfo` compares the stored name and description with the old document's, as planned; the version always follows the document.

**R5.**
- The scanner is `internal/specdiff/refs.go`: `FindRefs`, `RewritePathParams` and `Plan.Warnings`. The caller passes the configuration in (`Config`, `SpecConfig`), so it stays pure.
- Warning kinds are `staleParamRef`, `removedInput`, `recordedPathChanged`, `statusCodeRemoved` and `serverUrlChanged`. Each warning carries `newId`, so the UI shows it on its row; spec-wide ones have none. The UI-side warnings from R4 are replaced by these.
- The template helper is `path "id"`, not `pathParam "id"` as written above. The scan also matches `index .Path "id"` and the legacy `path.id`. Condition values and validation outcomes are scanned as text too, since they can hold templates. Signature settings' path, query and header lists count as references.
- A path param dropped by a manual or operation-id rename (no `paramRenames`) is a `removedInput` warning: there is no new name to rewrite to.
- `rewritePathParams` rewrites only the operation's own configuration, before `ReplaceSpec` in the same transaction. Spec-level items are shared with other operations, so they are reported (`spec: true`) and never rewritten. Script source is not scanned or rewritten. Apply returns `rewritten`, the number of records changed.
- The status-code check is for collection responses only, where it matters: the template comes from the declared response. It compares status code and `templateRef` example name, using the new `parser.DeclaredResponses`, which reads each document once.
- The operation-tag row was dropped: `EnabledTags` filters response tags, not operation tags, so nothing depends on operation tags.
- The plan hash covers the warnings.

**R6.**
- `Spec.PreviousContent` and `PreviousContentAt` are set by a re-import that changes the content, and by nothing else. Undo is a re-import of `previousContent` (the UI opens the review straight away), so undoing twice redoes. Undo turns `rewritePathParams` on by default (pre-ticked in the UI; on in the CLI unless the flag is given), because references left pointing at the newer names are certainly broken once the older path is back. The file backend keeps previous content in its own side file, `<id>.r<rev>.previous.openapi.yaml` (or `.json`); the codec now allows several side fields per kind. `GET /specs` leaves it out.
- `go-virtual reimport` talks to the admin API: `--spec` takes an ID or exact name, `--file` (or `-` for stdin) or `--undo`. It prints the plan and warnings; on a terminal it asks, otherwise it needs `--yes`. Removals and ambiguity need `--allow-removals`. A `409` fails the command with nothing applied. There is no `--url` source and no preview-by-URL endpoint: fetching specs is left to the caller (`curl … | go-virtual reimport --file - --yes`).
- Fix to R3: a removed operation became an orphan even with nothing attached, which undo made visible (undoing an added operation left an empty orphan). Apply now keeps an orphan only while something is attached to it: counted configuration or an operation settings record.

## Pull request breakdown

Stacked, each on the one before, like the storage work.

| PR | Content |
|---|---|
| R1 | This plan; `OrphanedOperation` model; catalog orphan rules, `Tx.ReplaceSpec`, `Tx.DeleteOperationConfig`, reader `Orphan` |
| R2 | `internal/specdiff` planner and plan hash |
| R3 | API: preview, apply, orphan reattach and delete; docs |
| R4 | UI: `ReimportSpecModal`, orphan section |
| R5 | Phase 2: reference warnings, `rewritePathParams`, recorded-response and status-code warnings |
| R6 | Phase 3: undo (`PreviousContent`), `go-virtual reimport` CLI |
