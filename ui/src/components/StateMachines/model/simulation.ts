/**
 * The simulator's pure side: the request it sends, and the path a run takes
 * on the diagram. The server keeps nothing between runs, so the simulator
 * keeps the start and the list of events and replays all of them after every
 * change: stepping back, idempotency keys and edits to the draft then need no
 * special handling.
 */
import type { SimulateInput, SimulateRequest, SimulateStep, StateMachine } from '../../../types'
import { ANY } from './commands'
import { START_ID, edgeId } from './toFlow'

/** Where a run starts: a new instance, or one already in `state`. */
export interface SimStart {
    /** Empty: no instance yet, as for a request with a key never seen. */
    state: string
    /** Attribute values the instance starts with, as typed (converted by the server). */
    attributes: Record<string, unknown>
}

export const NEW_INSTANCE: SimStart = { state: '', attributes: {} }

/** The most events one run may send (the server's limit). */
export const MAX_SIM_EVENTS = 200

export function simulateRequest(d: StateMachine, start: SimStart, events: SimulateInput[]): SimulateRequest {
    const req: SimulateRequest = { machine: d, events }
    if (start.state) req.start = { state: start.state, attributes: start.attributes }
    return req
}

/** A start that still fits the draft: one whose state was deleted or renamed starts a new instance. */
export function fitStart(d: StateMachine, start: SimStart): SimStart {
    if (start.state && !d.states.some((s) => s.name === start.state)) return NEW_INSTANCE
    const names = new Set(d.attributes.map((a) => a.name))
    const attrs = Object.fromEntries(Object.entries(start.attributes).filter(([k]) => names.has(k)))
    return Object.keys(attrs).length === Object.keys(start.attributes).length ? start : { ...start, attributes: attrs }
}

/** The edge of the diagram a transition took from a state: the specific source first, then `*`. */
function edgeFor(d: StateMachine, transition: string, from: string): string | null {
    const t = d.transitions.find((x) => x.id === transition)
    if (!t) return null
    if (t.from.includes(from)) return edgeId(t.id, from)
    if (t.from.includes(ANY)) return edgeId(t.id, ANY)
    return null
}

/** The edges a step took: timed transitions first, then the event's. */
function stepEdges(d: StateMachine, step: SimulateStep): string[] {
    const out: string[] = []
    for (const t of step.timed ?? []) {
        const e = edgeFor(d, t.transition, t.from)
        if (e) out.push(e)
    }
    const r = step.result
    if (!step.wait && r._status === 'applied' && r.transition) {
        const e = edgeFor(d, r.transition, r.previousState)
        if (e) out.push(e)
    }
    return out
}

/** Whether a simulated input is a wait rather than an event. */
export function isWait(e: SimulateInput): e is { wait: string } {
    return 'wait' in e
}

/**
 * The state the run is in after step `upTo` (all steps when omitted; -1 for
 * before the first) and the edges taken to get there, for the diagram.
 */
export function simPath(
    d: StateMachine, start: SimStart, steps: SimulateStep[], upTo = steps.length - 1,
): { state?: string; edges: string[] } {
    const edges: string[] = []
    let state: string | undefined = start.state || undefined
    for (let i = 0; i <= upTo && i < steps.length; i++) {
        const s = steps[i]
        if (s.result._status === 'applied' && s.result.created) edges.push(START_ID)
        edges.push(...stepEdges(d, s))
        state = s.instance?.state ?? state
    }
    return { state, edges: Array.from(new Set(edges)) }
}

/** Events that could be sent from `state`: those of transitions leaving it or any state, in order. */
export function eventsFrom(d: StateMachine, state: string | undefined): string[] {
    const from = state || d.initialState
    const out: string[] = []
    for (const t of d.transitions) {
        if (t.event === ANY || t.after) continue
        if (t.from.includes(from) || t.from.includes(ANY)) out.push(t.event)
    }
    return Array.from(new Set(out))
}

/** The delays of timed transitions leaving `state` (none without an instance), shortest first. */
export function timersFrom(d: StateMachine, state: string | undefined): string[] {
    if (!state) return []
    const out = d.transitions
        .filter((t) => t.after && (t.from.includes(state) || (t.from.includes(ANY) && !d.states.find((s) => s.name === state)?.final)))
        .map((t) => t.after as string)
    return Array.from(new Set(out)).sort((a, b) => durationMs(a) - durationMs(b))
}

/** A Go-style duration ("1h30m", "45s", "250ms") in milliseconds; NaN when it does not parse. */
export function durationMs(text: string): number {
    const re = /(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g
    const unit: Record<string, number> = { ns: 1e-6, us: 1e-3, 'µs': 1e-3, ms: 1, s: 1000, m: 60_000, h: 3_600_000 }
    let total = 0
    let used = 0
    for (const m of text.matchAll(re)) {
        total += Number(m[1]) * unit[m[2]]
        used += m[0].length
    }
    return used > 0 && used === text.length ? total : NaN
}
