import { describe, expect, it } from 'vitest'
import type { SimulateStep, StateMachine, StateResult } from '../../../types'
import { setTimed, transitionTrigger } from './commands'
import { parseMachine } from './io'
import { NEW_INSTANCE, durationMs, eventsFrom, simPath, timersFrom } from './simulation'
import { START_ID, toFlow } from './toFlow'

function job(): StateMachine {
    return {
        id: 'm', specId: 's', name: 'job', enabled: true, visibility: 'global', onMissingInstance: 'create',
        initialState: 'queued',
        states: [{ name: 'queued' }, { name: 'running' }, { name: 'done', final: true }, { name: 'failed', final: true }],
        attributes: [],
        transitions: [
            { id: 'create', event: 'create', from: ['queued'], to: 'queued' },
            { id: 'start', event: '', after: '10s', from: ['queued'], to: 'running' },
            { id: 'finish', event: '', after: '1m', from: ['running'], to: 'done' },
            { id: 'timeout', event: '', after: '5m', from: ['*'], to: 'failed' },
            { id: 'cancel', event: 'cancel', from: ['*'], to: 'failed' },
        ],
    }
}

function result(r: Partial<StateResult>): StateResult {
    return {
        _status: 'applied', reason: '', detail: '', state: '', previousState: '', event: '', transition: '',
        created: false, key: 'k', version: 1, eventCount: 0, attributes: {}, candidates: [], ...r,
    }
}

describe('timed transitions', () => {
    it('switches a transition between an event and a delay', () => {
        const d = setTimed(job(), 'cancel', true)
        expect(d.transitions[4]).toMatchObject({ event: '', after: '30s' })
        const back = setTimed(d, 'cancel', false)
        expect(back.transitions[4].after).toBeUndefined()
        expect(back.transitions[4].event).toMatch(/^event\d+$/)
        expect(setTimed(job(), 'start', true)).toEqual(job())
    })

    it('labels and dashes timed edges, without order numbers', () => {
        expect(transitionTrigger(job().transitions[1])).toBe('after 10s')
        expect(transitionTrigger(job().transitions[4])).toBe('cancel')
        const { edges } = toFlow(job())
        const start = edges.find((e) => e.id === 'start@queued')
        expect(start?.data).toMatchObject({ label: 'after 10s', timed: true })
        expect(edges.find((e) => e.id === 'cancel@*')?.data?.timed).toBe(false)
    })

    it('offers timers only where an instance can wait', () => {
        const d = job()
        expect(eventsFrom(d, 'queued')).toEqual(['create', 'cancel'])
        expect(timersFrom(d, undefined)).toEqual([])
        expect(timersFrom(d, 'queued')).toEqual(['10s', '5m'])
        expect(timersFrom(d, 'done')).toEqual([])
    })

    it('draws the edges timers took', () => {
        const steps: SimulateStep[] = [
            { event: 'create', result: result({ created: true, previousState: 'queued', state: 'queued', transition: 'create' }), instance: null },
            {
                event: '', wait: '2m', instance: null,
                result: result({ previousState: 'queued', state: 'done', transition: 'finish' }),
                timed: [
                    { transition: 'start', from: 'queued', to: 'running', at: '' },
                    { transition: 'finish', from: 'running', to: 'done', at: '' },
                ],
            },
        ]
        steps[0].instance = { state: 'queued' } as SimulateStep['instance']
        steps[1].instance = { state: 'done' } as SimulateStep['instance']
        expect(simPath(job(), NEW_INSTANCE, steps)).toEqual({
            state: 'done', edges: [START_ID, 'create@queued', 'start@queued', 'finish@running'],
        })
    })

    it('reads Go durations', () => {
        expect(durationMs('1h30m')).toBe(5_400_000)
        expect(durationMs('250ms')).toBe(250)
        expect(durationMs('1.5s')).toBe(1500)
        expect(durationMs('soon')).toBeNaN()
        expect(durationMs('5 s')).toBeNaN()
        expect(durationMs('')).toBeNaN()
    })

    it('imports a timed transition without an event', () => {
        const r = parseMachine(JSON.stringify({
            states: [{ name: 'a' }, { name: 'b' }], transitions: [{ id: 't', after: '5s', from: ['a'], to: 'b' }],
        }))
        if (!('definition' in r)) throw new Error(r.error)
        expect(r.definition.transitions[0]).toEqual({ id: 't', after: '5s', from: ['a'], to: 'b', event: '' })
    })
})
