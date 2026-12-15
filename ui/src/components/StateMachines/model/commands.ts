/**
 * Pure commands on a state machine draft. Each takes a draft and returns a
 * new one (the input is never changed), keeping it consistent: renaming a
 * state rewrites every transition and the initial state, deleting one
 * removes the transitions that lead to it, and so on.
 *
 * The table editor and the canvas both edit the draft only through these,
 * so they share one undo history and one save path.
 */
import type {
    ConditionNode, MachineAttribute, MachineState, MachineTransition, NodeLayout, StateMachine, StoreRule,
} from '../../../types'

/** In a transition's `from`, every state that is not final; as an event, every event. */
export const ANY = '*'

export type Draft = StateMachine

/** A new, valid machine with one state. */
export function newMachine(specId: string, name: string, visibility: Draft['visibility'] = 'session'): Draft {
    return {
        id: '',
        specId,
        name,
        enabled: true,
        visibility,
        onMissingInstance: 'create',
        initialState: 'created',
        states: [{ name: 'created', layout: { x: 0, y: 0 } }],
        attributes: [],
        transitions: [],
    }
}

/** A copy for "Duplicate": no ID or rev, and a free name. */
export function duplicateMachine(m: Draft, taken: string[]): Draft {
    const copy = structuredClone(m)
    copy.id = ''
    delete copy.rev
    copy.name = freeName(`${m.name}-copy`, taken, '')
    return copy
}

/** `base` if free, else `base` + n for the smallest n ≥ 1 (or ≥ 2 with no separator). */
export function freeName(base: string, taken: Iterable<string>, sep = ''): string {
    const used = new Set(taken)
    if (!used.has(base)) return base
    for (let n = sep ? 1 : 2; ; n++) {
        const name = `${base}${sep}${n}`
        if (!used.has(name)) return name
    }
}

function nextStateName(d: Draft): string {
    const used = new Set(d.states.map((s) => s.name))
    for (let n = 1; ; n++) {
        if (!used.has(`state${n}`)) return `state${n}`
    }
}

function nextTransitionId(d: Draft): string {
    const used = new Set(d.transitions.map((t) => t.id))
    for (let n = 1; ; n++) {
        if (!used.has(`t${n}`)) return `t${n}`
    }
}

/** Makes a transition timed (taken after a delay, with no event), or an event transition again. */
export function setTimed(d: Draft, id: string, timed: boolean): Draft {
    return {
        ...d,
        transitions: d.transitions.map((t) => {
            if (t.id !== id || !!t.after === timed) return t
            if (timed) return { ...t, event: '', after: '30s' }
            const next: MachineTransition = { ...t, event: nextEventName(d) }
            delete next.after
            return next
        }),
    }
}

/** What takes a transition, for labels: "pay", "any event" or "after 30s". */
export function transitionTrigger(t: MachineTransition): string {
    if (t.after) return `after ${t.after}`
    return t.event === ANY ? 'any event' : t.event
}

function nextEventName(d: Draft): string {
    const used = new Set(d.transitions.map((t) => t.event))
    for (let n = 1; ; n++) {
        if (!used.has(`event${n}`)) return `event${n}`
    }
}

// ── Machine ──────────────────────────────────────────────────────────────────

export type MachinePatch = Partial<Pick<Draft, 'name' | 'description' | 'enabled' | 'visibility' | 'onMissingInstance'>>

export function updateMachine(d: Draft, patch: MachinePatch): Draft {
    return { ...d, ...patch }
}

// ── States ───────────────────────────────────────────────────────────────────

/** Adds a state with a free name (or `name`, if free). Returns the draft and the name used. */
export function addState(d: Draft, opts: { name?: string; position?: NodeLayout; final?: boolean } = {}): { draft: Draft; name: string } {
    const name = opts.name && !d.states.some((s) => s.name === opts.name) ? opts.name : nextStateName(d)
    const state: MachineState = { name }
    if (opts.final) state.final = true
    if (opts.position) state.layout = { ...opts.position }
    const draft = { ...d, states: [...d.states, state] }
    if (!draft.initialState) draft.initialState = name
    return { draft, name }
}

/**
 * Renames a state and every reference to it: transitions' `from` and `to`,
 * and the initial state. Refused (draft returned unchanged) when the new name
 * is empty or taken.
 */
export function renameState(d: Draft, from: string, to: string): Draft {
    to = to.trim()
    if (!to || from === to || d.states.some((s) => s.name === to) || !d.states.some((s) => s.name === from)) return d
    const swap = (n: string) => (n === from ? to : n)
    return {
        ...d,
        initialState: swap(d.initialState),
        states: d.states.map((s) => (s.name === from ? { ...s, name: to } : s)),
        transitions: d.transitions.map((t) => ({ ...t, from: t.from.map(swap), to: swap(t.to) })),
    }
}

export type StatePatch = Partial<Pick<MachineState, 'description' | 'final'>>

export function updateState(d: Draft, name: string, patch: StatePatch): Draft {
    return {
        ...d,
        states: d.states.map((s) => {
            if (s.name !== name) return s
            const next = { ...s, ...patch }
            if (!next.final) delete next.final
            if (!next.description) delete next.description
            return next
        }),
    }
}

export function setFinal(d: Draft, name: string, final: boolean): Draft {
    return updateState(d, name, { final })
}

export function setInitial(d: Draft, name: string): Draft {
    if (!d.states.some((s) => s.name === name)) return d
    return { ...d, initialState: name }
}

/**
 * Deletes states. Transitions into them are removed; they are taken out of
 * other transitions' `from`, and a transition left with no source is
 * removed. The initial state is cleared if it was deleted.
 */
export function deleteStates(d: Draft, names: string[]): Draft {
    const gone = new Set(names)
    const transitions: MachineTransition[] = []
    for (const t of d.transitions) {
        if (gone.has(t.to)) continue
        const from = t.from.filter((f) => !gone.has(f))
        if (from.length === 0) continue
        transitions.push(from.length === t.from.length ? t : { ...t, from })
    }
    return {
        ...d,
        initialState: gone.has(d.initialState) ? '' : d.initialState,
        states: d.states.filter((s) => !gone.has(s.name)),
        transitions,
    }
}

/** Sets the layout of the given states: one undo step for a whole drag. */
export function moveStates(d: Draft, positions: Record<string, NodeLayout>): Draft {
    return {
        ...d,
        states: d.states.map((s) => (positions[s.name] ? { ...s, layout: { x: positions[s.name].x, y: positions[s.name].y } } : s)),
    }
}

// ── Transitions ──────────────────────────────────────────────────────────────

/** Adds a transition from `from` to `to` with a placeholder event. Returns its ID. */
export function addTransition(d: Draft, from: string, to: string, event?: string): { draft: Draft; id: string } {
    const id = nextTransitionId(d)
    const t: MachineTransition = { id, event: event || nextEventName(d), from: [from], to }
    return { draft: { ...d, transitions: [...d.transitions, t] }, id }
}

export type TransitionPatch = Partial<Omit<MachineTransition, 'id'>>

export function updateTransition(d: Draft, id: string, patch: TransitionPatch): Draft {
    return {
        ...d,
        transitions: d.transitions.map((t) => {
            if (t.id !== id) return t
            const next: MachineTransition = { ...t, ...patch }
            if ('guard' in patch && !patch.guard) delete next.guard
            if ('store' in patch && (!patch.store || patch.store.length === 0)) delete next.store
            if ('description' in patch && !patch.description) delete next.description
            return next
        }),
    }
}

export function deleteTransitions(d: Draft, ids: string[]): Draft {
    const gone = new Set(ids)
    return { ...d, transitions: d.transitions.filter((t) => !gone.has(t.id)) }
}

/**
 * Puts transitions in the given order: the order decides which is tried
 * first. IDs not listed keep their place after the listed ones.
 */
export function reorderTransitions(d: Draft, ids: string[]): Draft {
    const byId = new Map(d.transitions.map((t) => [t.id, t]))
    const listed = ids.map((id) => byId.get(id)).filter((t): t is MachineTransition => !!t)
    const listedIds = new Set(listed.map((t) => t.id))
    return { ...d, transitions: [...listed, ...d.transitions.filter((t) => !listedIds.has(t.id))] }
}

/** Moves one transition up (-1) or down (+1) in the order. */
export function moveTransition(d: Draft, id: string, by: -1 | 1): Draft {
    const i = d.transitions.findIndex((t) => t.id === id)
    const j = i + by
    if (i < 0 || j < 0 || j >= d.transitions.length) return d
    const transitions = [...d.transitions]
    ;[transitions[i], transitions[j]] = [transitions[j], transitions[i]]
    return { ...d, transitions }
}

/**
 * Moves one end of one edge. An edge is one source of a transition:
 * `oldFrom` says which. Moving the source replaces `oldFrom` in `from`
 * (dropping it if the new source is already listed); moving the target
 * changes `to` for the whole transition.
 */
export function reconnect(d: Draft, id: string, oldFrom: string, change: { from?: string; to?: string }): Draft {
    return {
        ...d,
        transitions: d.transitions.map((t) => {
            if (t.id !== id) return t
            let { from, to } = t
            if (change.from !== undefined && change.from !== oldFrom) {
                from = from.includes(change.from)
                    ? from.filter((f) => f !== oldFrom)
                    : from.map((f) => (f === oldFrom ? change.from! : f))
                if (change.from === ANY) from = [ANY]
            }
            if (change.to !== undefined) to = change.to
            return { ...t, from, to }
        }),
    }
}

/** Removes one source state of a transition, deleting the transition if none is left. */
export function removeSource(d: Draft, id: string, from: string): Draft {
    const transitions: MachineTransition[] = []
    for (const t of d.transitions) {
        if (t.id !== id) {
            transitions.push(t)
            continue
        }
        const rest = t.from.filter((f) => f !== from)
        if (rest.length > 0) transitions.push({ ...t, from: rest })
    }
    return { ...d, transitions }
}

// ── Attributes ───────────────────────────────────────────────────────────────

export function addAttribute(d: Draft, attr?: Partial<MachineAttribute>): { draft: Draft; name: string } {
    const name = freeName(attr?.name || 'attribute', d.attributes.map((a) => a.name), '')
    const a: MachineAttribute = { name, type: attr?.type ?? 'string' }
    if (attr?.default !== undefined) a.default = attr.default
    return { draft: { ...d, attributes: [...d.attributes, a] }, name }
}

export function updateAttribute(d: Draft, name: string, patch: Partial<Omit<MachineAttribute, 'name'>>): Draft {
    return {
        ...d,
        attributes: d.attributes.map((a) => {
            if (a.name !== name) return a
            const next = { ...a, ...patch }
            if (next.default === undefined || next.default === '') delete next.default
            return next
        }),
    }
}

function renameInGuard(node: ConditionNode | undefined, from: string, to: string): ConditionNode | undefined {
    if (!node) return node
    const out: ConditionNode = { ...node }
    if (node.condition && node.condition.source === 'attribute') {
        const key = node.condition.key
        if (key === from || key.startsWith(`${from}.`)) {
            out.condition = { ...node.condition, key: to + key.slice(from.length) }
        }
    }
    if (node.children) out.children = node.children.map((c) => renameInGuard(c, from, to)!)
    return out
}

function renameInStore(rules: StoreRule[] | undefined, from: string, to: string): StoreRule[] | undefined {
    if (!rules) return rules
    return rules.map((r) => {
        let next = r
        if (r.attribute === from) next = { ...next, attribute: to }
        if (r.from === 'attribute' && r.key === from) next = { ...next, key: to }
        return next
    })
}

/**
 * Renames an attribute and every reference: store rules that write or copy
 * it, and guards that read it (source `attribute`). Refused when the new
 * name is empty or taken.
 */
export function renameAttribute(d: Draft, from: string, to: string): Draft {
    to = to.trim()
    if (!to || from === to || d.attributes.some((a) => a.name === to) || !d.attributes.some((a) => a.name === from)) return d
    return {
        ...d,
        attributes: d.attributes.map((a) => (a.name === from ? { ...a, name: to } : a)),
        transitions: d.transitions.map((t) => {
            const next: MachineTransition = { ...t }
            const guard = renameInGuard(t.guard, from, to)
            if (guard) next.guard = guard
            const store = renameInStore(t.store, from, to)
            if (store) next.store = store
            return next
        }),
    }
}

/** Deletes attributes and the store rules that write them. Guards that read them are left for lint to flag. */
export function deleteAttributes(d: Draft, names: string[]): Draft {
    const gone = new Set(names)
    return {
        ...d,
        attributes: d.attributes.filter((a) => !gone.has(a.name)),
        transitions: d.transitions.map((t) => {
            if (!t.store) return t
            const store = t.store.filter((r) => !gone.has(r.attribute))
            if (store.length === t.store.length) return t
            const next: MachineTransition = { ...t, store }
            if (store.length === 0) delete next.store
            return next
        }),
    }
}

// ── Reading ──────────────────────────────────────────────────────────────────

/** The event names the draft uses, without "*", sorted. */
export function eventNames(d: Draft): string[] {
    return [...new Set(d.transitions.map((t) => t.event).filter((e) => e && e !== ANY))].sort()
}

/** States that live instances are in and that the draft no longer has. */
export function removedLiveStates(saved: Draft, draft: Draft, counts: Record<string, number>): { state: string; count: number }[] {
    const kept = new Set(draft.states.map((s) => s.name))
    return saved.states
        .filter((s) => !kept.has(s.name) && (counts[s.name] ?? 0) > 0)
        .map((s) => ({ state: s.name, count: counts[s.name] }))
}

/** A short text form of a guard, for labels: `amount > 0 and paid`. */
export function guardSummary(node: ConditionNode | undefined): string {
    if (!node) return ''
    if (node.condition) {
        const c = node.condition
        const op: Record<string, string> = { eq: '=', gt: '>', lt: '<', gte: '≥', lte: '≤', contains: '∋', exists: 'exists', regex: '~' }
        const sym = op[c.operator] ?? c.operator
        const key = c.source === 'event' ? c.key : `${c.source}.${c.key}`
        const text = c.operator === 'exists' ? `${key} exists` : `${key} ${sym} ${c.value}`
        return c.negate ? `not (${text})` : text
    }
    const parts = (node.children ?? []).map((ch) => {
        const s = guardSummary(ch)
        return ch.children && ch.children.length > 1 ? `(${s})` : s
    })
    if (node.operator === 'NOT') return `not ${parts[0] ?? ''}`
    return parts.join(node.operator === 'OR' ? ' or ' : ' and ')
}
