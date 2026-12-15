/**
 * From the draft to the canvas: nodes and edges for React Flow, always
 * derived, never edited directly. Canvas events become commands on the draft.
 *
 * - A state is a "state" node; the initial state gets an edge from a "start"
 *   pseudo-node, and `from: ["*"]` an edge from one "any" pseudo-node.
 * - A transition with several sources is one edge per source, `t1@paid`.
 * - Parallel edges between two states bend apart; self-transitions loop.
 */
import type { Edge, Node } from '@xyflow/react'
import type { LintProblem, NodeLayout } from '../../../types'
import { ANY, guardSummary, transitionTrigger, type Draft } from './commands'
import { parallelOffset } from './geometry'

export const START_ID = '__start'
export const ANY_ID = '__any'
export const NODE_WIDTH = 150
export const NODE_HEIGHT = 48
export const GRID = 16

export function stateNodeId(name: string) {
    return `s:${name}`
}

/** The state a node ID names, or '' for a pseudo-node. */
export function stateOfNode(id: string): string {
    return id.startsWith('s:') ? id.slice(2) : ''
}

export function edgeId(transitionId: string, from: string) {
    return `${transitionId}@${from}`
}

/** The transition and source state an edge ID names; null for the start edge. */
export function parseEdgeId(id: string): { transitionId: string; from: string } | null {
    if (id === START_ID) return null
    const at = id.indexOf('@')
    if (at < 0) return null
    return { transitionId: id.slice(0, at), from: id.slice(at + 1) }
}

export type Lint = 'error' | 'warning' | undefined

export type StateNodeData = {
    name: string
    description?: string
    final: boolean
    initial: boolean
    count?: number
    lint: Lint
    messages: string[]
    /** Lit up by the simulator. */
    active: boolean
}

export type TransitionEdgeData = {
    kind: 'transition' | 'start'
    transitionId: string
    from: string
    label: string
    guard: string
    /** Sideways bend; see geometry.parallelOffset. */
    offset: number
    /** For a self-transition: which loop on its node. */
    loopIndex: number
    self: boolean
    lint: Lint
    /** Another edge of the same transition is selected. */
    highlighted: boolean
    /** Taken after a delay rather than by an event: drawn dashed. */
    timed?: boolean
}

export type StateFlowNode = Node<StateNodeData, 'state'>
export type PseudoFlowNode = Node<Record<string, never>, 'start' | 'any'>
export type FlowNode = StateFlowNode | PseudoFlowNode
export type FlowEdge = Edge<TransitionEdgeData, 'transition'>

export interface Overlays {
    counts?: Record<string, number>
    problems?: LintProblem[]
    selection?: { kind: string; name?: string; id?: string; from?: string } | null
    /** The simulator's current state and the edges it took. */
    active?: { state?: string; edges?: string[] }
}

function lintOf(problems: LintProblem[], match: (p: LintProblem) => boolean): { lint: Lint; messages: string[] } {
    const mine = problems.filter(match)
    return {
        lint: mine.some((p) => p.severity === 'error') ? 'error' : mine.length ? 'warning' : undefined,
        messages: mine.map((p) => p.message),
    }
}

/**
 * Positions for states without a saved layout: columns by distance from the
 * initial state (unreachable states in a last column), rows in list order.
 */
export function fallbackLayout(d: Draft): Record<string, NodeLayout> {
    const depth = new Map<string, number>()
    const next = new Map<string, string[]>()
    const nonFinal = d.states.filter((s) => !s.final).map((s) => s.name)
    for (const t of d.transitions) {
        const sources = t.from.includes(ANY) ? nonFinal : t.from
        for (const f of sources) next.set(f, [...(next.get(f) ?? []), t.to])
    }
    if (d.states.some((s) => s.name === d.initialState)) {
        depth.set(d.initialState, 0)
        const queue = [d.initialState]
        while (queue.length) {
            const s = queue.shift()!
            for (const n of next.get(s) ?? []) {
                if (!depth.has(n) && d.states.some((x) => x.name === n)) {
                    depth.set(n, depth.get(s)! + 1)
                    queue.push(n)
                }
            }
        }
    }
    const maxDepth = Math.max(-1, ...depth.values())
    const rows = new Map<number, number>()
    const out: Record<string, NodeLayout> = {}
    for (const s of d.states) {
        const col = depth.get(s.name) ?? maxDepth + 1
        const row = rows.get(col) ?? 0
        rows.set(col, row + 1)
        out[s.name] = { x: col * (NODE_WIDTH + 160), y: row * (NODE_HEIGHT + 112) }
    }
    return out
}

export function toFlow(d: Draft, overlays: Overlays = {}): { nodes: FlowNode[]; edges: FlowEdge[] } {
    const problems = overlays.problems ?? []
    const sel = overlays.selection
    const activeEdges = new Set(overlays.active?.edges ?? [])
    const fallback = d.states.some((s) => !s.layout) ? fallbackLayout(d) : {}
    const pos = (name: string): NodeLayout => d.states.find((s) => s.name === name)?.layout ?? fallback[name] ?? { x: 0, y: 0 }

    const nodes: FlowNode[] = d.states.map((s) => {
        const { lint, messages } = lintOf(problems, (p) => p.state === s.name && !p.transition)
        return {
            id: stateNodeId(s.name),
            type: 'state',
            position: { ...pos(s.name) },
            selected: sel?.kind === 'state' && sel.name === s.name,
            data: {
                name: s.name,
                description: s.description,
                final: !!s.final,
                initial: d.initialState === s.name,
                count: overlays.counts ? overlays.counts[s.name] ?? 0 : undefined,
                lint,
                messages,
                active: overlays.active?.state === s.name,
            },
        }
    })

    const edges: FlowEdge[] = []
    const known = new Set(d.states.map((s) => s.name))

    if (known.has(d.initialState)) {
        const p = pos(d.initialState)
        nodes.push({ id: START_ID, type: 'start', position: { x: p.x - 72, y: p.y + NODE_HEIGHT / 2 - 8 }, data: {}, deletable: false, draggable: false })
        edges.push({
            id: START_ID, type: 'transition', source: START_ID, target: stateNodeId(d.initialState), deletable: false,
            animated: activeEdges.has(START_ID),
            data: { kind: 'start', transitionId: '', from: '', label: '', guard: '', offset: 0, loopIndex: 0, self: false, lint: undefined, highlighted: false },
        })
    }

    if (d.transitions.some((t) => t.from.includes(ANY))) {
        const all = d.states.map((s) => pos(s.name))
        const minX = Math.min(0, ...all.map((p) => p.x))
        const minY = Math.min(0, ...all.map((p) => p.y))
        nodes.push({ id: ANY_ID, type: 'any', position: { x: minX - 40, y: minY - 112 }, data: {}, deletable: false, draggable: false })
    }

    // Order labels: transitions from one source on one event are tried in order.
    const sameEvent = new Map<string, string[]>()
    for (const t of d.transitions) {
        // Timed transitions are taken by delay, not in order.
        if (t.after) continue
        for (const f of t.from) {
            const k = `${f}|${t.event}`
            sameEvent.set(k, [...(sameEvent.get(k) ?? []), t.id])
        }
    }

    type Pending = { e: FlowEdge; group: string; sign: number }
    const pending: Pending[] = []
    const loops = new Map<string, number>()
    for (const t of d.transitions) {
        const guard = guardSummary(t.guard)
        const { lint } = lintOf(problems, (p) => p.transition === t.id)
        const highlighted = sel?.kind === 'transition' && sel.id === t.id
        for (const f of t.from) {
            const source = f === ANY ? ANY_ID : stateNodeId(f)
            const target = stateNodeId(t.to)
            if ((f !== ANY && !known.has(f)) || !known.has(t.to)) continue
            const siblings = t.after ? [] : sameEvent.get(`${f}|${t.event}`) ?? []
            const order = siblings.length > 1 ? `${siblings.indexOf(t.id) + 1}. ` : ''
            const event = transitionTrigger(t)
            const self = source === target
            const loopIndex = self ? loops.get(source) ?? 0 : 0
            if (self) loops.set(source, loopIndex + 1)
            const id = edgeId(t.id, f)
            const e: FlowEdge = {
                id, type: 'transition', source, target,
                selected: highlighted && (!sel?.from || sel.from === f),
                animated: activeEdges.has(id),
                data: {
                    kind: 'transition', transitionId: t.id, from: f,
                    label: `${order}${event}${guard ? ` [${guard.length > 40 ? `${guard.slice(0, 39)}…` : guard}]` : ''}`,
                    guard, offset: 0, loopIndex, self, lint, highlighted, timed: !!t.after,
                },
            }
            const [a, b] = [source, target].sort()
            pending.push({ e, group: self ? `self|${source}|${loopIndex}` : `${a}|${b}`, sign: source === a ? 1 : -1 })
        }
    }
    const groups = new Map<string, Pending[]>()
    for (const p of pending) groups.set(p.group, [...(groups.get(p.group) ?? []), p])
    for (const members of groups.values()) {
        members.forEach((p, i) => {
            const raw = parallelOffset(i, members.length)
            // Measured against the pair's own direction, so a → b and b → a
            // bend to opposite sides.
            p.e.data!.offset = p.sign * raw
        })
    }
    edges.push(...pending.map((p) => p.e))
    return { nodes, edges }
}

/** Snaps a position to the canvas grid. */
export function snap(p: NodeLayout): NodeLayout {
    return { x: Math.round(p.x / GRID) * GRID, y: Math.round(p.y / GRID) * GRID }
}
