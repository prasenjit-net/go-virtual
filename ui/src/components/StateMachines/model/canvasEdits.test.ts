import { describe, expect, it } from 'vitest'
import type { StateMachine } from '../../../types'
import { ANY } from './commands'
import { connect, connectToNewState, deleteSelection, isValidTarget, reconnectEdge } from './canvasEdits'
import { ANY_ID, START_ID, stateNodeId as n } from './toFlow'

function m(): StateMachine {
    return {
        id: 'm', specId: 's', name: 'order', enabled: true, visibility: 'session', onMissingInstance: 'create',
        initialState: 'a',
        states: [{ name: 'a' }, { name: 'b' }, { name: 'c' }],
        attributes: [],
        transitions: [
            { id: 't1', event: 'go', from: ['a'], to: 'b' },
            { id: 't2', event: 'stop', from: ['a', 'b'], to: 'c', guard: { condition: { source: 'event', key: 'x', operator: 'exists', value: '' } } },
        ],
    }
}

describe('connect', () => {
    it('adds a transition between states', () => {
        const r = connect(m(), n('b'), n('a'))!
        expect(r.kind).toBe('transition')
        if (r.kind !== 'transition') return
        expect(r.id).toBe('t3')
        expect(r.draft.transitions[2]).toMatchObject({ from: ['b'], to: 'a', event: 'event1' })
    })

    it('connects from any state', () => {
        const r = connect(m(), ANY_ID, n('c'))!
        expect(r.kind === 'transition' && r.draft.transitions[2].from).toEqual([ANY])
    })

    it('makes the target initial from the start node', () => {
        const r = connect(m(), START_ID, n('c'))!
        expect(r.kind).toBe('initial')
        expect(r.draft.initialState).toBe('c')
    })

    it('refuses edges into pseudo-nodes or unknown states', () => {
        expect(connect(m(), n('a'), START_ID)).toBeNull()
        expect(connect(m(), n('a'), ANY_ID)).toBeNull()
        expect(connect(m(), n('a'), n('ghost'))).toBeNull()
        expect(isValidTarget(n('a'))).toBe(true)
        expect(isValidTarget(null)).toBe(false)
    })

    it('drops onto empty canvas as a new connected state', () => {
        const r = connectToNewState(m(), n('c'), { x: 10, y: 20 })!
        expect(r.state).toBe('state1')
        expect(r.draft.states[r.draft.states.length - 1]).toEqual({ name: 'state1', layout: { x: 10, y: 20 } })
        expect(r.draft.transitions[r.draft.transitions.length - 1]).toMatchObject({ from: ['c'], to: 'state1' })
    })
})

describe('reconnectEdge', () => {
    it('moves one source of a shared transition', () => {
        const d = reconnectEdge(m(), 't2@b', n('c'), n('c'))
        expect(d.transitions[1].from).toEqual(['a', 'c'])
        expect(d.transitions[1].to).toBe('c')
    })

    it('moves the target of the whole transition', () => {
        const d = reconnectEdge(m(), 't2@b', n('b'), n('a'))
        expect(d.transitions[1]).toMatchObject({ from: ['a', 'b'], to: 'a' })
    })

    it('moves the start edge to pick the initial state', () => {
        expect(reconnectEdge(m(), START_ID, START_ID, n('b')).initialState).toBe('b')
    })

    it('ignores drops on pseudo-nodes', () => {
        const d = m()
        expect(reconnectEdge(d, 't1@a', n('a'), START_ID)).toBe(d)
    })
})

describe('deleteSelection', () => {
    it('deletes one edge of a shared transition without asking', () => {
        const r = deleteSelection(m(), { kind: 'transition', id: 't2', from: 'b' })!
        expect(r.confirm).toBeUndefined()
        expect(r.draft.transitions[1].from).toEqual(['a'])
    })

    it('asks before deleting a guarded transition', () => {
        const r = deleteSelection(m(), { kind: 'transition', id: 't2', from: 'a' }, {})!
        // t2 has two sources: only this edge goes.
        expect(r.draft.transitions[1].from).toEqual(['b'])
        const whole = deleteSelection(m(), { kind: 'transition', id: 't2' })!
        expect(whole.confirm).toContain('guard')
        expect(whole.draft.transitions.map((t) => t.id)).toEqual(['t1'])
    })

    it('asks before deleting a state in use', () => {
        const r = deleteSelection(m(), { kind: 'state', name: 'b' }, { b: 2 })!
        expect(r.confirm).toContain('2 transitions')
        expect(r.confirm).toContain('2 live instances')
        expect(r.draft.states.map((s) => s.name)).toEqual(['a', 'c'])
        const lone = { ...m(), transitions: [] }
        expect(deleteSelection(lone, { kind: 'state', name: 'c' })!.confirm).toBeUndefined()
    })

    it('does nothing without a selection', () => {
        expect(deleteSelection(m(), null)).toBeNull()
        expect(deleteSelection(m(), { kind: 'machine' })).toBeNull()
    })
})
