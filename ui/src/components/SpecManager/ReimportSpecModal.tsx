import { useEffect, useRef, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { AlertCircle, AlertTriangle, ArrowRight, CheckCircle2, FileText, RefreshCw, Upload, X } from 'lucide-react'
import clsx from 'clsx'
import { PlanChangedError, specsApi } from '../../services/api'
import type {
    ReimportAttached,
    ReimportEntry,
    ReimportKind,
    ReimportOverrides,
    ReimportPreview,
    ReimportRef,
    ReimportRequest,
    ReimportSummary,
    ReimportWarning,
    Spec,
} from '../../types'

interface ReimportSpecModalProps {
    spec: Spec
    /** Content to preview straight away: the previous content, to undo the last update. */
    initialContent?: string
    onClose: () => void
}

const kindOrder: ReimportKind[] = ['renamed', 'restored', 'modified', 'removed', 'added', 'unchanged']

const kindStyles: Record<ReimportKind, string> = {
    renamed: 'bg-blue-100 text-blue-700 dark:bg-blue-900/40 dark:text-blue-300',
    restored: 'bg-teal-100 text-teal-700 dark:bg-teal-900/40 dark:text-teal-300',
    modified: 'bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300',
    removed: 'bg-red-100 text-red-700 dark:bg-red-900/40 dark:text-red-300',
    added: 'bg-green-100 text-green-700 dark:bg-green-900/40 dark:text-green-300',
    unchanged: 'bg-gray-100 text-gray-600 dark:bg-slate-800 dark:text-slate-300',
}

const howLabels: Record<string, string> = {
    'param-rename': 'path parameter renamed',
    'operation-id': 'same operationId',
    manual: 'paired by you',
}

const changeLabels: Record<string, string> = {
    method: 'method',
    path: 'path',
    summary: 'summary',
    description: 'description',
    tags: 'tags',
    declaredPathParams: 'path params',
    declaredQueryParams: 'query params',
    declaredHeaderParams: 'header params',
    declaredBodyFields: 'body fields',
    hasRequestBody: 'request body',
    exampleResponse: 'example response',
}

const refTypeLabels: Record<string, string> = {
    responseCondition: 'response conditions',
    responseTemplate: 'response template',
    collectionResponse: 'collection response',
    collectionMapping: 'collection mapping',
    validationRule: 'validation rule',
    signatureConfig: 'signature settings',
    modePolicy: 'mode policy',
    recordedResponse: 'recorded response',
}

function describeAttached(a?: ReimportAttached): string {
    if (!a) return 'no configuration'
    const parts: string[] = []
    const add = (n: number, one: string, many: string) => {
        if (n > 0) parts.push(`${n} ${n === 1 ? one : many}`)
    }
    add(a.responses, 'response', 'responses')
    add(a.scriptBindings, 'script binding', 'script bindings')
    add(a.collectionMappings, 'collection mapping', 'collection mappings')
    add(a.validationRules, 'validation rule', 'validation rules')
    add(a.stateMachineBindings ?? 0, 'state machine binding', 'state machine bindings')
    if (a.signatureConfig) parts.push('signature settings')
    return parts.length ? parts.join(', ') : 'no configuration'
}

function opLabel(r?: ReimportRef) {
    return r ? `${r.method} ${r.path}` : ''
}

function hasChanges(s: ReimportSummary, p: ReimportPreview) {
    return s.modified + s.renamed + s.restored + s.added + s.removed > 0 || p.info.oldVersion !== p.info.newVersion
}

export default function ReimportSpecModal({ spec, initialContent, onClose }: ReimportSpecModalProps) {
    const undo = initialContent !== undefined
    const queryClient = useQueryClient()
    const fileInputRef = useRef<HTMLInputElement>(null)
    const [content, setContent] = useState(initialContent ?? '')
    const [fileName, setFileName] = useState('')
    const [error, setError] = useState('')
    const [notice, setNotice] = useState('')
    const [preview, setPreview] = useState<ReimportPreview | null>(null)
    const [overrides, setOverrides] = useState<ReimportOverrides>({})
    const [removedPolicy, setRemovedPolicy] = useState<'orphan' | 'delete'>('orphan')
    const [updateInfo, setUpdateInfo] = useState(true)
    const [acceptAmbiguous, setAcceptAmbiguous] = useState(false)
    const [showUnchanged, setShowUnchanged] = useState(false)
    // Undo puts references back with the path params too.
    const [rewritePathParams, setRewritePathParams] = useState(undo)
    const [result, setResult] = useState<ReimportSummary | null>(null)
    const [rewritten, setRewritten] = useState(0)

    const previewMutation = useMutation({
        mutationFn: (next: ReimportOverrides) => specsApi.previewReimport(spec.id, { content, ...next }),
        onSuccess: (p, next) => {
            setPreview(p)
            setOverrides(next)
            setAcceptAmbiguous(false)
            setError('')
        },
        onError: (err: Error) => setError(err.message),
    })

    const applyMutation = useMutation({
        mutationFn: () => {
            const body: ReimportRequest = {
                content,
                ...overrides,
                planHash: preview!.planHash,
                removedPolicy,
                updateInfo,
                rewritePathParams,
            }
            return specsApi.reimport(spec.id, body, preview!.rev)
        },
        onSuccess: (updated) => {
            setResult(updated.summary)
            setRewritten(updated.rewritten ?? 0)
            queryClient.invalidateQueries()
        },
        onError: (err: Error) => {
            if (err instanceof PlanChangedError) {
                setPreview(err.preview)
                setAcceptAmbiguous(false)
                setNotice('The spec or its configuration changed since the preview. Review the updated plan before applying.')
                return
            }
            setError(err.message)
        },
    })

    const repreview = (next: ReimportOverrides) => {
        setNotice('')
        previewMutation.mutate(next)
    }

    // Undo previews the previous content as soon as the modal opens.
    useEffect(() => {
        if (undo) previewMutation.mutate({})
    }, [])

    const handleFile = (e: React.ChangeEvent<HTMLInputElement>) => {
        const file = e.target.files?.[0]
        if (!file) return
        setFileName(file.name)
        const reader = new FileReader()
        reader.onload = (ev) => setContent((ev.target?.result as string) ?? '')
        reader.readAsText(file)
    }

    const rejectRename = (oldId: string) =>
        repreview({ ...overrides, rejectRenames: [...(overrides.rejectRenames ?? []), oldId] })
    const undoReject = (oldId: string) =>
        repreview({ ...overrides, rejectRenames: (overrides.rejectRenames ?? []).filter((id) => id !== oldId) })
    const pair = (fromId: string, target: ReimportRef) =>
        repreview({ ...overrides, renames: [...(overrides.renames ?? []), { fromId, toMethod: target.method, toPath: target.path }] })
    const unpair = (fromId: string) =>
        repreview({ ...overrides, renames: (overrides.renames ?? []).filter((r) => r.fromId !== fromId) })

    const close = () => {
        if (!applyMutation.isPending) onClose()
    }

    // ── Result ──────────────────────────────────────────────────────────────
    if (result) {
        return (
            <Shell title={`Updated ${spec.name}`} onClose={onClose}>
                <div className="p-6 space-y-4">
                    <div className="flex items-start gap-3 text-green-700 dark:text-green-300">
                        <CheckCircle2 className="w-6 h-6 flex-shrink-0" />
                        <p>
                            The new content is live. {result.renamed} renamed, {result.modified} modified, {result.added} added,{' '}
                            {result.removed} removed{result.restored ? `, ${result.restored} restored` : ''}.
                        </p>
                    </div>
                    {rewritten > 0 && (
                        <p className="text-sm text-gray-600 dark:text-slate-400">
                            Path parameter references were updated in {rewritten} item{rewritten === 1 ? '' : 's'}.
                        </p>
                    )}
                    {result.removed > 0 && removedPolicy === 'orphan' && (
                        <p className="text-sm text-gray-600 dark:text-slate-400">
                            Removed operations with configuration are listed under <strong>Orphaned operations</strong> on this page.
                        </p>
                    )}
                    <div className="flex justify-end">
                        <button onClick={onClose} className="px-4 py-2 bg-primary-600 text-white rounded-lg hover:bg-primary-700">
                            Close
                        </button>
                    </div>
                </div>
            </Shell>
        )
    }

    // ── Source ──────────────────────────────────────────────────────────────
    if (!preview) {
        return (
            <Shell title={`Update ${spec.name}`} onClose={close}>
                <div className="p-6 space-y-6">
                    <p className="text-sm text-gray-600 dark:text-slate-400">
                        Upload the new version of this OpenAPI document. You will see what changes before anything is saved, and
                        configuration on operations that stay or are renamed is kept.
                    </p>
                    {error && <ErrorBox message={error} />}
                    <div
                        onClick={() => fileInputRef.current?.click()}
                        className="border-2 border-dashed border-gray-300 dark:border-slate-600 rounded-lg p-6 text-center cursor-pointer hover:border-primary-400 hover:bg-primary-50 dark:hover:bg-primary-900/10 transition-colors"
                    >
                        <input ref={fileInputRef} type="file" accept=".json,.yaml,.yml" onChange={handleFile} className="hidden" />
                        {fileName ? (
                            <div className="flex items-center justify-center text-primary-600">
                                <FileText className="w-6 h-6 mr-2" />
                                <span className="font-medium">{fileName}</span>
                            </div>
                        ) : (
                            <>
                                <Upload className="w-10 h-10 text-gray-400 dark:text-slate-500 mx-auto mb-2" />
                                <p className="text-gray-600 dark:text-slate-400">Click to choose a JSON or YAML file</p>
                            </>
                        )}
                    </div>
                    <div>
                        <label className="block text-sm font-medium text-gray-700 dark:text-slate-300 mb-2">Or paste the new content</label>
                        <textarea
                            value={content}
                            onChange={(e) => setContent(e.target.value)}
                            rows={10}
                            className="w-full px-4 py-3 border border-gray-300 dark:border-slate-600 rounded-lg focus:ring-2 focus:ring-primary-500 focus:border-primary-500 font-mono text-sm bg-white dark:bg-slate-800 text-gray-900 dark:text-slate-100"
                            placeholder="openapi: 3.0.0 ..."
                        />
                    </div>
                    <div className="flex justify-end gap-4 pt-4 border-t border-gray-200 dark:border-slate-800">
                        <button onClick={close} className="px-4 py-2 text-gray-700 dark:text-slate-300 hover:bg-gray-100 dark:hover:bg-slate-800 rounded-lg">
                            Cancel
                        </button>
                        <button
                            onClick={() => repreview({})}
                            disabled={!content.trim() || previewMutation.isPending}
                            className="px-4 py-2 bg-primary-600 text-white rounded-lg hover:bg-primary-700 disabled:opacity-50 disabled:cursor-not-allowed"
                        >
                            {previewMutation.isPending ? 'Comparing…' : 'Preview changes'}
                        </button>
                    </div>
                </div>
            </Shell>
        )
    }

    // ── Review ──────────────────────────────────────────────────────────────
    const s = preview.summary
    const oldCount = s.unchanged + s.modified + s.renamed + s.removed
    const mostlyRemoved = oldCount > 0 && s.removed / oldCount > 0.5
    const added = preview.operations.filter((e) => e.kind === 'added').map((e) => e.new!)
    const rejected = new Set(overrides.rejectRenames ?? [])
    const grouped = kindOrder.map((kind) => ({ kind, entries: preview.operations.filter((e) => e.kind === kind) }))
    const needsAmbiguityOk = preview.ambiguous.length > 0 && !acceptAmbiguous
    const canApply = hasChanges(s, preview) && !needsAmbiguityOk && !applyMutation.isPending && !previewMutation.isPending
    const lostSomething = describeAttached(preview.lost) !== 'no configuration'
    const warnings = preview.warnings ?? []
    const specWarnings = warnings.filter((w) => !w.newId)
    const staleParams = warnings.filter((w) => w.kind === 'staleParamRef')

    return (
        <Shell title={undo ? `Undo the last update to ${spec.name}` : `Review changes to ${spec.name}`} onClose={close} wide>
            <div className="p-6 space-y-5">
                {error && <ErrorBox message={error} />}
                {undo && (
                    <p className="text-sm text-gray-600 dark:text-slate-400">
                        This puts back the content the last update replaced
                        {spec.previousContentAt ? ` on ${new Date(spec.previousContentAt).toLocaleString()}` : ''}. Operations are
                        matched again, so configuration moves back with them.
                    </p>
                )}
                {notice && (
                    <div className="bg-amber-50 dark:bg-amber-900/20 border border-amber-200 dark:border-amber-700 rounded-lg p-3 text-sm text-amber-800 dark:text-amber-300">
                        {notice}
                    </div>
                )}

                <div className="flex flex-wrap items-center gap-2 text-sm">
                    <span className="text-gray-500 dark:text-slate-400">Version</span>
                    <code className="bg-gray-100 dark:bg-slate-800 px-1 rounded">{preview.info.oldVersion || '—'}</code>
                    <ArrowRight className="w-4 h-4 text-gray-400" />
                    <code className="bg-gray-100 dark:bg-slate-800 px-1 rounded">{preview.info.newVersion || '—'}</code>
                    {preview.info.titleChanged && (
                        <span className="ml-3 text-gray-500 dark:text-slate-400">
                            Title “{preview.info.oldTitle}” → “{preview.info.newTitle}”
                        </span>
                    )}
                    {previewMutation.isPending && <RefreshCw className="w-4 h-4 ml-auto animate-spin text-gray-400" />}
                </div>

                <div className="flex flex-wrap gap-2">
                    {kindOrder.map((kind) => (
                        <span key={kind} className={clsx('px-2 py-1 rounded-full text-xs font-medium', kindStyles[kind])}>
                            {s[kind]} {kind}
                        </span>
                    ))}
                    {s.ambiguous > 0 && (
                        <span className="px-2 py-1 rounded-full text-xs font-medium bg-orange-100 text-orange-700 dark:bg-orange-900/40 dark:text-orange-300">
                            {s.ambiguous} ambiguous
                        </span>
                    )}
                </div>

                {mostlyRemoved && (
                    <Warning>
                        More than half of the current operations are not in the new content. Check that this is the right document
                        for this spec.
                    </Warning>
                )}

                {specWarnings.map((w, i) => (
                    <Warning key={`spec-warning-${i}`}>{w.message}</Warning>
                ))}

                {preview.ambiguous.length > 0 && (
                    <div className="border border-orange-200 dark:border-orange-800 rounded-lg p-4 space-y-3">
                        <p className="text-sm font-medium text-orange-800 dark:text-orange-300">
                            These operations could be matched in more than one way, so none of them was matched. Use “Match to…” on a
                            removed operation to pair it, or leave them as removed and added.
                        </p>
                        {preview.ambiguous.map((g, i) => (
                            <div key={i} className="text-sm font-mono text-gray-700 dark:text-slate-300">
                                {g.old.map(opLabel).join(', ')} <span className="text-gray-400">↔</span> {g.new.map(opLabel).join(', ')}
                            </div>
                        ))}
                        <label className="flex items-center gap-2 text-sm text-gray-700 dark:text-slate-300">
                            <input type="checkbox" checked={acceptAmbiguous} onChange={(e) => setAcceptAmbiguous(e.target.checked)} />
                            Leave the rest as removed and added
                        </label>
                    </div>
                )}

                <div className="border border-gray-200 dark:border-slate-800 rounded-lg divide-y divide-gray-100 dark:divide-slate-800">
                    {grouped.map(({ kind, entries }) => {
                        if (entries.length === 0) return null
                        if (kind === 'unchanged' && !showUnchanged) {
                            return (
                                <button
                                    key={kind}
                                    onClick={() => setShowUnchanged(true)}
                                    className="w-full px-4 py-3 text-left text-sm text-gray-500 dark:text-slate-400 hover:bg-gray-50 dark:hover:bg-slate-800"
                                >
                                    Show {entries.length} unchanged operation{entries.length === 1 ? '' : 's'}
                                </button>
                            )
                        }
                        return entries.map((e) => (
                            <EntryRow
                                key={`${e.kind}-${e.old?.id ?? ''}-${e.new?.id ?? ''}`}
                                entry={e}
                                warnings={e.new ? warnings.filter((w) => w.newId === e.new!.id) : []}
                                added={added}
                                busy={previewMutation.isPending}
                                onReject={rejectRename}
                                onUnpair={unpair}
                                onPair={pair}
                            />
                        ))
                    })}
                    {[...rejected].map((id) => {
                        const removed = preview.operations.find((e) => e.kind === 'removed' && e.old?.id === id)
                        if (!removed) return null
                        return (
                            <div key={`rejected-${id}`} className="px-4 py-2 text-xs text-gray-500 dark:text-slate-400 flex items-center gap-2">
                                Automatic match turned off for {opLabel(removed.old)}.
                                <button className="underline" onClick={() => undoReject(id)} disabled={previewMutation.isPending}>
                                    Undo
                                </button>
                            </div>
                        )
                    })}
                </div>

                {preview.keptOrphans.length > 0 && (
                    <p className="text-sm text-gray-500 dark:text-slate-400">
                        {preview.keptOrphans.length} orphaned operation{preview.keptOrphans.length === 1 ? '' : 's'} stay orphaned.
                    </p>
                )}

                {s.removed > 0 && (
                    <fieldset className="space-y-2">
                        <legend className="text-sm font-medium text-gray-700 dark:text-slate-300 mb-1">Removed operations</legend>
                        <label className="flex items-start gap-2 text-sm text-gray-700 dark:text-slate-300">
                            <input type="radio" checked={removedPolicy === 'orphan'} onChange={() => setRemovedPolicy('orphan')} className="mt-1" />
                            <span>Keep their configuration as orphaned operations, to reattach or delete later</span>
                        </label>
                        <label className="flex items-start gap-2 text-sm text-gray-700 dark:text-slate-300">
                            <input type="radio" checked={removedPolicy === 'delete'} onChange={() => setRemovedPolicy('delete')} className="mt-1" />
                            <span>
                                Delete them with their configuration
                                {lostSomething && <span className="text-red-600 dark:text-red-400"> ({describeAttached(preview.lost)} will be deleted)</span>}
                            </span>
                        </label>
                    </fieldset>
                )}

                {staleParams.length > 0 && (
                    <label className="flex items-start gap-2 text-sm text-gray-700 dark:text-slate-300">
                        <input type="checkbox" checked={rewritePathParams} onChange={(e) => setRewritePathParams(e.target.checked)} className="mt-1" />
                        <span>
                            Rewrite renamed path parameters in conditions, templates, collection rules, validation rules and signature
                            settings of {staleParams.length === 1 ? 'that operation' : `those ${staleParams.length} operations`}. Spec-level
                            items and script source are left as they are.
                        </span>
                    </label>
                )}

                <label className="flex items-start gap-2 text-sm text-gray-700 dark:text-slate-300">
                    <input type="checkbox" checked={updateInfo} onChange={(e) => setUpdateInfo(e.target.checked)} className="mt-1" />
                    <span>Take the version from the new document, and the name and description unless you changed them</span>
                </label>

                <div className="flex items-center justify-end gap-4 pt-4 border-t border-gray-200 dark:border-slate-800">
                    {!hasChanges(s, preview) && <span className="text-sm text-gray-500 dark:text-slate-400 mr-auto">No changes</span>}
                    <button
                        onClick={() => {
                            setPreview(null)
                            setOverrides({})
                            setNotice('')
                        }}
                        disabled={applyMutation.isPending}
                        className="px-4 py-2 text-gray-700 dark:text-slate-300 hover:bg-gray-100 dark:hover:bg-slate-800 rounded-lg"
                    >
                        Back
                    </button>
                    <button
                        onClick={() => applyMutation.mutate()}
                        disabled={!canApply}
                        className="px-4 py-2 bg-primary-600 text-white rounded-lg hover:bg-primary-700 disabled:opacity-50 disabled:cursor-not-allowed"
                    >
                        {applyMutation.isPending ? 'Applying…' : 'Apply changes'}
                    </button>
                </div>
            </div>
        </Shell>
    )
}

function EntryRow({
    entry: e,
    warnings,
    added,
    busy,
    onReject,
    onUnpair,
    onPair,
}: {
    entry: ReimportEntry
    warnings: ReimportWarning[]
    added: ReimportRef[]
    busy: boolean
    onReject: (oldId: string) => void
    onUnpair: (oldId: string) => void
    onPair: (oldId: string, target: ReimportRef) => void
}) {
    const ordered =
        e.kind === 'removed' && e.old
            ? [...added].sort((a, b) => Number(b.method === e.old!.method) - Number(a.method === e.old!.method))
            : []
    const configured = describeAttached(e.attached) !== 'no configuration'
    return (
        <div className="px-4 py-3 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
                <span className={clsx('px-2 py-0.5 rounded text-xs font-medium', kindStyles[e.kind])}>{e.kind}</span>
                {e.kind === 'renamed' || (e.old && e.new && e.old.id !== e.new.id) ? (
                    <span className="font-mono text-sm text-gray-900 dark:text-slate-100">
                        {opLabel(e.old)} <span className="text-gray-400">→</span> {opLabel(e.new)}
                    </span>
                ) : (
                    <span className="font-mono text-sm text-gray-900 dark:text-slate-100">{opLabel(e.new ?? e.old)}</span>
                )}
                {e.old?.orphan && <span className="text-xs text-gray-500 dark:text-slate-400">(was orphaned)</span>}
                {e.how && howLabels[e.how] && <span className="text-xs text-gray-500 dark:text-slate-400">{howLabels[e.how]}</span>}
                <span className="ml-auto flex items-center gap-2">
                    {e.kind === 'renamed' && e.how !== 'manual' && e.old && (
                        <button className="text-xs text-primary-600 hover:underline" disabled={busy} onClick={() => onReject(e.old!.id)}>
                            Not a rename
                        </button>
                    )}
                    {e.kind === 'renamed' && e.how === 'manual' && e.old && (
                        <button className="text-xs text-primary-600 hover:underline" disabled={busy} onClick={() => onUnpair(e.old!.id)}>
                            Unpair
                        </button>
                    )}
                    {e.kind === 'removed' && e.old && ordered.length > 0 && (
                        <select
                            value=""
                            disabled={busy}
                            onChange={(ev) => {
                                const target = ordered.find((r) => r.id === ev.target.value)
                                if (target) onPair(e.old!.id, target)
                            }}
                            className="text-xs border border-gray-300 dark:border-slate-600 rounded px-2 py-1 bg-white dark:bg-slate-800 text-gray-700 dark:text-slate-200"
                        >
                            <option value="">Match to…</option>
                            {ordered.map((r) => (
                                <option key={r.id} value={r.id}>
                                    {opLabel(r)}
                                </option>
                            ))}
                        </select>
                    )}
                </span>
            </div>
            {e.old && e.kind !== 'added' && (
                <p className={clsx('text-xs', e.kind === 'removed' && configured ? 'text-red-600 dark:text-red-400' : 'text-gray-500 dark:text-slate-400')}>
                    {describeAttached(e.attached)}
                </p>
            )}
            {e.changes && e.changes.length > 0 && (
                <p className="text-xs text-gray-500 dark:text-slate-400">Changed: {e.changes.map((c) => changeLabels[c] ?? c).join(', ')}</p>
            )}
            {warnings.map((w, i) => (
                <div key={i} className="text-xs text-amber-700 dark:text-amber-400 flex items-start gap-1">
                    <AlertTriangle className="w-3 h-3 mt-0.5 flex-shrink-0" />
                    <div>
                        <p>{w.message}</p>
                        {w.refs && w.refs.length > 0 && (
                            <p className="text-gray-500 dark:text-slate-400">
                                {w.refs
                                    .map((r) => `${refTypeLabels[r.type] ?? r.type}${r.name ? ` “${r.name}”` : ''}${r.spec ? ' (spec-level)' : ''}`)
                                    .join(', ')}
                            </p>
                        )}
                    </div>
                </div>
            ))}
        </div>
    )
}

function Shell({ title, onClose, wide, children }: { title: string; onClose: () => void; wide?: boolean; children: React.ReactNode }) {
    return (
        <div className="fixed inset-0 bg-black/50 flex items-center justify-center z-50">
            <div className={clsx('bg-white dark:bg-slate-900 rounded-xl shadow-xl w-full mx-4 max-h-[90vh] overflow-y-auto', wide ? 'max-w-4xl' : 'max-w-2xl')}>
                <div className="flex items-center justify-between p-6 border-b border-gray-200 dark:border-slate-800">
                    <h2 className="text-xl font-semibold text-gray-900 dark:text-slate-100">{title}</h2>
                    <button
                        onClick={onClose}
                        className="p-2 text-gray-400 hover:text-gray-600 dark:hover:text-slate-300 rounded-lg hover:bg-gray-100 dark:hover:bg-slate-800"
                    >
                        <X className="w-5 h-5" />
                    </button>
                </div>
                {children}
            </div>
        </div>
    )
}

function ErrorBox({ message }: { message: string }) {
    return (
        <div className="bg-red-50 dark:bg-red-900/20 border border-red-200 dark:border-red-700 rounded-lg p-4 flex items-start">
            <AlertCircle className="w-5 h-5 text-red-600 dark:text-red-400 mr-3 flex-shrink-0 mt-0.5" />
            <p className="text-red-700 dark:text-red-400">{message}</p>
        </div>
    )
}

function Warning({ children }: { children: React.ReactNode }) {
    return (
        <div className="bg-amber-50 dark:bg-amber-900/20 border border-amber-200 dark:border-amber-700 rounded-lg p-3 flex items-start gap-2 text-sm text-amber-800 dark:text-amber-300">
            <AlertTriangle className="w-4 h-4 mt-0.5 flex-shrink-0" />
            <span>{children}</span>
        </div>
    )
}
