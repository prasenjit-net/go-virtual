import { useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, RefreshCw, X } from 'lucide-react'
import { useWriteErrors } from '../services/writeErrors'

/** Tells the user a save failed because of someone else's change, or because writes are off. */
export default function WriteErrorBanner() {
    const queryClient = useQueryClient()
    const { kind, dismiss, reloaded } = useWriteErrors()
    if (!kind) return null

    const reload = () => {
        reloaded()
        void queryClient.invalidateQueries()
    }

    return (
        <div
            role="alert"
            className="fixed bottom-4 left-1/2 z-50 -translate-x-1/2 flex items-center gap-3 rounded-lg border border-amber-300 bg-amber-50 px-4 py-3 text-sm text-amber-900 shadow-lg dark:border-amber-700 dark:bg-amber-950 dark:text-amber-100"
        >
            <AlertTriangle className="h-4 w-4 shrink-0" />
            {kind === 'conflict' ? (
                <>
                    <span>Changed by someone else. Your change was not saved. Reload?</span>
                    <button
                        onClick={reload}
                        className="inline-flex items-center gap-1 rounded-md bg-amber-600 px-3 py-1 font-medium text-white hover:bg-amber-700"
                    >
                        <RefreshCw className="h-3.5 w-3.5" /> Reload
                    </button>
                </>
            ) : (
                <span>The configuration is read-only on this server, so changes cannot be saved.</span>
            )}
            <button onClick={dismiss} aria-label="Dismiss" className="rounded p-1 hover:bg-amber-100 dark:hover:bg-amber-900">
                <X className="h-4 w-4" />
            </button>
        </div>
    )
}
