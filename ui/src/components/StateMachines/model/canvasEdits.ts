/**
 * What canvas gestures do to the draft: connecting two nodes, moving an
 * edge's end, deleting the selection. Pure, so the rules are tested apart
 * from React Flow.
 */
import * as cmd from './commands'
import type { Draft } from './commands'
import { ANY_ID, START_ID, parseEdgeId, stateOfNode } from './toFlow'

/** What a node stands for as a transition end: a state name, "*", or null for the start node. */
function endOf(nodeId: string): string | null {
    if (nodeId === ANY_ID) return cmd.ANY
    if (nodeId === START_ID) return null
    return stateOfNode(nodeId) || null
}

/** Edges may end only at states: never at the start or any-state nodes. */
export function isValidTarget(nodeId: string | null | undefined): boolean {
    return !!nodeId && nodeId !== START_ID && nodeId !== ANY_ID
}

export type ConnectResult =
    | { kind: 'transition'; draft: Draft; id: string; from: string }
    | { kind: 'initial'; draft: Draft }
    | null

/**
 * A connection from one node to another: from the start node it makes the
 * target initial; otherwise it adds a transition with a placeholder event.
 */
export function connect(d: Draft, sourceNodeId: string, targetNodeId: string): ConnectResult {
    if (!isValidTarget(targetNodeId)) return null
    const to = stateOfNode(targetNodeId)
    if (!d.states.some((s) => s.name === to)) return null
    if (sourceNodeId === START_ID) return { kind: 'initial', draft: cmd.setInitial(d, to) }
    const from = endOf(sourceNodeId)
    if (!from) return null
    const { draft, id } = cmd.addTransition(d, from, to)
    return { kind: 'transition', draft, id, from }
}

/**
 * A connection dropped on empty canvas: a new state there, connected from
 * the node the drag started at.
 */
export function connectToNewState(d: Draft, sourceNodeId: string, position: { x: number; y: number }): { draft: Draft; state: string; id?: string; from?: string } | null {
    if (sourceNodeId !== START_ID && !endOf(sourceNodeId)) return null
    const added = cmd.addState(d, { position })
    const r = connect(added.draft, sourceNodeId, `s:${added.name}`)
    if (!r) return null
    return r.kind === 'transition'
        ? { draft: r.draft, state: added.name, id: r.id, from: r.from }
        : { draft: r.draft, state: added.name }
}

/**
 * One end of an edge moved to another node. The start edge's end picks the
 * initial state; a transition edge moves its source (just this one, of a
 * transition with several) or its target.
 */
export function reconnectEdge(d: Draft, edgeId: string, source: string, target: string): Draft {
    if (!isValidTarget(target) || !d.states.some((s) => s.name === stateOfNode(target))) return d
    if (edgeId === START_ID) return cmd.setInitial(d, stateOfNode(target))
    const e = parseEdgeId(edgeId)
    if (!e) return d
    const t = d.transitions.find((x) => x.id === e.transitionId)
    if (!t) return d
    let next = d
    const newFrom = endOf(source)
    if (newFrom && newFrom !== e.from) next = cmd.reconnect(next, t.id, e.from, { from: newFrom })
    const newTo = stateOfNode(target)
    if (newTo !== t.to) next = cmd.reconnect(next, t.id, newFrom ?? e.from, { to: newTo })
    return next
}

export type Deletion = { draft: Draft; confirm?: string }

/**
 * Deleting what is selected: a state (with what that removes), or one edge
 * of a transition (the whole transition when it has a single source).
 * `confirm` is set when the user should be asked first.
 */
export function deleteSelection(
    d: Draft,
    sel: { kind: string; name?: string; id?: string; from?: string } | null,
    counts: Record<string, number> = {},
): Deletion | null {
    if (sel?.kind === 'state' && sel.name) {
        const name = sel.name
        const touching = d.transitions.filter((t) => t.to === name || t.from.includes(name))
        const live = counts[name] ?? 0
        const parts = [
            touching.length ? `${touching.length} transition${touching.length === 1 ? '' : 's'} use it and will change or go` : '',
            live ? `${live} live instance${live === 1 ? ' is' : 's are'} in it` : '',
            d.initialState === name ? 'it is the initial state' : '',
        ].filter(Boolean)
        return { draft: cmd.deleteStates(d, [name]), confirm: parts.length ? `Delete state ${name}? ${parts.join('; ')}.` : undefined }
    }
    if (sel?.kind === 'transition' && sel.id) {
        const t = d.transitions.find((x) => x.id === sel.id)
        if (!t) return null
        if (sel.from && t.from.length > 1 && t.from.includes(sel.from)) {
            return { draft: cmd.removeSource(d, t.id, sel.from) }
        }
        const extra = t.guard || t.store?.length ? ' with its guard and store rules' : ''
        return { draft: cmd.deleteTransitions(d, [t.id]), confirm: extra ? `Delete transition ${t.event} (${t.id})${extra}?` : undefined }
    }
    return null
}
