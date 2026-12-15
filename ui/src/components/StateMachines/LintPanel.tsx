/**
 * Lints the draft on the server 300 ms after each change (a newer request
 * aborts the older one), so the editor and saving apply the same rules.
 */
import { useEffect, useState } from 'react'
import { AlertCircle, AlertTriangle, CheckCircle2, Loader2 } from 'lucide-react'
import { stateMachinesApi } from '../../services/api'
import type { LintProblem, StateMachine } from '../../types'
import { rowId } from './MachineTableEditor'
import { useDesigner, type Selection } from './store'

export interface LintState {
    problems: LintProblem[]
    valid: boolean
    pending: boolean
    error?: string
}

export function useLint(draft: StateMachine | null, delay = 300): LintState {
    const [state, setState] = useState<LintState>({ problems: [], valid: true, pending: false })
    useEffect(() => {
        if (!draft) return
        const ctrl = new AbortController()
        setState((s) => ({ ...s, pending: true }))
        const timer = window.setTimeout(() => {
            stateMachinesApi.lint(draft, ctrl.signal)
                .then((r) => setState({ problems: r.problems ?? [], valid: r.valid, pending: false }))
                .catch((err: Error) => {
                    if (err.name === 'AbortError') return
                    setState((s) => ({ ...s, pending: false, error: err.message }))
                })
        }, delay)
        return () => { window.clearTimeout(timer); ctrl.abort() }
    }, [draft, delay])
    return state
}

function selectionOf(p: LintProblem): Selection {
    if (p.transition) return { kind: 'transition', id: p.transition }
    if (p.state) return { kind: 'state', name: p.state }
    if (p.attribute) return { kind: 'attribute', name: p.attribute }
    return { kind: 'machine' }
}

export default function LintPanel({ lint }: { lint: LintState }) {
    const select = useDesigner((s) => s.select)
    const errors = lint.problems.filter((p) => p.severity === 'error')
    const warnings = lint.problems.filter((p) => p.severity !== 'error')
    const go = (p: LintProblem) => {
        const s = selectionOf(p)
        select(s)
        document.getElementById(rowId(s))?.scrollIntoView({ behavior: 'smooth', block: 'center' })
    }
    return (
        <div className="bg-white dark:bg-slate-900 rounded-xl shadow-sm border border-gray-200 dark:border-slate-800">
            <div className="px-4 py-3 border-b border-gray-200 dark:border-slate-800 flex items-center gap-2">
                <h3 className="text-sm font-semibold text-gray-900 dark:text-slate-100">Checks</h3>
                {lint.pending && <Loader2 className="w-3.5 h-3.5 animate-spin text-gray-400" />}
                <span className="ml-auto text-xs text-gray-500 dark:text-slate-400">
                    {errors.length} error{errors.length === 1 ? '' : 's'}, {warnings.length} warning{warnings.length === 1 ? '' : 's'}
                </span>
            </div>
            <div className="p-3 space-y-1 max-h-[60vh] overflow-y-auto">
                {lint.error && <p className="text-xs text-red-600">Could not check: {lint.error}</p>}
                {!lint.error && lint.problems.length === 0 && (
                    <p className="text-xs text-green-600 dark:text-green-400 flex items-center gap-1">
                        <CheckCircle2 className="w-3.5 h-3.5" /> No problems.
                    </p>
                )}
                {[...errors, ...warnings].map((p, i) => (
                    <button key={i} type="button" onClick={() => go(p)}
                        className="w-full text-left flex items-start gap-2 text-xs px-2 py-1.5 rounded hover:bg-gray-50 dark:hover:bg-slate-800">
                        {p.severity === 'error'
                            ? <AlertCircle className="w-3.5 h-3.5 text-red-500 flex-shrink-0 mt-0.5" />
                            : <AlertTriangle className="w-3.5 h-3.5 text-amber-500 flex-shrink-0 mt-0.5" />}
                        <span className="text-gray-700 dark:text-slate-300">{p.message}</span>
                    </button>
                ))}
            </div>
        </div>
    )
}
