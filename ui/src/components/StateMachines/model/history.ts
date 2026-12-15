/**
 * Undo history as snapshots of the draft. A draft is a few kilobytes, so
 * snapshots are simpler than inverse commands.
 *
 * Changes that carry the same merge key one after another make one undo
 * step: typing in one field is one step, not one per key.
 */

export const MAX_HISTORY = 100

export interface History<T> {
    past: T[]
    future: T[]
    /** The merge key of the last change, while it can still be merged into. */
    mergeKey?: string
}

export function emptyHistory<T>(): History<T> {
    return { past: [], future: [] }
}

/**
 * Records a change from `before`. With the same `mergeKey` as the last
 * change, nothing is added: undo goes back past both.
 */
export function record<T>(h: History<T>, before: T, mergeKey?: string): History<T> {
    if (mergeKey && h.mergeKey === mergeKey && h.past.length > 0) {
        return { past: h.past, future: [], mergeKey }
    }
    const past = [...h.past, before]
    if (past.length > MAX_HISTORY) past.splice(0, past.length - MAX_HISTORY)
    return { past, future: [], mergeKey }
}

/** Ends merging, so the next change is its own step (on blur, say). */
export function seal<T>(h: History<T>): History<T> {
    return h.mergeKey ? { ...h, mergeKey: undefined } : h
}

export function undo<T>(h: History<T>, current: T): { history: History<T>; value: T } | null {
    if (h.past.length === 0) return null
    const value = h.past[h.past.length - 1]
    return { history: { past: h.past.slice(0, -1), future: [current, ...h.future] }, value }
}

export function redo<T>(h: History<T>, current: T): { history: History<T>; value: T } | null {
    if (h.future.length === 0) return null
    const [value, ...future] = h.future
    return { history: { past: [...h.past, current], future }, value }
}
