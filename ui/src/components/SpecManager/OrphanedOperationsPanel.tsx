import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronDown, ChevronRight, Link2, Trash2, Unlink } from 'lucide-react'
import { specsApi } from '../../services/api'
import type { OperationSummary, OrphanedOperation, Spec } from '../../types'

interface OrphanedOperationsPanelProps {
    spec: Spec
    operations: OperationSummary[]
}

/**
 * Operations a re-import removed while they still had configuration. They
 * are never routed; their configuration can be reattached to an operation
 * of the spec, or deleted.
 */
export default function OrphanedOperationsPanel({ spec, operations }: OrphanedOperationsPanelProps) {
    const orphans = spec.orphanedOperations ?? []
    if (orphans.length === 0) return null
    return (
        <div className="mt-6 bg-white dark:bg-slate-900 rounded-xl shadow-sm border border-amber-200 dark:border-amber-800">
            <div className="p-6 border-b border-amber-200 dark:border-amber-800">
                <h2 className="text-lg font-semibold text-gray-900 dark:text-slate-100 flex items-center gap-2">
                    <Unlink className="w-5 h-5 text-amber-600" />
                    Orphaned operations ({orphans.length})
                </h2>
                <p className="text-sm text-gray-500 dark:text-slate-400 mt-1">
                    These operations are no longer in the spec, but their configuration was kept. They are not served. Reattach
                    their configuration to an operation, or delete it.
                </p>
            </div>
            <div className="divide-y divide-gray-100 dark:divide-slate-800">
                {orphans.map((o) => (
                    <OrphanRow key={o.id} spec={spec} orphan={o} operations={operations} />
                ))}
            </div>
        </div>
    )
}

function OrphanRow({ spec, orphan, operations }: { spec: Spec; orphan: OrphanedOperation; operations: OperationSummary[] }) {
    const queryClient = useQueryClient()
    const [open, setOpen] = useState(false)
    const [target, setTarget] = useState('')
    const [error, setError] = useState('')

    const detail = useQuery({
        queryKey: ['orphan', spec.id, orphan.id],
        queryFn: () => specsApi.getOrphan(spec.id, orphan.id),
        enabled: open,
    })

    const done = () => {
        setError('')
        queryClient.invalidateQueries()
    }
    const reattach = useMutation({
        mutationFn: (operationId: string) => specsApi.reattachOrphan(spec.id, orphan.id, operationId, spec.rev),
        onSuccess: done,
        onError: (err: Error) => setError(err.message),
    })
    const remove = useMutation({
        mutationFn: () => specsApi.deleteOrphan(spec.id, orphan.id, spec.rev),
        onSuccess: done,
        onError: (err: Error) => setError(err.message),
    })

    const sorted = [...operations].sort(
        (a, b) => Number(b.method === orphan.method) - Number(a.method === orphan.method) || a.path.localeCompare(b.path),
    )
    const busy = reattach.isPending || remove.isPending
    const a = detail.data?.attached

    return (
        <div className="px-6 py-4 space-y-3">
            <div className="flex flex-wrap items-center gap-3">
                <button onClick={() => setOpen(!open)} className="text-gray-400 hover:text-gray-600 dark:hover:text-slate-300">
                    {open ? <ChevronDown className="w-4 h-4" /> : <ChevronRight className="w-4 h-4" />}
                </button>
                <span className="px-2 py-1 rounded text-xs font-bold uppercase w-20 text-center bg-gray-100 text-gray-600 dark:bg-slate-800 dark:text-slate-300">
                    {orphan.method}
                </span>
                <div>
                    <p className="font-mono text-sm text-gray-900 dark:text-slate-100">{orphan.path}</p>
                    <p className="text-xs text-gray-500 dark:text-slate-400">
                        {orphan.summary ? `${orphan.summary} · ` : ''}orphaned {new Date(orphan.orphanedAt).toLocaleString()}
                    </p>
                </div>
                <div className="ml-auto flex items-center gap-2">
                    <select
                        value={target}
                        onChange={(e) => setTarget(e.target.value)}
                        disabled={busy}
                        className="text-sm border border-gray-300 dark:border-slate-600 rounded-lg px-2 py-1 bg-white dark:bg-slate-800 text-gray-700 dark:text-slate-200"
                    >
                        <option value="">Reattach to…</option>
                        {sorted.map((op) => (
                            <option key={op.id} value={op.id}>
                                {op.method} {op.path}
                                {op.responseCount ? ` (${op.responseCount} responses)` : ''}
                            </option>
                        ))}
                    </select>
                    <button
                        onClick={() => {
                            const op = operations.find((x) => x.id === target)
                            const note = op && op.responseCount > 0 ? ` It already has ${op.responseCount} response(s); the moved ones are added to them.` : ''
                            if (confirm(`Move the configuration of ${orphan.method} ${orphan.path} to ${op?.method} ${op?.path}?${note}`)) {
                                reattach.mutate(target)
                            }
                        }}
                        disabled={!target || busy}
                        className="inline-flex items-center gap-1 px-3 py-1 text-sm bg-primary-600 text-white rounded-lg hover:bg-primary-700 disabled:opacity-50"
                    >
                        <Link2 className="w-4 h-4" /> Reattach
                    </button>
                    <button
                        onClick={() => {
                            if (confirm(`Delete ${orphan.method} ${orphan.path} and all its configuration?`)) remove.mutate()
                        }}
                        disabled={busy}
                        className="p-2 text-gray-400 hover:text-red-600 rounded-lg hover:bg-red-50 dark:hover:bg-red-900/20"
                        title="Delete with its configuration"
                    >
                        <Trash2 className="w-4 h-4" />
                    </button>
                </div>
            </div>
            {error && <p className="text-sm text-red-600 dark:text-red-400">{error}</p>}
            {open && (
                <div className="ml-7 text-sm text-gray-600 dark:text-slate-400 space-y-1">
                    {detail.isLoading && <p>Loading…</p>}
                    {detail.error && <p className="text-red-600">{(detail.error as Error).message}</p>}
                    {a && (
                        <>
                            <p>
                                {a.responses} response{a.responses === 1 ? '' : 's'}, {a.scriptBindings} script binding
                                {a.scriptBindings === 1 ? '' : 's'}, {a.collectionMappings} collection mapping
                                {a.collectionMappings === 1 ? '' : 's'}, {a.validationRules} validation rule
                                {a.validationRules === 1 ? '' : 's'}
                                {a.stateMachineBindings ? `, ${a.stateMachineBindings} state machine binding${a.stateMachineBindings === 1 ? '' : 's'}` : ''}
                                {a.signatureConfig ? ', signature settings' : ''}
                            </p>
                            {detail.data!.responses.length > 0 && (
                                <ul className="list-disc ml-5">
                                    {detail.data!.responses.map((r) => (
                                        <li key={r.id}>
                                            {r.name || 'Unnamed'} <span className="text-gray-400">· {r.statusCode}</span>
                                        </li>
                                    ))}
                                </ul>
                            )}
                        </>
                    )}
                </div>
            )}
        </div>
    )
}
