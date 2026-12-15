import { describe, expect, it } from 'vitest'
import type { StateMachineBinding } from '../../../types'
import { buildTemplateSourceOptions } from './templateSources'

function binding(id: string, outputKey: string): StateMachineBinding {
    return {
        id, machineId: 'm1', name: `b-${id}`, outputKey, mode: 'event',
        instanceKey: { targetField: '', sourceType: 'path', sourceKey: 'id' }, order: 0, enabled: true,
    }
}

describe('state machine template sources', () => {
    it('offers .State fields once per output key', () => {
        const opts = buildTemplateSourceOptions({
            stateBindings: [binding('a', 'order'), binding('b', 'order'), binding('c', 'cart')],
        }).filter((o) => o.group === 'state')
        expect(opts.map((o) => o.snippet)).toContain('{{.State.order.state}}')
        expect(opts.map((o) => o.snippet)).toContain('{{.State.cart._status}}')
        expect(opts.filter((o) => o.snippet === '{{.State.order.state}}')).toHaveLength(1)
    })

    it('offers nothing without bindings', () => {
        expect(buildTemplateSourceOptions({}).some((o) => o.group === 'state')).toBe(false)
    })
})
