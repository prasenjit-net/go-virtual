import { describe, expect, it } from 'vitest'
import type { SimulateStep, StateMachine, StateResult } from '../../../types'
import { exportFileName, exportMachine, importInto, parseMachine } from './io'
import { NEW_INSTANCE, eventsFrom, fitStart, simPath, simulateRequest } from './simulation'
import { START_ID } from './toFlow'

function order(): StateMachine {
    return {
        id: 'm1', specId: 's1', name: 'order', enabled: true, visibility: 'session', onMissingInstance: 'create',
        initialState: 'created',
        states: [{ name: 'created', layout: { x: 0, y: 0 } }, { name: 'paid' }, { name: 'shipped', final: true }, { name: 'cancelled', final: true }],
        attributes: [{ name: 'amount', type: 'number' }],
        transitions: [
            { id: 't1', event: 'pay', from: ['created'], to: 'paid' },
            { id: 't2', event: 'ship', from: ['paid'], to: 'shipped' },
            { id: 't3', event: 'cancel', from: ['*'], to: 'cancelled' },
            { id: 't4', event: '*', from: ['paid'], to: 'paid' },
        ],
        rev: 3,
    }
}

function step(event: string, r: Partial<StateResult>, state?: string): SimulateStep {
    const result: StateResult = {
        _status: 'applied', reason: '', detail: '', state: '', previousState: '', event, transition: '',
        created: false, key: 'simulated', version: 1, eventCount: 1, attributes: {}, candidates: [], ...r,
    }
    return { event, result, instance: state ? { key: 'simulated', state, version: 1 } as SimulateStep['instance'] : null }
}

describe('simulation', () => {
    it('sends a start only when one is chosen', () => {
        const d = order()
        expect(simulateRequest(d, NEW_INSTANCE, [{ event: 'pay' }])).toEqual({ machine: d, events: [{ event: 'pay' }] })
        expect(simulateRequest(d, { state: 'paid', attributes: { amount: '5' } }, []).start)
            .toEqual({ state: 'paid', attributes: { amount: '5' } })
    })

    it('traces the path: start edge, specific edges, then any-state edges', () => {
        const d = order()
        const steps = [
            step('pay', { created: true, previousState: 'created', state: 'paid', transition: 't1' }, 'paid'),
            step('bogus', { _status: 'rejected', reason: 'no_transition' }, 'paid'),
            step('cancel', { previousState: 'paid', state: 'cancelled', transition: 't3' }, 'cancelled'),
        ]
        expect(simPath(d, NEW_INSTANCE, steps)).toEqual({ state: 'cancelled', edges: [START_ID, 't1@created', 't3@*'] })
        expect(simPath(d, NEW_INSTANCE, steps, 1)).toEqual({ state: 'paid', edges: [START_ID, 't1@created'] })
        expect(simPath(d, NEW_INSTANCE, steps, -1)).toEqual({ state: undefined, edges: [] })
        expect(simPath(d, { state: 'paid', attributes: {} }, [], -1).state).toBe('paid')
    })

    it('keeps the state when a first event is rejected with no instance', () => {
        const steps = [step('ship', { _status: 'rejected', reason: 'no_transition', state: 'created' })]
        expect(simPath(order(), NEW_INSTANCE, steps)).toEqual({ state: undefined, edges: [] })
    })

    it('lists the events a state can take', () => {
        expect(eventsFrom(order(), undefined)).toEqual(['pay', 'cancel'])
        expect(eventsFrom(order(), 'paid')).toEqual(['ship', 'cancel'])
    })

    it('drops a start that no longer fits the draft', () => {
        const d = order()
        expect(fitStart(d, { state: 'gone', attributes: {} })).toBe(NEW_INSTANCE)
        const keep = { state: 'paid', attributes: { amount: 1 } }
        expect(fitStart(d, keep)).toBe(keep)
        expect(fitStart(d, { state: 'paid', attributes: { amount: 1, old: 2 } })).toEqual(keep)
    })
})

describe('import and export', () => {
    it('round-trips a definition without its identity', () => {
        const d = order()
        const text = exportMachine(d)
        expect(text).not.toContain('"id": "m1"')
        expect(text).not.toContain('"rev"')
        const r = parseMachine(text)
        if (!('definition' in r)) throw new Error(r.error)
        const into: StateMachine = { ...order(), id: 'm9', specId: 's9', name: 'other', rev: 7, states: [], transitions: [] }
        const out = importInto(into, r.definition)
        expect(out).toEqual({ ...d, id: 'm9', specId: 's9', name: 'other', rev: 7 })
    })

    it('reads a machine as the admin API returns it', () => {
        const r = parseMachine(JSON.stringify(order()))
        expect('definition' in r && r.definition.transitions.length).toBe(4)
    })

    it('fills defaults for missing settings', () => {
        const r = parseMachine(JSON.stringify({ states: [{ name: 'a' }] }))
        if (!('definition' in r)) throw new Error(r.error)
        expect(r.definition).toMatchObject({
            initialState: 'a', visibility: 'session', onMissingInstance: 'create', enabled: true, attributes: [], transitions: [],
        })
    })

    it('refuses files it cannot draw', () => {
        const bad = [
            'not json',
            '[]',
            JSON.stringify({ format: 'other', machine: {} }),
            JSON.stringify({ format: 'go-virtual/state-machine', version: 2, machine: order() }),
            JSON.stringify({ states: [{}] }),
            JSON.stringify({ states: [], transitions: [{ id: 't', event: 'e', from: 'a', to: 'b' }] }),
            JSON.stringify({ states: [], attributes: [{ name: 'x' }] }),
        ]
        for (const text of bad) expect(parseMachine(text)).toHaveProperty('error')
    })

    it('names the file after the machine', () => {
        expect(exportFileName({ ...order(), name: 'my order/v2' })).toBe('my-order-v2.state-machine.json')
        expect(exportFileName({ ...order(), name: '///' })).toBe('state-machine.state-machine.json')
    })
})
