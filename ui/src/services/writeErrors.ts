import { create } from 'zustand'
import { ApiError, isConflictError } from './api'

/**
 * Write errors every page handles the same way: a 409 (the record was changed
 * by someone else since the page read it) and a 403 (this server's
 * configuration is read-only). A banner shows the latest one; reloading
 * refetches every query and remounts the page, so forms are filled again
 * from the current records.
 */
type WriteErrorState = {
    kind: 'conflict' | 'readOnly' | null
    /** Bumped on reload; the page outlet is keyed on it. */
    reloadToken: number
    report: (err: unknown) => void
    dismiss: () => void
    reloaded: () => void
}

export const useWriteErrors = create<WriteErrorState>((set) => ({
    kind: null,
    reloadToken: 0,
    report: (err) => {
        if (isConflictError(err)) set({ kind: 'conflict' })
        else if (err instanceof ApiError && err.status === 403) set({ kind: 'readOnly' })
    },
    dismiss: () => set({ kind: null }),
    reloaded: () => set((s) => ({ kind: null, reloadToken: s.reloadToken + 1 })),
}))
