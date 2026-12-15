/**
 * Trace detail: what each state machine binding did in the request. The
 * pipeline timeline shows each binding where it ran (StateTraceBody); this
 * section lists them for traces whose pipeline does not.
 */
import { Workflow } from 'lucide-react'
import type { StateMachineTrace } from '../../types'
import { StatusBadge } from './ui'

function headline(t: StateMachineTrace): string {
    const who = `${t.machineName ?? t.machineId}${t.instanceKey ? ` ${t.instanceKey}` : ''}`
    if (t.status === 'applied') {
        return `${who}: ${t.created ? 'created in ' : ''}${t.previousState && !t.created ? `${t.previousState} → ` : ''}${t.state}${t.event ? ` (${t.event})` : ''}`
    }
    if (t.status === 'found') return `${who}: ${t.state}`
    if (t.status === 'duplicate') return `${who}: ${t.state} (a repeat of an earlier ${t.event ?? 'event'})`
    const why = [t.reason, t.detail].filter(Boolean).join(': ')
    return `${who}${t.event ? ` (${t.event})` : ''}${why ? `: ${why}` : ''}`
}

/** One binding's result: status, what happened, and the details. */
export function StateTraceBody({ t, showScope = true }: { t: StateMachineTrace; showScope?: boolean }) {
    return (
        <div className="text-sm min-w-0">
            <div className="flex items-center gap-2 flex-wrap">
                <StatusBadge status={t.status} />
                <span className="font-mono text-gray-800 dark:text-slate-200">{headline(t)}</span>
                <span className="ml-auto text-xs text-gray-400 dark:text-slate-500">
                    {t.bindingName || t.bindingId}{showScope ? ` · ${t.scope}` : ''} · {t.mode} · .State.{t.outputKey} · {t.durationMs.toFixed(1)} ms
                </span>
            </div>
            {(t.instanceScope || t.version || t.eventAttributes?.length || t.missing) && (
                <div className="mt-1 text-xs text-gray-500 dark:text-slate-400 flex flex-wrap gap-x-4">
                    {t.instanceScope && <span>scope {t.instanceScope}</span>}
                    {t.version ? <span>version {t.version}</span> : null}
                    {t.eventAttributes?.length ? <span>attributes {t.eventAttributes.join(', ')}</span> : null}
                    {t.missing && <span className="text-amber-600">missing {t.missing}</span>}
                </div>
            )}
            {t.candidates && t.candidates.length > 0 && (
                <ul className="mt-1 text-xs font-mono text-gray-500 dark:text-slate-400">
                    {t.candidates.map((c, j) => (
                        <li key={j}>
                            {c.guardHeld ? '✓' : '✗'} {c.transition} → {c.to}{c.guardHeld ? '' : ' (guard did not hold)'}
                        </li>
                    ))}
                </ul>
            )}
        </div>
    )
}

export default function StateMachineTraceSection({ traces }: { traces: StateMachineTrace[] }) {
    return (
        <div>
            <h3 className="text-sm font-semibold text-gray-900 dark:text-slate-100 uppercase tracking-wider mb-3 flex items-center gap-2">
                <Workflow className="w-4 h-4 text-indigo-500" />
                State machines
            </h3>
            <div className="bg-white dark:bg-slate-900 rounded-lg border border-gray-200 dark:border-slate-800 divide-y divide-gray-100 dark:divide-slate-800">
                {traces.map((t, i) => (
                    <div key={i} className="px-4 py-3">
                        <StateTraceBody t={t} />
                    </div>
                ))}
            </div>
        </div>
    )
}
