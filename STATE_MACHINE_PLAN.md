# State Machine Plan

A state machine gives a mock a memory with rules. A machine is a **blueprint**: it lists the states, the events that move an instance between them, the conditions on each move, and which attributes are kept. What gets persisted is an **instance**: one run of the blueprint, such as order `o-123`. An instance has a current state and a small set of typed attributes.

Today this behaviour takes a script or a set of collection mappings. A machine expresses it with no code, draws it as a diagram, and refuses moves the API would never allow, such as shipping an unpaid order.

This plan supersedes idea #6 ("Stateful scenarios") in `FEATURE_IDEAS.md`.

---

## Goal

- Define a machine under a spec: states, events, transitions with guards, typed attributes, and the rules that store them.
- Attach a machine to a **spec**, an **operation** or a **response config**. An attachment either **sends an event** built from the request, or **queries** an instance. The result is available to response matching, conditions and templates, like the output of a validation rule or a collection mapping.
- Persist instances, either **per session** or **globally** (a per-machine setting), on the same storage backends as the rest of the runtime data.
- Send events to an instance and query it from the admin API, using the machine's ID or its name.
- Design machines visually in a drag-and-drop designer, which also lints the machine, simulates events, and shows the live instances.

## Decisions taken

| Question | Decision |
|---|---|
| What is an "event ID"? | An event **name** defined by the machine (`pay`, `ship`), plus an optional **idempotency key**, so a retried request does not apply the same event twice. |
| What is the "state ID" used to query? | The **instance key**, read from the request by the attachment (for example the `{orderId}` path parameter). An event for an unknown key creates the instance in the initial state, unless the machine says otherwise. |
| Who sees an instance? | A **per-machine setting**: `session` (each `X-Virtual-Session-Id` has its own `o-123`, like collections) or `global` (all clients share it). The default is `session`. |
| Where does a definition live? | It **belongs to one spec**. It is deleted with the spec, kept across re-import, and included in archives. |
| Where can a machine be attached? | To the **spec** (every request to it), an **operation**, or a **response config**. |
| Deleting a machine that has bindings | Its bindings are deleted with it, after a UI confirmation that shows them. |
| Does a rejected event fail the request? | No. The binding reports `rejected` and a reason; the user adds a response (for example 409) with a `state` condition. |
| Can go-virtual generate instance keys? | Not in this plan: keys always come from the request. A `uuid` source could be added later without breaking anything. |
| Limits | Fixed: 50 history entries and 100 idempotency keys per instance, 10,000 instances per scope. |

## Non-goals (for this plan)

- **Proxy-mode traffic.** The pipeline returns at step ⑤ before validations and mappings run, and attachments run with those. Proxied requests do not drive machines in v1.
- **Hierarchical or parallel states** (statecharts). Machines are flat: one current state per instance.
- **Nested attribute values.** Values are string, number, boolean or null; objects and arrays are rejected (see [Values](#4-values-and-types)).
- **Background schedulers.** Timed transitions (Phase 5) are applied lazily, when the instance is next read.

---

## Concepts

```
           blueprint (config, in the catalog)                 runtime data (store)
 ┌─────────────────────────────────────────────┐      ┌───────────────────────────────┐
 │ StateMachine  "order"  (spec: shop)          │      │ instance  order / o-123        │
 │   states:  created → paid → shipped …        │ ───▶ │   scope:   session s-9         │
 │   attributes: amount:number, carrier:string  │      │   state:   paid                │
 │   transitions: pay  created→paid  [guard]    │      │   attributes: {amount: 42}     │
 └─────────────────────────────────────────────┘      │   version: 3, history: […]     │
            ▲                    ▲                     └───────────────────────────────┘
            │                    │
 StateMachineBinding     StateMachineBinding
 POST /orders/{id}/pay   GET /orders/{id}
 mode: event "pay"       mode: query
 key: path.id            key: path.id
```

| Term | Meaning |
|---|---|
| **Machine** | The blueprint. A stored config record owned by a spec. |
| **State** | A named node. One is the initial state; any can be marked final. |
| **Event** | A named trigger (`pay`) with attributes, sent to one instance. |
| **Transition** | "On event E in state S, if the guard holds, go to state T and apply these store rules." |
| **Attribute** | A named, typed value kept on the instance. The machine declares every attribute it can store. |
| **Store rule** | Part of a transition: what to write to the instance's attributes (set, unset, increment). |
| **Instance** | One persisted run of a machine, identified by **machine + scope + key**. |
| **Scope** | `global`, or `session:<id>` for a machine with session visibility. |
| **Binding** (attachment) | Connects a machine to a spec, an operation or a response config. Says whether to send an event or query, which instance key to use, and how to build the event from the request. |

---

## Design

### 1. The machine definition (catalog kind `state_machine`)

```jsonc
{
  "id": "sm-7f3a",
  "specId": "shop",
  "name": "order",                       // unique within the spec; usable in URLs and templates
  "description": "Order lifecycle",
  "enabled": true,
  "visibility": "session",               // "session" | "global"
  "onMissingInstance": "create",         // "create" | "reject": what an event for an unknown key does
  "initialState": "created",
  "states": [
    { "name": "created",   "layout": { "x": 0,   "y": 0 } },
    { "name": "paid",      "layout": { "x": 240, "y": 0 } },
    { "name": "shipped",   "layout": { "x": 480, "y": 0 } },
    { "name": "delivered", "final": true, "layout": { "x": 720, "y": 0 } },
    { "name": "cancelled", "final": true, "layout": { "x": 240, "y": 160 } }
  ],
  "attributes": [
    { "name": "amount",   "type": "number" },
    { "name": "currency", "type": "string", "default": "EUR" },
    { "name": "paidAt",   "type": "string" },
    { "name": "carrier",  "type": "string" },
    { "name": "attempts", "type": "number", "default": 0 }
  ],
  "transitions": [
    { "id": "t0", "event": "create", "from": ["created"], "to": "created",
      // only on a new instance: a second "create" for the same key is rejected
      "guard": { "condition": { "source": "instance", "key": "eventCount", "operator": "eq", "value": "0" } },
      "store": [ { "op": "set", "attribute": "amount", "from": "event", "key": "amount" } ] },
    {
      "id": "t1", "event": "pay", "from": ["created"], "to": "paid",
      "guard": { "operator": "AND", "children": [
        { "condition": { "source": "event", "key": "amount", "operator": "gt", "value": "0" } }
      ]},
      "store": [
        { "op": "set", "attribute": "amount", "from": "event", "key": "amount" },
        { "op": "set", "attribute": "paidAt", "from": "meta",  "key": "now" }
      ]
    },
    { "id": "t2", "event": "pay", "from": ["created"], "to": "created",
      "store": [ { "op": "increment", "attribute": "attempts", "from": "literal", "value": 1 } ] },
    { "id": "t3", "event": "ship",   "from": ["paid"], "to": "shipped",
      "store": [ { "op": "set", "attribute": "carrier", "from": "event", "key": "carrier" } ] },
    { "id": "t4", "event": "deliver", "from": ["shipped"], "to": "delivered" },
    { "id": "t5", "event": "cancel", "from": ["created", "paid"], "to": "cancelled" }
  ],
  "rev": 4
}
```

Rules for the definition:

- **Names.** Machine, state and event names match `^[A-Za-z][A-Za-z0-9_.-]{0,63}$`. Attribute names match `^[A-Za-z_][A-Za-z0-9_]{0,63}$`, so `{{.State.order.attributes.paidAt}}` works in templates. `*` is reserved.
- **`from`** lists states, or is `["*"]` for "any state that is not final". A transition whose `to` equals its `from` is a self-transition. It changes only attributes, as `t2` does to count failed payments.
- **Transition selection.** Candidates are the transitions whose `event` matches (or is `*`) and whose `from` includes the current state. They are tried **in the order listed**; the first whose guard holds wins. No guard means "always". This makes "pay with amount > 0 → paid, otherwise stay and count the attempt" a pair of transitions, and the order is visible and editable in the designer.
- **Guards are pure.** A guard reads only the event and the instance, never the HTTP request:

  | Source | Key | Meaning |
  |---|---|---|
  | `event` | attribute name | an attribute of the incoming event |
  | `attribute` | attribute name | the instance's stored attribute, before this transition |
  | `instance` | `state`, `key`, `eventCount` | facts about the instance |

  Because guards don't read the request, the same machine works from any binding, from the admin API and in the designer's simulator. Guards reuse `models.ConditionNode` and the existing condition evaluator: AND, OR and NOT, with all its operators.
- **The machine declares every attribute it can store.** Store rules may target only declared attributes, and stored values are always converted to the declared type. Events may carry undeclared attributes; guards can read them, but they are never stored. This answers "the machine dictates which attributes to store".
- **Store rules** run in order, after the guard passes and before the state changes:

  | `op` | Effect |
  |---|---|
  | `set` | Write a value from `event` (key), `attribute` (copy), `literal` (value) or `meta` (`now`, `event`, `previousState`, `key`, `idempotencyKey`). |
  | `unset` | Remove the attribute; its default applies again on read. |
  | `increment` | Add a number, from `literal` or `event`, to a number attribute. A missing value counts as its default, or 0. |

  A store rule that reads an event attribute the event lacks is skipped, unless it is marked `required`. In that case the event is rejected with `missing_attribute`.
- **`layout`** holds the designer's node positions. It is part of the definition, so the diagram looks the same for everyone and survives archives. The engine ignores it.

### 2. The binding (catalog kind `state_machine_binding`)

```jsonc
{
  "id": "smb-12",
  "operationId": "op-pay",              // or "specId" or "responseConfigId": exactly one is set
  "machineId": "sm-7f3a",               // must belong to the same spec
  "name": "pay the order",
  "outputKey": "order",                 // result at .State.order and in conditions as state "order.*"
  "mode": "event",                      // "event" | "query"
  "event":          { "sourceType": "literal", "sourceKey": "pay" },
  "instanceKey":    { "sourceType": "path",    "sourceKey": "orderId" },
  "idempotencyKey": { "sourceType": "header",  "sourceKey": "Idempotency-Key", "skipWhenMissing": true },
  "attributes": [
    { "targetField": "amount",   "sourceType": "body", "sourceKey": "payment.amount" },
    { "targetField": "currency", "sourceType": "body", "sourceKey": "payment.currency", "skipWhenMissing": true }
  ],
  "when": null,                         // optional ConditionNode: skip the binding unless it holds
  "order": 0,
  "enabled": true,
  "rev": 2
}
```

- **Mapping rules.** `event`, `instanceKey`, `idempotencyKey` and `attributes` reuse `models.FieldMappingRule`, the same "where does this value come from" rule as collection mappings, with its `skipWhenMissing` and `defaultValue`. Its sources (`path`, `query`, `header`, `body`, `session`, `store`, `literal`) gain `script`, `collection` and `validation`, so an attribute can come from an earlier step's output. The event name can be a literal, or read from the request (`body.action`) for one-endpoint-many-actions APIs.
- **`when`** reuses `ConditionNode`, with every request-side source the response matcher has, including `validation`. A typical use: only send `pay` if the `paymentValid` validation rule passed.
- **`mode: query`** reads the instance and changes nothing. `event`, `idempotencyKey` and `attributes` are ignored.
- **Where to attach is a design tool, not just a location:**
  - **On the spec:** the binding runs for **every request** to the spec, before the operation's bindings. This suits machines about the whole service rather than one resource. For example, a global machine `service` (states `up`, `degraded`, `down`, instance key the literal `default`) with a spec-level **query** binding: every operation can then match on `state service.state eq down`. A 503 response config with that condition answers on that operation; today that means one such response per operation, since go-virtual has no spec-wide responses. A tester flips the state with `POST …/instances/default/events {"event": "outage"}`. A spec-level **event** binding can count requests or record the last call for every endpoint.
  - **On an operation:** the binding runs **before** response matching. Its result can decide which response is sent; for example, a response config with the condition `state order._status eq rejected` answers 409.
  - **On a response config:** the binding runs only when **that response was chosen**, after matching. "Only a 201 creates the order; a 400 changes nothing" is then one binding on the 201 response. Its result can only be used in that response's body and headers.

### 3. Where it runs in the request pipeline

```
① route → ② session → ③ recorded → ④ scripts → ⑤ proxy → ⑥ validations
  → ⑥.5 collection mappings (spec, op)
  → ⑥.7 state machine bindings (spec, then op)      NEW
  → ⑦ response matching   (conditions may use source "state")
  → ⑦.5 collection mappings (response)
  → ⑦.7 state machine bindings (response)           NEW
  → ⑧ template render     (.State.<outputKey>.*)
```

> **Changed in SM9:** bindings are now steps of their scope's pipeline (④ spec, ⑥ operation, ⑦.5 response), run by `order` with that scope's scripts, validations and collection mappings, instead of the separate phases ⑥.7 and ⑦.7 above. Ties run scripts, validations, collections, then bindings. A failing validation skips the bindings after it, and spec-scope bindings run before the proxy check.

- Bindings at one level run in `order`. Each binding loads the instance fresh, so two bindings on the same instance in one request see each other's changes.
- Bindings are independent: there is no transaction across bindings, or across a binding and a collection mapping. A later failure does not undo an earlier applied event. Real APIs behave the same way, and it keeps the store simple.
- A binding never fails the request. Every outcome is reported in its result (next section); the user decides the HTTP answer with response conditions.

### 4. Values and types

Attribute values are `string`, `number` (float64), `boolean` or `null`. Objects and arrays are rejected, both in events and in admin writes.

- **Typing on the way in.** Path, query and header values arrive as strings, and body values keep their JSON type. When a value is stored, it is converted to the declared type: `"42"` → `42`, `"true"` → `true`, and `""` → `null` for non-string types. A value that does not convert rejects the event with `invalid_attribute`, naming the attribute but not echoing the value. This follows the rule from the schema check that values stay out of logs.
- **null versus missing.** `null` is a stored value; `unset` removes the attribute. `exists` is true for a null value, and `eq null` matches it. A missing attribute reads as its declared `default`, if any.
- **Numbers** are float64. Integers above 2^53 lose precision. The machine editor says so, and string attributes are the answer for large IDs. Templates render whole numbers without `.0`.
- **Limits** per instance: 64 attributes, 4 KiB per string value, 256-byte keys and idempotency keys. Hitting a limit rejects the event with `limit_exceeded`. Each machine also has an instance cap (default 10,000 per scope, configurable), so one runaway test cannot fill the store.

### 5. Processing an event

The engine (`internal/statemachine`) is pure. `Apply(machine, instance, event, now) → (newInstance, Result)` does no I/O, which makes it easy to test, and lets the simulator and the admin API use exactly the same code.

1. **Resolve.** The machine must exist and be enabled, the key must be non-empty, and the scope is `global` or `session:<id>`. For a session machine with no session on the request, the result is `error: no_session` (the attachment UI warns about this).
2. **Load** the instance. If it is missing: with `onMissingInstance: create`, start a new instance in the initial state, with defaults applied; otherwise the result is `rejected: not_found`.
3. **Idempotency.** If the event has an idempotency key that this instance has already seen, return the stored result unchanged, with `_status: duplicate`. A reused key with a different event name or attributes returns `rejected: idempotency_conflict`. The last 100 keys per instance are kept with a hash of their event.
4. **Select a transition** (section 1).
   - **Final state:** an instance in a final state with no matching transition is `rejected: final_state`.
   - **Unknown state:** an instance whose state the machine no longer has (the machine was edited) can only leave through a `from: ["*"]` transition; otherwise it is `rejected: unknown_state`.
   - **No match:** if nothing matches, the result is `rejected: no_transition`, and the trace records why each candidate failed.
5. **Apply** the store rules, check types and limits, set the new state, and increment `version` and `eventCount`. The transition is appended to `history` (the last 50).
6. **Persist** with compare-and-set on `version`. On a version conflict (another request changed the instance in the meantime), go back to step 2, up to 3 times; then return `error: conflict`. Applying is pure, so a retry is safe.

### 6. The result

Every binding exposes one result, in templates as `.State.<outputKey>` and in conditions as source `state`, key `<outputKey>.<field>`:

| Field | Event mode | Query mode |
|---|---|---|
| `_status` | `applied`, `rejected`, `duplicate`, `skipped` (`when` was false) or `error` | `found`, `not_found`, `skipped` or `error` |
| `reason` | `no_transition`, `final_state`, `unknown_state`, `not_found`, `invalid_attribute`, `missing_attribute`, `limit_exceeded`, `idempotency_conflict`, `no_session`, `conflict`, `no_key` | `no_session`, `no_key` |
| `state` | state after the event (unchanged when rejected) | current state |
| `previousState` | state before the event | — |
| `event`, `transition` | event name, chosen transition ID | — |
| `created` | true if this event created the instance | — |
| `key`, `version`, `eventCount` | instance facts | instance facts |
| `attributes.<name>` | stored attributes after the event | stored attributes |

Example: one response config for `POST /orders/{orderId}/pay` returns 200 with `{"status": "{{.State.order.state}}", "paidAt": "{{.State.order.attributes.paidAt}}"}`. A second, higher-priority config with the condition `state order._status eq rejected` returns 409 `{"error": "order is {{.State.order.state}}"}`.

### 7. Persistence of instances

Instances are **runtime data**, like the global store and collections, not catalog config. They are not revisioned with the catalog, they change on every request, and they are not part of `cat.Update`.

```go
// internal/store
type StateInstance struct {
    MachineID    string
    Scope        string            // "global" or "session:<id>"
    Key          string
    State        string
    Attributes   map[string]any    // string | float64 | bool | nil
    Version      int64             // compare-and-set token
    EventCount   int64
    MachineRev   int64             // definition revision at the last event (diagnostics)
    History      []StateHistoryEntry   // bounded, newest last
    Idempotency  []IdempotencyRecord   // bounded
    CreatedAt, UpdatedAt time.Time
    ExpiresAt    *time.Time        // session scope only
}

type StateBackend interface {
    Get(machineID, scope, key string) (*StateInstance, bool, error)
    // CompareAndSwap stores inst if the stored version is expected (0 = must not exist).
    CompareAndSwap(inst *StateInstance, expected int64) error // ErrVersionConflict
    Delete(machineID, scope, key string) error
    List(machineID string, filter StateFilter, cursor string, limit int) ([]StateInstance, string, error)
    CountByState(machineID string, scope string) (map[string]int, error)
    DeleteScope(scope string) error          // a session ended
    DeleteMachine(machineID string) error    // the machine was deleted
}
```

| Backend | Layout | Compare-and-set |
|---|---|---|
| memory | map plus a mutex | under the mutex |
| file | `data/states/<machineID>/<sha256(scope + "\x00" + key)[:32]>.json`, written atomically with `fsutil`, keeping the scope and key inside | per-instance lock in the process; the data folder is already locked to one process |
| mongo | collection `<prefix>states`, `_id: "<machineID>\|<scope>\|<key>"` | `UpdateOne({_id, version: v}, {$set…, version: v+1})`; creation is `InsertOne`, and a duplicate-key error is a conflict |

- **Session-scoped instances** live in the same backend, with `ExpiresAt = now + session.inactivityTimeout`, refreshed on each access.
  - They are deleted when their session is invalidated (a hook on `SessionRegistry.Invalidate`, and the admin "end session").
  - Expired ones are removed by a sweeper every minute (memory, file), and are ignored on read in every backend.
  - On Mongo, a TTL index on `expiresAt` helps, but correctness does not depend on it. Like the existing `kind` index, it is created only by `go-virtual init` or `serve --setup`.
  - One backend for both scopes keeps compare-and-set the same everywhere, which Redis sessions could not offer through their plain `Set`.
- **Multi-instance.** With `storage.type: mongo`, every read goes to Mongo, and compare-and-set keeps concurrent events on one instance correct across instances. Memory and file storage are single-instance, as they are today.
- **Seeds and copy-on-write (Phase 5).** For session machines, the admin API can create **seed** instances in the global layer. A session that reads a key it does not have sees the seed, and copies it on its first event. This is how collections already behave (a shared base with session overlays), so "every test starts with order `o-1` already paid" needs no setup calls.

### 8. Catalog integration

- **Kinds.** Add `KindStateMachine` (`state_machine`, after `Spec`) and `KindStateMachineBinding` (`state_machine_binding`, after `ValidationRule`, so after `Response` and `StateMachine`) to `models.AllKinds`, with `Rev` fields, `newEntity` in `codec.go`, and no side files (definitions are small JSON).
- **Validation** in `rules.go`:
  - A machine's `specId` must exist.
  - Names must be unique per spec.
  - The initial state and every `from`/`to` must exist, and `*` is not allowed as `to`.
  - Store targets must be declared, `increment` only targets numbers, and literal values must fit the declared type.
  - Guard sources must be `event`, `attribute` or `instance`.
  - A binding needs exactly one scope ID, a machine **of the same spec** as the spec, operation or response it is attached to, and an `outputKey` unique among the state bindings it runs with. A literal event that no transition handles is not refused, so that editing a machine never strands its bindings: the binding lint reports it as a warning, and at run time the event returns `no_transition`.
- **Cascades:**

  | Deleted | Also deleted |
  |---|---|
  | spec | its machines and their bindings |
  | machine | its bindings (the UI confirms, showing the count) |
  | operation or response config | its bindings |

  Instances are runtime data: after the commit, an `OnChange` listener calls `DeleteMachine` for each deleted machine.
- **Re-import.** `moveOperationConfig` also moves operation-scoped bindings. Response-scoped bindings follow their response, whose ID does not change. `checkStranded` counts bindings. The re-import plan lists bindings in its impact and warns when a removed operation has some. Machines belong to the spec, not to an operation, so re-import never touches them.
- **Editing a machine with live instances** is allowed. Instances keep their state name and attributes, and the engine deals with the differences:
  - **A state that no longer exists** is `unknown_state` (section 5).
  - **A changed attribute type** means a stored value is converted on read; one that does not convert reads as null, and the trace says so.

  Before saving, the designer calls `GET …/summary` and warns: "3 instances are in state `paid`, which this change removes."
- **Archives** carry definitions and bindings automatically, since they are catalog kinds. Global instances (and seeds) go into `states/` in the archive, with checksums in the manifest, the same way `collections/` does. Session instances are not archived. Restoring replaces the global instances. `go-virtual export` includes them.

### 9. Admin API

Definitions and bindings follow the existing conventions: `If-Match` or a `rev` field for writes, 409 on a stale revision, `ETag` on responses, and 403 when the catalog is read-only.

| Method | Path | Purpose |
|---|---|---|
| GET, POST | `/specs/:id/state-machines` | list or create machines of a spec |
| GET, PUT, DELETE | `/state-machines/:id` | get, update or delete a machine |
| POST | `/state-machines/lint` | lint a draft definition without saving: errors and warnings for the designer |
| POST | `/state-machines/simulate` | run a list of events against a draft, from a given state and attributes, and return each step's result; nothing is stored |
| GET, POST | `/specs/:id/state-machine-bindings` | spec bindings |
| GET, POST | `/operations/:id/state-machine-bindings` | operation bindings |
| GET, POST | `/operations/:id/responses/:respId/state-machine-bindings` | response bindings |
| GET, PUT, DELETE | `/state-machine-bindings/:id` | get, update or delete a binding |

Instances are addressed by machine **ID or name**. A name needs its spec, so there are two equivalent roots: `/state-machines/:id/instances` and `/specs/:specId/state-machines/:machine/instances`, where `:machine` is an ID or a name. The scope is `?session=<id>` for session machines; it is required there and refused for global ones.

| Method | Path (under an instances root) | Purpose |
|---|---|---|
| GET | `/` | list instances: filter by `state`, paged with `cursor` and `limit` |
| GET | `/summary` | count of instances per state (used for the designer's live view and edit warnings) |
| GET | `/:key` | query one instance: state, attributes, version, history |
| POST | `/:key/events` | send an event: `{"event": "pay", "attributes": {"amount": 42}, "idempotencyKey": "k1"}`; returns the result from section 6 |
| PUT | `/:key` | set the state and attributes directly, bypassing transitions (seeding and repair). `If-Match` takes the instance version |
| DELETE | `/:key` | delete one instance |
| DELETE | `/` | delete all instances in the scope (resets between tests) |

`POST …/events` answers 200 with the result for `applied` and `duplicate`. Rejections are 422, with the same body and `reason`. An unknown machine or a missing session parameter is 404 or 400. Version conflicts on `PUT` are 409, matching the catalog.

### 10. Scripts (Phase 5)

A Starlark module, so scripts can use machines where the no-code bindings stop:

```python
r = state_machine.send("order", key=path["orderId"], event="pay", attributes={"amount": 42})
if r["_status"] == "rejected": ...
o = state_machine.get("order", key="o-123")
```

It uses the same engine and backend, in the request's session scope. Script tests run against an ephemeral scope, as the store does today.

### 11. Tracing and metrics

- **Trace.** Each binding adds a `StateMachineTrace` entry:
  - binding, machine, scope, key, mode, event
  - the from and to states, `_status`, `reason`
  - the attributes that changed: names only for rejected events, and values only where trace bodies already show them
  - every candidate transition with the guard result. This answers "why was my event rejected?" (compare idea #3 in `FEATURE_IDEAS.md`)
  - duration

  It also appears in the trace's pipeline timeline.
- **Metrics:** `govirtual_state_machine_events_total{spec, machine, event, status}` and `govirtual_state_machine_instances{spec, machine, scope_kind}` (sampled).
- **Logs:** a debug line per event, and a WARN line on `conflict` after retries or on backend errors. Keys and values are not logged at INFO level or above.

### 12. UI

**Spec detail: "State machines" panel.** It lists machines with state count, binding count, live instance count and enabled flag, plus New, Duplicate and Delete. Delete shows what goes with the machine. Below it, a "State machine bindings" panel holds the spec-level bindings.

**Designer** (`/specs/:id/state-machines/:mid`): a drag-and-drop canvas, an inspector, a lint panel, a simulator and a live view. How it is built is in [section 13](#13-building-the-designer).

**Spec detail, operation detail and the response config editor: "State machine bindings" panel**, next to Collection Mappings.
- Pick a machine of the spec, the mode, the event (a dropdown of the machine's events, or "read from request"), and the instance key source.
- Then the attribute mappings (the existing mapping-rule editor; target names suggested from the machine's attributes and the events' guards), the idempotency key, `when` and the output key.
- A hint explains the difference between spec, operation and response bindings (section 2).
- The response body editor's template autocomplete gains `.State.<outputKey>.*`.

**Trace detail:** a "State machines" section per binding, showing "order o-123: created → paid (pay)" or "rejected: no_transition", with the candidate list.

### 13. Building the designer

#### Library: React Flow

The designer uses **React Flow** (`@xyflow/react`), checked in December 2026:

| | |
|---|---|
| Version | 13.1.0 (13.0.0 came out in November 2026) |
| Licence | MIT. "React Flow Pro" is a paid set of examples, not a separate library. |
| Fits the app | Peer dependency React ≥ 18; the UI has React 18.3. Its styles follow a `.dark` class on the page, which is how `Layout.tsx` already switches themes, so dark mode works without extra code. |
| Size | About 90 KB gzipped with its core package `@xyflow/system` and the d3 drag and zoom modules. It is loaded only on the designer page (see [Code layout](#code-layout)). |
| Gives us | Pan and zoom, dragging, selection, handles, drag-to-connect with validation, reconnecting edges, custom nodes and edges, HTML edge labels, a minimap, keyboard access (focusable nodes, ARIA labels), and `screenToFlowPosition` for drops from a palette. |

Points specific to version 13, to check in the first PR:
- `onNodesChange` receives a changeset, not an array as in 12.
- The colour mode prop is now `forceColorMode`. We don't need it, because the `.dark` class does the job.
- It bundles zustand 5 internally. The app uses zustand 4, so the two copies stay separate. This is harmless; upgrading the app to zustand 5 is optional.

Alternatives considered:
- **JointJS:** the core is open source, but the editor parts (stencil, inspector, undo) are commercial.
- **Cytoscape.js:** strong at graph analysis and layout, but weak as an interactive editor inside React.
- **Mermaid or Graphviz:** render-only.
- **Our own SVG:** full control, but rebuilding pan, zoom, drag, connect, selection and keyboard access would take weeks.

**Auto layout:** `@dagrejs/dagre` (MIT), loaded only when "Auto layout" is used. `elkjs` handles edge labels better, but it is an 8 MB package under EPL-2.0 or GPL-3.0, which is not worth it for machines this size.

#### One model, two views

```
                 Zustand designer store
   draft (StateMachine) · selection · history · baseRev · dirty
                          │
        commands: pure (draft, args) → draft, unit-tested
              ┌───────────┴────────────┐
      Table / form view           Canvas view
           (SM6)                     (SM7)
                         toFlow(draft, overlays) → nodes, edges
                         React Flow events       → commands
```

- **The draft is the only source of truth.** The canvas's nodes and edges are always *derived* from it by `toFlow`, and never edited directly. Every React Flow event becomes a command on the draft. This avoids the usual React Flow trap where the graph's own state and the domain model drift apart. It is also why the table view (SM6) and the canvas (SM7) can share one store, one undo history and one save path.
- **Commands** live in `model/commands.ts`. Each one keeps the draft consistent:

  | Command | Also does |
  |---|---|
  | `addState(name, position)` | picks a free name (`state1`, `state2`, …) |
  | `renameState(old, new)` | rewrites `from`, `to` and `initialState` |
  | `deleteStates(names)` | removes the transitions to them, removes them from other transitions' `from` (deleting a transition left with no source), and clears `initialState` if it was one of them |
  | `moveStates(positions)` | one history entry per drag |
  | `setInitial(name)`, `setFinal(name, bool)` | |
  | `addTransition(from, to)` | new transition with a placeholder event, `event1` |
  | `reconnect(transitionId, oldFrom, {from \| to})` | moves one end of one edge |
  | `removeSource(transitionId, from)` | removes one source state; deletes the transition if none is left |
  | `updateTransition(id, patch)`, `reorderTransitions(ids)` | order decides which guard is tried first |
  | `addAttribute`, `renameAttribute`, `deleteAttribute` | rename rewrites store rules and `attribute`-source guards |
  | `updateMachine(patch)` | settings: name, visibility, behaviour on a missing instance |

#### From the model to the canvas

| Model | On the canvas |
|---|---|
| A state | Custom node `StateNode`: the name, a double border when final, a live-count badge, a lint ring (red for errors, amber for warnings), and a highlight while simulating. Four handles, each usable as source or target (`ConnectionMode.Loose`). |
| The initial state | A **start** pseudo-node (a filled dot) with one edge to the initial state. Dragging that edge's end to another state makes that state initial. The start node cannot be deleted. |
| A transition with `from: [a, b]` | One edge per source state (`t1@a`, `t1@b`). Selecting one highlights its siblings, and the inspector edits the shared transition. |
| `from: ["*"]` | An **any state** pseudo-node (dashed), with an edge to the target, instead of an edge from every state. |
| A self-transition | A custom edge path that loops above the node. |
| Several transitions between the same two states, or guarded variants of one event | The custom edge bends each one by its index, so they don't overlap. Labels show the order: `1. pay [amount > 0]`, `2. pay`. |
| A guard | A `[…]` suffix on the label with a short form of the condition; the full condition is in a tooltip. |

The custom edge, `TransitionEdge`, uses React Flow's `BaseEdge` and `EdgeLabelRenderer`, so labels are clickable HTML. Self-loops and bent paths come from small pure geometry helpers in `model/geometry.ts`.

#### Interactions

- **Add a state:**
  - drag "State" or "Final state" from the palette onto the canvas (dropped at `screenToFlowPosition`)
  - or double-click empty canvas
- **Add a transition:**
  - Drag from a state's handle to another state. The new transition is selected, and the inspector focuses its event field.
  - Dropping the connection on empty canvas creates a new state there, already connected, so a machine can be drawn in one gesture.
  - `isValidConnection` refuses edges into the start and any-state pseudo-nodes.
- **Change an edge:** drag either end to another state (`onReconnect` → `reconnect`).
- **Delete:** Delete or Backspace. `onBeforeDelete` asks for confirmation when the deletion would remove transitions, or a state that live instances are in. The deletion then becomes `deleteStates` or `removeSource`.
- **Move:** React Flow moves nodes in local state during the drag, so it stays smooth. `onNodeDragStop` commits the positions to the draft as one undo step.
- **Navigation:** snap to a 16 px grid, minimap, zoom controls, fit view.
- **Keyboard:**
  - Cmd/Ctrl+Z to undo, Shift+Cmd/Ctrl+Z to redo, Cmd/Ctrl+S to save, Delete to delete
  - Arrow keys move the selection (React Flow)
  - Tab moves through nodes

#### Inspector

The inspector is a right-hand panel built from the forms the app already has:

- **State:** name (renaming updates all references), description, final, "make initial", live count with "view instances".
- **Transition:**
  - event: a combobox of the events already used
  - `from`: multi-select, including "any state"
  - `to`
  - order among its siblings
  - guard: the shared `ConditionEditor`, given a list of allowed sources (`event`, `attribute`, `instance`). If the component has no such prop yet, it is a small addition.
  - store rules: a table, sortable with the `@dnd-kit` packages the project already uses
- **Machine:** settings, and the attribute table (name, type, default).

#### Talking to the server

- **Lint.** 300 ms after each change, `POST /state-machines/lint` with the draft; a newer request aborts the older one.
  - **Single source of rules:** only the Go implementation exists, so the canvas and saving can never disagree.
  - **Display:** each issue names a state or a transition, and is shown as a ring on that node or edge and as a line in the lint panel.
  - **Navigation:** clicking a line in the panel selects the element.
- **Simulate.** A bottom drawer: choose a start state and attributes, then send events. Each step calls `POST /state-machines/simulate`. The path animates on the canvas: the current node is highlighted and the traversed edges are `animated`. Every candidate transition's guard result is listed.
- **Live counts.** React Query polls `{machine}/summary` every 5 s while the page is visible. A session machine first asks which session to show.
- **Save.**
  - `PUT` with the definition's `rev`.
  - Lint errors block saving.
  - If the change removes states that live instances are in, a confirmation lists them.
  - On a 409, the designer offers to reload or to overwrite, as the other editors do.
- **Read-only.** When the catalog is read-only, the canvas cannot be dragged, connected or selected for editing, and the inspector is disabled. A machine can still be viewed, simulated and inspected live.

#### Undo, redo and unsaved changes

- **History** keeps snapshots of the draft, at most 100. A draft is a few kilobytes, so snapshots are simpler than recording inverse commands.
  - Typing in a field makes one undo step per field visit, not per key.
  - A drag makes one undo step.
  - `zundo` (MIT, a zustand middleware) could do this. Our own small stack avoids a dependency and makes merging steps easy.
- **Leaving with unsaved changes.** The app uses `BrowserRouter`, not a data router, so React Router's `useBlocker` is not available. The designer uses a `beforeunload` handler plus a guard on its own back and close actions. Moving the app to a data router later would allow `useBlocker`.

#### Code layout

```
ui/src/components/StateMachines/
  model/        types.ts  commands.ts  history.ts  toFlow.ts  geometry.ts   pure, unit-tested   (SM6, SM7a)
  store.ts      Zustand designer store: draft, selection, history, baseRev                     (SM6)
  StateMachinesPanel.tsx   list on the spec page                                               (SM6)
  MachineTableEditor.tsx   form and table view                                                 (SM6)
  BindingsPanel.tsx        spec, operation and response bindings                               (SM6)
  designer/     DesignerPage.tsx  Canvas.tsx  StateNode.tsx  TransitionEdge.tsx  PseudoNodes.tsx
                Palette.tsx  Inspector/  LintPanel.tsx  SimulatorDrawer.tsx                    (SM7)
```

`DesignerPage` is loaded with `React.lazy`, and a `manualChunks` entry puts `@xyflow/react` in its own chunk, as the Vite config already does for Monaco. The rest of the UI does not grow.

#### Testing the designer

- **Unit tests** for everything in `model/`. The UI has no test runner yet, so SM6 adds **Vitest**. Cases:
  - `renameState` and `renameAttribute` rewrite every reference
  - `deleteStates` cleans up transitions and the initial state
  - `toFlow` produces one edge per source state, the start and any-state pseudo-nodes, and bends for parallel edges
  - history merges steps correctly
  - the geometry helpers
- **Playwright** smoke tests, driving React Flow with the mouse API:
  - drag a state from the palette
  - connect two states
  - set a guard, save, and reload with the same layout
  - undo and redo
  - lint flags an unreachable state
  - the simulator lights up the path
- **A visual check** in both light and dark themes before merging SM7a.


---

## Worked example: an order API

Spec `shop` has `POST /orders`, `POST /orders/{orderId}/pay`, `POST /orders/{orderId}/ship` and `GET /orders/{orderId}`. The `order` machine is defined as in section 1, with session visibility.

| Endpoint | Binding | Responses |
|---|---|---|
| `POST /orders` | on the **201 response**: event `create`, key `body.id`, attributes `amount ← body.amount` (transition `t0` stores it) | 201 echoes the order; 400 on a bad body sends no event. A second create for the same ID is `rejected: no_transition` by `t0`'s guard; to answer 409 for it, bind on the operation instead, and choose the response from `_status` |
| `POST /orders/{orderId}/pay` | on the **operation**: event `pay`, key `path.orderId`, `amount ← body.amount`, idempotency key `header.Idempotency-Key` | 409 if `state order._status eq rejected`; otherwise 200 `{"status": "{{.State.order.state}}"}` |
| `POST /orders/{orderId}/ship` | on the operation: event `ship`, key `path.orderId`, `carrier ← body.carrier` | 409 when rejected, 200 otherwise |
| `GET /orders/{orderId}` | on the operation: **query**, key `path.orderId` | 404 if `state order._status eq not_found`; otherwise 200 with state and attributes |

A test session then sees:
1. Create → 201.
2. Ship → 409, "order is created".
3. Pay → 200, paid.
4. The same pay with the same `Idempotency-Key` → 200, `duplicate`, no second payment.
5. Ship → 200.
6. GET → shipped, with the carrier.

A parallel test with another session ID sees none of it.

---

## Edge cases

| Case | Behaviour |
|---|---|
| The instance key source is missing from the request | `error: no_key`; nothing is created. The binding's trace says which source was empty. |
| A session machine, but the request has no session header | `error: no_session`. The binding editor warns when the spec's sessions are not set up. |
| Two requests send events to the same instance at once | Compare-and-set; the loser re-reads and re-applies (section 5), so both are serialised, never lost. |
| The same idempotency key with a different payload | `rejected: idempotency_conflict`. |
| An event for an instance in a final state | `rejected: final_state`, unless a transition from that final state exists. |
| The machine is disabled, or its spec is disabled | Bindings report `skipped`. The admin API still reads instances, but refuses events with 409. |
| The machine is edited while instances exist | Section 8: unknown states and type changes are handled at the next event, and the designer warns before saving. |
| The machine is deleted | Its bindings go in the same commit; its instances are deleted right after. |
| An operation is removed by re-import | Its bindings move with the operation's configuration, or stay on the orphan, as the re-import plan already handles. |
| The session expires or is ended | Its instances expire with it. |
| An archive is restored | Definitions come with the catalog restore. Global instances are replaced from `states/`, and session instances are left to expire. |
| Headless mode | Definitions are read-only, like all config. Instances still change: they are runtime data, as sessions and collections are. |
| The instance cap is reached | New instances are rejected with `limit_exceeded`, and existing ones keep working. |
| Clock skew between instances (Mongo) | `meta.now` and expiry use each server's clock, like the rest of go-virtual. Timed transitions (Phase 5) compare against the stored entry time, so skew only shifts them by the skew. |

---

## Testing

- **`internal/statemachine` (pure engine):** a table of machines × events covering:
  - transition order and guards, self-transitions, `*` sources, final states, unknown states
  - every store op, type conversion and `null`
  - limits, idempotency (repeat, conflict, eviction after 100 keys)
  - determinism: the same input always gives the same output
  - a fuzz test that `Apply` never panics and never stores an undeclared attribute or a wrong type
- **Lint:** every error and warning from section 12, with a machine that triggers only that one.
- **Backend contract suite** (`internal/store/statetest`), run against memory, file and Mongo (when `MONGO_URI` is set):
  - compare-and-set (create, update, conflict)
  - concurrent writers: N goroutines incrementing one counter must reach exactly N
  - list and count, session expiry, `DeleteScope`, `DeleteMachine`
- **Catalog:** validation and cascade tests for both kinds; `ReplaceSpec` moving bindings; re-import impact counting them.
- **Engine pipeline:**
  - spec, operation and response binding order and timing
  - conditions on `state`, `.State` in templates
  - `when` skips
  - two bindings on one instance in one request
  - session isolation between two session IDs
  - the trace entry
- **Admin API:** every route, including name lookup, the scope parameter rules, status codes and `If-Match` on instance `PUT`.
- **Archives:** a round trip with global instances, and that session instances are left out.
- **UI:**
  - Type checks and builds.
  - Playwright smoke tests: create a machine on the canvas (add states, connect them, set a guard), save, lint warnings, simulate.
  - Bind it, send requests, and see the trace and the live counts.

---

## Phases

### Phase 1: engine and storage
The definition and binding models, catalog kinds, rules, cascades and re-import moves; the pure engine; `StateBackend` with memory, file and Mongo, and its contract suite. Nothing is user-visible yet.

### Phase 2: runtime and admin API
- Pipeline steps ⑥.7 and ⑦.7, the `state` condition source, `.State` in templates, the trace entry, and metrics.
- The admin API for definitions, bindings, instances, lint and simulate.
- By the end of this phase, the feature is usable through the API.

### Phase 3: UI without the canvas
- The State machines panel on the spec page, with a form and table editor.
- Binding panels on the operation and response pages.
- The instance browser, and the trace section.
- By the end of this phase, the feature is fully usable from the UI.

### Phase 4: visual designer
The React Flow canvas with drag and drop, the inspector, auto layout, the live lint panel, the simulator, live counts, undo and redo, and import and export.

### Phase 5: extras
- Seeds and session copy-on-write.
- Archive and export of instances.
- The Starlark module.
- **Timed transitions:** `after: "30s"` on a transition, applied lazily when the instance is next read or sent an event, for "the job finishes 30 seconds later" without a scheduler.

## Pull request breakdown

| PR | Content |
|---|---|
| SM1 | Models, catalog kinds, rules, cascades, `ReplaceSpec` moves, the definition lint, and tests |
| SM2 | `internal/statemachine` pure engine (apply, simulate), with the fuzz test |
| SM3 | `StateBackend`: memory, file and Mongo, and the contract suite |
| SM4 | Pipeline integration, condition source, templates, trace and metrics |
| SM5 | Admin API (definitions, bindings, instances, lint, simulate) and docs |
| SM6 | UI: the designer store and model commands (section 13), the spec panel, the table editor, binding panels, the instance browser, the trace section; Vitest for the UI |
| SM7a | Designer: read-only canvas (`toFlow`, custom nodes and edges, auto layout, live counts) |
| SM7b | Designer: editing (palette, connect, reconnect, delete, drag, inspector, undo and redo) |
| SM7c | Designer: simulator, import and export, keyboard polish (the lint overlay came with SM7a) |
| SM7d | Playwright smoke tests for the designer, run in CI |
| SM8a | The `state_machine` Starlark module |
| SM8b | Timed transitions |
| SM8c | Archive and export of global instances |
| SM8d | Seeds and session copy-on-write |
| SM9 | Bindings as pipeline steps: run, listed, reordered and edited with scripts, validations and collections |

Each PR is stacked on the previous one, with the same workflow as the storage and re-import work. SM1–SM3 can be reviewed without any UI.

---

## Open questions

None at the moment. The answers to the earlier questions are in [Decisions taken](#decisions-taken).
