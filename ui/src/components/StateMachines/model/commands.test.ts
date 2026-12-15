import { describe, expect, it } from 'vitest'
import type { StateMachine } from '../../../types'
import {
    ANY, addAttribute, addState, addTransition, deleteAttributes, deleteStates, duplicateMachine, eventNames,
    freeName, guardSummary, moveStates, moveTransition, newMachine, reconnect, removeSource, removedLiveStates,
    renameAttribute, renameState, reorderTransitions, setFinal, setInitial, updateTransition,
} from './commands'

function order(): StateMachine {
    return {
        id: 'm1',
        specId: 's1',
        name: 'order',
        enabled: true,
        visibility: 'session',
        onMissingInstance: 'create',
        initialState: 'created',
        states: [{ name: 'created' }, { name: 'paid' }, { name: 'shipped', final: true }, { name: 'cancelled', final: true }],
        attributes: [{ name: 'amount', type: 'number' }, { name: 'note', type: 'string' }],
        transitions: [
            {
                id: 't1', event: 'pay', from: ['created'], to: 'paid',
                guard: { condition: { source: 'attribute', key: 'amount', operator: 'gt', value: '0' } },
                store: [{ op: 'set', attribute: 'amount', from: 'event', key: 'amount' }],
            },
            { id: 't2', event: 'ship', from: ['paid'], to: 'shipped' },
            {
                id: 't3', event: 'cancel', from: ['created', 'paid'], to: 'cancelled',
                store: [{ op: 'set', attribute: 'note', from: 'attribute', key: 'amount' }],
            },
        ],
        rev: 4,
    }
}

describe('states', () => {
    it('adds a state with a free name and makes the first one initial', () => {
        const empty = { ...order(), states: [], initialState: '', transitions: [] }
        const a = addState(empty, { position: { x: 10, y: 20 } })
        expect(a.name).toBe('state1')
        expect(a.draft.initialState).toBe('state1')
        expect(a.draft.states[0].layout).toEqual({ x: 10, y: 20 })
        const b = addState(a.draft, { name: 'state1', final: true })
        expect(b.name).toBe('state2')
        expect(b.draft.states[1].final).toBe(true)
        expect(b.draft.initialState).toBe('state1')
    })

    it('renames a state everywhere', () => {
        const d = renameState(order(), 'created', 'new')
        expect(d.initialState).toBe('new')
        expect(d.states.map((s) => s.name)).toEqual(['new', 'paid', 'shipped', 'cancelled'])
        expect(d.transitions[0].from).toEqual(['new'])
        expect(d.transitions[2].from).toEqual(['new', 'paid'])
    })

    it('refuses a rename to a taken or empty name', () => {
        const m = order()
        expect(renameState(m, 'created', 'paid')).toBe(m)
        expect(renameState(m, 'created', '  ')).toBe(m)
        expect(renameState(m, 'nope', 'x')).toBe(m)
    })

    it('deletes states and cleans up transitions and the initial state', () => {
        const d = deleteStates(order(), ['created'])
        expect(d.initialState).toBe('')
        // t1 lost its only source; t3 keeps paid.
        expect(d.transitions.map((t) => t.id)).toEqual(['t2', 't3'])
        expect(d.transitions[1].from).toEqual(['paid'])

        const e = deleteStates(order(), ['cancelled'])
        expect(e.transitions.map((t) => t.id)).toEqual(['t1', 't2'])
        expect(e.initialState).toBe('created')
    })

    it('sets initial and final', () => {
        expect(setInitial(order(), 'paid').initialState).toBe('paid')
        expect(setInitial(order(), 'nope').initialState).toBe('created')
        expect(setFinal(order(), 'paid', true).states[1].final).toBe(true)
        expect('final' in setFinal(order(), 'shipped', false).states[2]).toBe(false)
    })

    it('moves states', () => {
        const d = moveStates(order(), { paid: { x: 1, y: 2 } })
        expect(d.states[1].layout).toEqual({ x: 1, y: 2 })
        expect(d.states[0].layout).toBeUndefined()
    })

    it('never changes its input', () => {
        const m = order()
        const before = JSON.stringify(m)
        renameState(m, 'created', 'x')
        deleteStates(m, ['paid'])
        renameAttribute(m, 'amount', 'total')
        reconnect(m, 't3', 'paid', { from: 'shipped' })
        expect(JSON.stringify(m)).toBe(before)
    })
})

describe('transitions', () => {
    it('adds a transition with a free ID and placeholder event', () => {
        const { draft, id } = addTransition(order(), 'paid', 'cancelled')
        expect(id).toBe('t4')
        const t = draft.transitions[3]
        expect(t).toEqual({ id: 't4', event: 'event1', from: ['paid'], to: 'cancelled' })
    })

    it('updates a transition and drops emptied optional fields', () => {
        const d = updateTransition(order(), 't1', { guard: undefined, store: [] })
        expect('guard' in d.transitions[0]).toBe(false)
        expect('store' in d.transitions[0]).toBe(false)
        expect(d.transitions[0].event).toBe('pay')
    })

    it('reorders and moves transitions', () => {
        expect(reorderTransitions(order(), ['t3', 't1']).transitions.map((t) => t.id)).toEqual(['t3', 't1', 't2'])
        expect(moveTransition(order(), 't2', -1).transitions.map((t) => t.id)).toEqual(['t2', 't1', 't3'])
        const m = order()
        expect(moveTransition(m, 't1', -1)).toBe(m)
    })

    it('reconnects one end of one edge', () => {
        // Move the paid source of t3 to shipped.
        let d = reconnect(order(), 't3', 'paid', { from: 'shipped' })
        expect(d.transitions[2].from).toEqual(['created', 'shipped'])
        // Moving a source onto one already listed merges them.
        d = reconnect(order(), 't3', 'paid', { from: 'created' })
        expect(d.transitions[2].from).toEqual(['created'])
        // Moving the target changes the whole transition.
        d = reconnect(order(), 't3', 'paid', { to: 'shipped' })
        expect(d.transitions[2].to).toBe('shipped')
        // Any state replaces every source.
        d = reconnect(order(), 't3', 'paid', { from: ANY })
        expect(d.transitions[2].from).toEqual([ANY])
    })

    it('removes one source and deletes a transition with none left', () => {
        let d = removeSource(order(), 't3', 'paid')
        expect(d.transitions[2].from).toEqual(['created'])
        d = removeSource(d, 't3', 'created')
        expect(d.transitions.map((t) => t.id)).toEqual(['t1', 't2'])
    })

    it('lists event names', () => {
        const d = updateTransition(order(), 't2', { event: ANY })
        expect(eventNames(d)).toEqual(['cancel', 'pay'])
    })
})

describe('attributes', () => {
    it('adds attributes with free names', () => {
        const a = addAttribute(order(), { name: 'amount', type: 'number' })
        expect(a.name).toBe('amount2')
        expect(addAttribute(order()).name).toBe('attribute')
    })

    it('renames an attribute in store rules and guards', () => {
        const d = renameAttribute(order(), 'amount', 'total')
        expect(d.attributes[0].name).toBe('total')
        expect(d.transitions[0].guard?.condition?.key).toBe('total')
        expect(d.transitions[0].store?.[0].attribute).toBe('total')
        // Event keys are not attributes: unchanged.
        expect(d.transitions[0].store?.[0].key).toBe('amount')
        // A copy from the attribute follows the rename.
        expect(d.transitions[2].store?.[0].key).toBe('total')
    })

    it('renames inside nested guards', () => {
        const m = updateTransition(order(), 't2', {
            guard: {
                operator: 'AND', children: [
                    { condition: { source: 'attribute', key: 'note', operator: 'exists', value: '' } },
                    { operator: 'NOT', children: [{ condition: { source: 'event', key: 'note', operator: 'eq', value: 'x' } }] },
                ],
            },
        })
        const d = renameAttribute(m, 'note', 'comment')
        const g = d.transitions[1].guard!
        expect(g.children![0].condition!.key).toBe('comment')
        expect(g.children![1].children![0].condition!.key).toBe('note')
    })

    it('deletes attributes and the store rules that write them', () => {
        const d = deleteAttributes(order(), ['amount'])
        expect(d.attributes.map((a) => a.name)).toEqual(['note'])
        expect('store' in d.transitions[0]).toBe(false)
        expect(d.transitions[2].store).toHaveLength(1)
    })
})

describe('machine', () => {
    it('makes a valid new machine', () => {
        const m = newMachine('s1', 'order')
        expect(m.initialState).toBe(m.states[0].name)
        expect(m.visibility).toBe('session')
    })

    it('duplicates with a free name and no identity', () => {
        const d = duplicateMachine(order(), ['order', 'order-copy'])
        expect(d.name).toBe('order-copy2')
        expect(d.id).toBe('')
        expect(d.rev).toBeUndefined()
        expect(freeName('a', ['a', 'a-1'], '-')).toBe('a-2')
    })

    it('finds removed states that live instances are in', () => {
        const draft = deleteStates(order(), ['paid', 'cancelled'])
        expect(removedLiveStates(order(), draft, { paid: 3, cancelled: 0, created: 1 })).toEqual([{ state: 'paid', count: 3 }])
    })

    it('summarises guards', () => {
        expect(guardSummary(order().transitions[0].guard)).toBe('attribute.amount > 0')
        expect(guardSummary({
            operator: 'OR', children: [
                { condition: { source: 'event', key: 'a', operator: 'eq', value: '1' } },
                { operator: 'AND', children: [
                    { condition: { source: 'instance', key: 'eventCount', operator: 'lt', value: '3' } },
                    { condition: { source: 'event', key: 'b', operator: 'exists', value: '', negate: true } },
                ] },
            ],
        })).toBe('a = 1 or (instance.eventCount < 3 and not (b exists))')
    })
})
