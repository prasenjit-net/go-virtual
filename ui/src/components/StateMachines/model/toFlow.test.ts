import { describe, expect, it } from 'vitest'
import type { StateMachine } from '../../../types'
import { ANY } from './commands'
import { bentEdge, boundaryPoint, parallelOffset, selfLoop } from './geometry'
import { autoLayout } from './layout'
import {
    ANY_ID, START_ID, edgeId, fallbackLayout, parseEdgeId, stateNodeId, stateOfNode, toFlow, type FlowEdge, type StateFlowNode,
} from './toFlow'

function machine(): StateMachine {
    return {
        id: 'm', specId: 's', name: 'order', enabled: true, visibility: 'session', onMissingInstance: 'create',
        initialState: 'created',
        states: [
            { name: 'created', layout: { x: 0, y: 0 } },
            { name: 'paid', layout: { x: 300, y: 0 } },
            { name: 'cancelled', final: true, layout: { x: 300, y: 200 } },
        ],
        attributes: [],
        transitions: [
            { id: 't1', event: 'pay', from: ['created'], to: 'paid', guard: { condition: { source: 'event', key: 'amount', operator: 'gt', value: '0' } } },
            { id: 't2', event: 'pay', from: ['created'], to: 'cancelled' },
            { id: 't3', event: 'refund', from: ['paid'], to: 'created' },
            { id: 't4', event: 'cancel', from: ['created', 'paid'], to: 'cancelled' },
            { id: 't5', event: 'touch', from: ['paid'], to: 'paid' },
            { id: 't6', event: 'note', from: ['paid'], to: 'paid' },
        ],
    }
}

const edge = (edges: FlowEdge[], id: string) => edges.find((e) => e.id === id)!

describe('toFlow', () => {
    it('makes one node per state plus the start node', () => {
        const { nodes } = toFlow(machine())
        expect(nodes.map((n) => n.id)).toEqual([stateNodeId('created'), stateNodeId('paid'), stateNodeId('cancelled'), START_ID])
        const created = nodes[0] as StateFlowNode
        expect(created.data.initial).toBe(true)
        expect((nodes[2] as StateFlowNode).data.final).toBe(true)
    })

    it('makes one edge per source state', () => {
        const { edges } = toFlow(machine())
        expect(edges.filter((e) => e.data?.transitionId === 't4').map((e) => e.id)).toEqual(['t4@created', 't4@paid'])
        expect(edge(edges, START_ID).target).toBe(stateNodeId('created'))
    })

    it('adds the any-state node for from ["*"]', () => {
        const m = machine()
        m.transitions.push({ id: 't7', event: 'reset', from: [ANY], to: 'created' })
        const { nodes, edges } = toFlow(m)
        expect(nodes.some((n) => n.id === ANY_ID)).toBe(true)
        expect(edge(edges, 't7@*').source).toBe(ANY_ID)
        expect(edge(edges, 't7@*').data?.label).toBe('reset')
    })

    it('numbers transitions tried in order and shows guards', () => {
        const { edges } = toFlow(machine())
        expect(edge(edges, 't1@created').data?.label).toBe('1. pay [amount > 0]')
        expect(edge(edges, 't2@created').data?.label).toBe('2. pay')
        expect(edge(edges, 't3@paid').data?.label).toBe('refund')
    })

    it('bends parallel edges to opposite sides', () => {
        const { edges } = toFlow(machine())
        // created → paid (t1) and paid → created (t3) share a pair.
        const a = edge(edges, 't1@created').data!.offset
        const b = edge(edges, 't3@paid').data!.offset
        expect(a).not.toBe(0)
        // Opposite directions with offsets of the same sign bend to opposite sides.
        expect(Math.sign(a)).toBe(Math.sign(b))
        expect(edge(edges, 't2@created').data!.offset).not.toBe(0)
    })

    it('stacks self-loops', () => {
        const { edges } = toFlow(machine())
        expect(edge(edges, 't5@paid').data).toMatchObject({ self: true, loopIndex: 0, offset: 0 })
        expect(edge(edges, 't6@paid').data).toMatchObject({ self: true, loopIndex: 1 })
    })

    it('applies overlays', () => {
        const { nodes, edges } = toFlow(machine(), {
            counts: { paid: 3 },
            problems: [
                { severity: 'warning', code: 'dead_end', message: 'x', state: 'paid' },
                { severity: 'error', code: 'unknown_state', message: 'y', transition: 't4' },
            ],
            selection: { kind: 'transition', id: 't4' },
            active: { state: 'paid', edges: ['t1@created'] },
        })
        const paid = nodes[1] as StateFlowNode
        expect(paid.data).toMatchObject({ count: 3, lint: 'warning', active: true })
        expect((nodes[0] as StateFlowNode).data.count).toBe(0)
        expect(edge(edges, 't4@paid').data).toMatchObject({ lint: 'error', highlighted: true })
        expect(edge(edges, 't4@created').selected).toBe(true)
        expect(edge(edges, 't1@created').animated).toBe(true)
    })

    it('skips edges to states that do not exist', () => {
        const m = machine()
        m.transitions.push({ id: 't9', event: 'x', from: ['ghost'], to: 'paid' })
        expect(toFlow(m).edges.some((e) => e.id === 't9@ghost')).toBe(false)
    })

    it('places states without a layout by distance from the initial state', () => {
        const m = machine()
        m.states = m.states.map((s) => ({ name: s.name, final: s.final }))
        m.states.push({ name: 'orphan' })
        const p = fallbackLayout(m)
        expect(p.created.x).toBe(0)
        expect(p.paid.x).toBeGreaterThan(0)
        expect(p.cancelled.x).toBe(p.paid.x)
        expect(p.orphan.x).toBeGreaterThan(p.paid.x)
        expect(p.cancelled.y).not.toBe(p.paid.y)
    })

    it('round-trips IDs', () => {
        expect(parseEdgeId(edgeId('t1', 'a@b'))).toEqual({ transitionId: 't1', from: 'a@b' })
        expect(parseEdgeId(START_ID)).toBeNull()
        expect(stateOfNode(stateNodeId('paid'))).toBe('paid')
        expect(stateOfNode(START_ID)).toBe('')
    })
})

describe('geometry', () => {
    const r = { x: 0, y: 0, width: 100, height: 40 }

    it('finds where a line leaves a rectangle', () => {
        expect(boundaryPoint(r, { x: 500, y: 20 })).toEqual({ x: 100, y: 20 })
        expect(boundaryPoint(r, { x: 50, y: -100 })).toEqual({ x: 50, y: 0 })
        expect(boundaryPoint(r, { x: 50, y: 20 })).toEqual({ x: 50, y: 20 })
    })

    it('centres parallel offsets', () => {
        expect(parallelOffset(0, 1)).toBe(0)
        expect([parallelOffset(0, 2), parallelOffset(1, 2)]).toEqual([-18, 18])
        expect([parallelOffset(0, 3), parallelOffset(1, 3), parallelOffset(2, 3)]).toEqual([-36, 0, 36])
    })

    it('draws straight and bent edges', () => {
        const b = { x: 300, y: 0, width: 100, height: 40 }
        const straight = bentEdge(r, b, 0)
        expect(straight.path).toBe('M 100,20 L 300,20')
        expect([straight.labelX, straight.labelY]).toEqual([200, 20])
        const bent = bentEdge(r, b, 20)
        expect(bent.path.startsWith('M ')).toBe(true)
        expect(bent.path).toContain(' Q ')
        // Right of the direction left → right is down on screen.
        expect(bent.labelY).toBeGreaterThan(20)
        expect(bent.labelX).toBeCloseTo(200, 0)
    })

    it('loops above the node, taller each time', () => {
        const a = selfLoop(r, 0)
        const b = selfLoop(r, 1)
        expect(a.labelX).toBe(50)
        expect(a.labelY).toBeLessThan(0)
        expect(b.labelY).toBeLessThan(a.labelY)
    })
})

describe('autoLayout', () => {
    it('lays states out left to right on the grid', () => {
        const p = autoLayout(machine())
        expect(p.created.x).toBeLessThan(p.paid.x)
        for (const v of Object.values(p)) {
            expect(v.x % 16).toBe(0)
            expect(v.y % 16).toBe(0)
        }
    })
})
