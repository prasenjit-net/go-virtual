/**
 * The designer store: the draft being edited, what is selected, the undo
 * history and the revision the draft was loaded at. The table editor (and,
 * later, the canvas) change the draft only through `apply`, with a command
 * from model/commands.
 */
import { create } from 'zustand'
import type { StateMachine } from '../../types'
import { emptyHistory, record, redo, seal, undo, type History } from './model/history'

export type Selection =
    | { kind: 'machine' }
    | { kind: 'state'; name: string }
    /** `from` names the edge (one source) when picked on the canvas. */
    | { kind: 'transition'; id: string; from?: string }
    | { kind: 'attribute'; name: string }
    | null

type DesignerState = {
    /** The machine as last loaded or saved. */
    saved: StateMachine | null
    draft: StateMachine | null
    baseRev?: number
    selection: Selection
    history: History<StateMachine>

    load: (m: StateMachine) => void
    /** Forgets the machine (the page closed). */
    reset: () => void
    /** Applies a command. Changes with the same merge key make one undo step. */
    apply: (cmd: (d: StateMachine) => StateMachine, mergeKey?: string) => void
    /** Ends the current merge (a field lost focus). */
    seal: () => void
    undo: () => void
    redo: () => void
    select: (s: Selection) => void
    /**
     * Records a successful save of `sent`: the server's copy `m` becomes the
     * base, and replaces the draft if nothing changed since it was sent.
     */
    saved_: (m: StateMachine, sent: StateMachine) => void
}

export const useDesigner = create<DesignerState>((set, get) => ({
    saved: null,
    draft: null,
    selection: null,
    history: emptyHistory(),

    load: (m) => set({ saved: m, draft: structuredClone(m), baseRev: m.rev, selection: null, history: emptyHistory() }),

    reset: () => set({ saved: null, draft: null, baseRev: undefined, selection: null, history: emptyHistory() }),

    apply: (cmd, mergeKey) => {
        const { draft, history } = get()
        if (!draft) return
        const next = cmd(draft)
        if (next === draft) return
        set({ draft: next, history: record(history, draft, mergeKey) })
    },

    seal: () => set((s) => ({ history: seal(s.history) })),

    undo: () => {
        const { draft, history } = get()
        if (!draft) return
        const r = undo(history, draft)
        if (r) set({ draft: r.value, history: r.history })
    },

    redo: () => {
        const { draft, history } = get()
        if (!draft) return
        const r = redo(history, draft)
        if (r) set({ draft: r.value, history: r.history })
    },

    select: (selection) => set({ selection }),

    saved_: (m, sent) => set((s) => ({
        saved: m,
        baseRev: m.rev,
        // Keep editing what is on screen; take the server's normalised copy
        // only if nothing changed since the save was sent.
        draft: s.draft === sent ? structuredClone(m) : s.draft,
    })),
}))

/** Whether two machines have the same definition (the rev is ignored). */
export function sameMachine(a: StateMachine | null, b: StateMachine | null): boolean {
    if (!a || !b) return a === b
    return JSON.stringify(comparable(a)) === JSON.stringify(comparable(b))
}

function comparable(m: StateMachine) {
    const { rev: _rev, ...rest } = m
    return rest
}

/** Whether the draft has changes that are not saved. */
export function useDirty(): boolean {
    return useDesigner((s) => !!s.draft && !sameMachine(s.draft, s.saved))
}
