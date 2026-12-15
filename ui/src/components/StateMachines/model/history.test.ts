import { describe, expect, it } from 'vitest'
import { MAX_HISTORY, emptyHistory, record, redo, seal, undo } from './history'

describe('history', () => {
    it('undoes and redoes', () => {
        let h = emptyHistory<number>()
        h = record(h, 0)
        h = record(h, 1)
        // current is 2
        const u = undo(h, 2)!
        expect(u.value).toBe(1)
        const u2 = undo(u.history, u.value)!
        expect(u2.value).toBe(0)
        expect(undo(u2.history, u2.value)).toBeNull()
        const r = redo(u2.history, u2.value)!
        expect(r.value).toBe(1)
        const r2 = redo(r.history, r.value)!
        expect(r2.value).toBe(2)
        expect(redo(r2.history, r2.value)).toBeNull()
    })

    it('merges changes with the same key into one step', () => {
        let h = emptyHistory<string>()
        h = record(h, '', 'name')
        h = record(h, 'a', 'name')
        h = record(h, 'ab', 'name')
        expect(h.past).toEqual([''])
        h = record(h, 'abc', 'other')
        expect(h.past).toEqual(['', 'abc'])
    })

    it('stops merging once sealed', () => {
        let h = emptyHistory<string>()
        h = record(h, '', 'name')
        h = seal(h)
        h = record(h, 'a', 'name')
        expect(h.past).toEqual(['', 'a'])
    })

    it('drops the redo stack on a new change', () => {
        let h = emptyHistory<number>()
        h = record(h, 0)
        const u = undo(h, 1)!
        expect(u.history.future).toEqual([1])
        h = record(u.history, 0)
        expect(h.future).toEqual([])
    })

    it('keeps at most MAX_HISTORY steps', () => {
        let h = emptyHistory<number>()
        for (let i = 0; i < MAX_HISTORY + 20; i++) h = record(h, i)
        expect(h.past).toHaveLength(MAX_HISTORY)
        expect(h.past[0]).toBe(20)
    })
})
