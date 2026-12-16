/**
 * One state machine: its definition (the table editor and the checks), its
 * live instances and its bindings. Save sends the draft with the revision it
 * was loaded at.
 */
import { Suspense, lazy, useCallback, useEffect, useRef, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, Download, Loader2, Network, Redo2, Save, Table2, Undo2, Upload, Workflow } from 'lucide-react'
import clsx from 'clsx'
import { stateMachinesApi } from '../../services/api'
import type { StateMachine } from '../../types'
import InstanceBrowser from './InstanceBrowser'
import LintPanel, { useLint } from './LintPanel'
import MachineTableEditor from './MachineTableEditor'
import Inspector from './designer/Inspector'
import SimulatorDrawer from './designer/SimulatorDrawer'
import { removedLiveStates } from './model/commands'
import { exportFileName, exportMachine, importInto, parseMachine } from './model/io'
import type { Overlays } from './model/toFlow'
import { useDesigner, useDirty } from './store'
import { Card, primaryBtn, smallBtn } from './ui'

type Tab = 'definition' | 'instances' | 'bindings'
type View = 'diagram' | 'table'

// React Flow is loaded only when the diagram is shown.
const Canvas = lazy(() => import('./designer/Canvas'))

function scopeLabel(b: { specId?: string; operationId?: string; responseConfigId?: string }) {
    if (b.responseConfigId) return 'response'
    if (b.operationId) return 'operation'
    return 'spec'
}

function MachineBindings({ m }: { m: StateMachine }) {
    const q = useQuery({ queryKey: ['smBindings', m.id], queryFn: () => stateMachinesApi.bindings(m.id) })
    return (
        <Card title="Bindings" className="mt-4">
            {q.isLoading && <Loader2 className="w-4 h-4 animate-spin text-gray-400" />}
            {q.data && q.data.length === 0 && (
                <p className="text-sm text-gray-400 dark:text-slate-500">
                    Nothing uses this machine yet. Add a binding on the spec page, an operation, or a response config.
                </p>
            )}
            {q.data && q.data.length > 0 && (
                <div className="overflow-x-auto">
                <table className="w-full min-w-[32rem] text-xs">
                    <thead>
                        <tr className="text-left text-gray-500 dark:text-slate-400">
                            <th className="pb-1 font-medium">Name</th>
                            <th className="pb-1 font-medium">On</th>
                            <th className="pb-1 font-medium">Mode</th>
                            <th className="pb-1 font-medium">Event</th>
                            <th className="pb-1 font-medium">Output</th>
                        </tr>
                    </thead>
                    <tbody className="divide-y divide-gray-100 dark:divide-slate-800">
                        {q.data.map((b) => (
                            <tr key={b.id}>
                                <td className="py-1 font-mono">{b.name}</td>
                                <td className="py-1">
                                    {b.operationId
                                        ? <Link className="text-indigo-600 hover:underline" to={`/operations/${b.operationId}`}>{scopeLabel(b)}</Link>
                                        : b.responseConfigId
                                            ? <Link className="text-indigo-600 hover:underline" to={`/responses/${b.responseConfigId}/edit`}>{scopeLabel(b)}</Link>
                                            : scopeLabel(b)}
                                </td>
                                <td className="py-1">{b.mode}</td>
                                <td className="py-1 font-mono">{b.mode === 'event' ? (b.event?.sourceType === 'literal' ? b.event.sourceKey : `${b.event?.sourceType}:${b.event?.sourceKey}`) : '—'}</td>
                                <td className="py-1 font-mono">{`.State.${b.outputKey}`}</td>
                            </tr>
                        ))}
                    </tbody>
                </table>
                </div>
            )}
        </Card>
    )
}

export default function MachinePage() {
    const { specId, machineId } = useParams<{ specId: string; machineId: string }>()
    const navigate = useNavigate()
    const queryClient = useQueryClient()
    const [tab, setTab] = useState<Tab>('definition')
    const [view, setView] = useState<View>(() => (localStorage.getItem('sm.view') === 'table' ? 'table' : 'diagram'))
    const chooseView = (v: View) => { setView(v); localStorage.setItem('sm.view', v) }
    // The transition just drawn on the canvas: the inspector focuses its event.
    const [focusFor, setFocusFor] = useState('')
    const selectionKey = useDesigner((s) => (s.selection?.kind === 'transition' ? s.selection.id : ''))

    const q = useQuery({ queryKey: ['stateMachine', machineId], queryFn: () => stateMachinesApi.get(machineId!) })
    const { draft, saved, baseRev, load, reset, undo, redo, saved_, history, apply, select } = useDesigner()
    // The simulator's current state and path, drawn on the diagram.
    const [active, setActive] = useState<Overlays['active']>()
    const onPath = useCallback((p: Overlays['active'] | undefined) => setActive(p), [])
    const fileInput = useRef<HTMLInputElement>(null)
    const [ioMessage, setIoMessage] = useState<{ error: boolean; text: string } | null>(null)
    const dirty = useDirty()
    const lint = useLint(draft)
    const summary = useQuery({
        queryKey: ['smSummary', machineId, ''],
        queryFn: () => stateMachinesApi.summary(machineId!),
        retry: false,
        refetchInterval: () => (document.visibilityState === 'visible' ? 5000 : false),
    })

    useEffect(() => reset, [reset])

    // Load the machine into the designer when it is first read (or reloaded
    // after a conflict), not on every refetch, so edits are kept.
    useEffect(() => {
        if (q.data && (!saved || saved.id !== q.data.id)) load(q.data)
    }, [q.data, saved, load])

    const save = useMutation({
        mutationFn: (m: StateMachine) => stateMachinesApi.update(m.id, m, baseRev),
        onSuccess: (m, sent) => {
            saved_(m, sent)
            queryClient.setQueryData(['stateMachine', m.id], m)
            queryClient.invalidateQueries({ queryKey: ['stateMachines', m.specId] })
        },
    })

    const hasErrors = lint.problems.some((p) => p.severity === 'error')
    const canSave = !!draft && dirty && !hasErrors && !lint.pending && !save.isPending
    const doSave = useCallback(() => {
        if (!draft || !saved || !canSave) return
        const lost = removedLiveStates(saved, draft, summary.data?.counts ?? {})
        if (lost.length > 0 && !window.confirm(
            `Live instances are in states this change removes: ${lost.map((l) => `${l.state} (${l.count})`).join(', ')}. ` +
            'They will stay there and take no more events until set to another state. Save anyway?')) return
        save.mutate(draft)
    }, [draft, saved, canSave, summary.data, save])

    // Keyboard: undo, redo, save. Typing in a field keeps the browser's own undo.
    useEffect(() => {
        const onKey = (e: KeyboardEvent) => {
            if (!(e.metaKey || e.ctrlKey)) return
            const k = e.key.toLowerCase()
            if (k === 's') { e.preventDefault(); doSave(); return }
            const t = e.target as HTMLElement
            if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.isContentEditable)) return
            if (k === 'z' && e.shiftKey) { e.preventDefault(); redo() }
            else if (k === 'z') { e.preventDefault(); undo() }
            else if (k === 'y') { e.preventDefault(); redo() }
        }
        window.addEventListener('keydown', onKey)
        return () => window.removeEventListener('keydown', onKey)
    }, [doSave, undo, redo])

    // Leaving with unsaved changes.
    useEffect(() => {
        if (!dirty) return
        const onUnload = (e: BeforeUnloadEvent) => { e.preventDefault(); e.returnValue = '' }
        window.addEventListener('beforeunload', onUnload)
        return () => window.removeEventListener('beforeunload', onUnload)
    }, [dirty])

    const doExport = () => {
        if (!draft) return
        const url = URL.createObjectURL(new Blob([exportMachine(draft)], { type: 'application/json' }))
        const a = document.createElement('a')
        a.href = url
        a.download = exportFileName(draft)
        a.click()
        URL.revokeObjectURL(url)
    }
    const doImport = async (file: File) => {
        let text: string
        try {
            text = await file.text()
        } catch (e) {
            setIoMessage({ error: true, text: `${file.name} could not be read: ${(e as Error).message}` })
            return
        }
        const r = parseMachine(text)
        if ('error' in r) { setIoMessage({ error: true, text: `${file.name}: ${r.error}` }); return }
        apply((d) => importInto(d, r.definition))
        select(null)
        setIoMessage({ error: false, text: `Imported ${file.name}. Check it and save, or undo to go back.` })
    }

    const back = () => {
        if (dirty && !window.confirm('Leave without saving your changes?')) return
        navigate(`/specs/${specId}`)
    }

    if (q.isLoading) {
        return <div className="p-4 sm:p-8"><Loader2 className="w-5 h-5 animate-spin text-gray-400" /></div>
    }
    if (q.error) {
        return (
            <div className="p-4 sm:p-8">
                <p className="text-red-600">{(q.error as Error).message}</p>
                <Link to={`/specs/${specId}`} className="text-indigo-600 hover:underline text-sm">Back to the spec</Link>
            </div>
        )
    }
    if (!draft || !saved) return null

    return (
        <div className="p-4 sm:p-8">
            <button type="button" onClick={back} className="flex items-center gap-1 text-sm text-gray-500 hover:text-gray-700 dark:text-slate-400 mb-3">
                <ArrowLeft className="w-4 h-4" /> Back to the spec
            </button>
            <div className="flex items-center gap-3 flex-wrap">
                <Workflow className="w-6 h-6 text-indigo-500" />
                <h1 className="text-2xl font-bold text-gray-900 dark:text-slate-100 font-mono min-w-0 break-all">{saved.name}</h1>
                {!saved.enabled && <span className="text-xs px-1.5 py-0.5 rounded bg-gray-100 dark:bg-slate-800 text-gray-500">disabled</span>}
                {dirty && <span className="text-xs text-amber-600 dark:text-amber-400">unsaved changes</span>}
                <div className="ml-auto flex items-center gap-2 flex-wrap">
                    <button type="button" className={smallBtn} onClick={undo} disabled={history.past.length === 0} title="Undo (⌘Z)">
                        <Undo2 className="w-3.5 h-3.5" />
                    </button>
                    <button type="button" className={smallBtn} onClick={redo} disabled={history.future.length === 0} title="Redo (⇧⌘Z)">
                        <Redo2 className="w-3.5 h-3.5" />
                    </button>
                    <button type="button" className={smallBtn} onClick={doExport} title="Download the definition, with unsaved changes, as JSON">
                        <Download className="w-3.5 h-3.5" /> Export
                    </button>
                    <button type="button" className={smallBtn} onClick={() => fileInput.current?.click()} title="Replace the definition with one from a file">
                        <Upload className="w-3.5 h-3.5" /> Import
                    </button>
                    <input ref={fileInput} type="file" accept=".json,application/json" className="hidden" aria-label="Import a definition"
                        onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ''; if (f) void doImport(f) }} />
                    {dirty && (
                        <button type="button" className={smallBtn} onClick={() => { if (window.confirm('Discard your changes?')) load(saved) }}>
                            Discard
                        </button>
                    )}
                    <button type="button" className={primaryBtn} onClick={doSave} disabled={!canSave}
                        title={hasErrors ? 'Fix the errors under Checks first' : 'Save (⌘S)'}>
                        {save.isPending ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Save className="w-3.5 h-3.5" />} Save
                    </button>
                </div>
            </div>
            {save.error && <p className="mt-2 text-sm text-red-600">{(save.error as Error).message}</p>}
            {ioMessage && (
                <p className={clsx('mt-2 text-sm', ioMessage.error ? 'text-red-600' : 'text-emerald-700 dark:text-emerald-400')}>
                    {ioMessage.text}
                    <button type="button" className="ml-2 text-xs text-gray-400 hover:text-gray-600" onClick={() => setIoMessage(null)}>dismiss</button>
                </p>
            )}

            <div className="mt-4 border-b border-gray-200 dark:border-slate-800 flex gap-4 text-sm">
                {(['definition', 'instances', 'bindings'] as Tab[]).map((t) => (
                    <button key={t} type="button" onClick={() => setTab(t)}
                        className={clsx('pb-2 -mb-px border-b-2 capitalize',
                            tab === t ? 'border-indigo-600 text-indigo-700 dark:text-indigo-300 font-medium' : 'border-transparent text-gray-500 hover:text-gray-700 dark:text-slate-400')}>
                        {t}
                        {t === 'instances' && summary.data ? ` (${summary.data.total})` : ''}
                    </button>
                ))}
            </div>

            {tab === 'definition' && (
                <>
                    <div className="mt-4 inline-flex rounded-lg border border-gray-300 dark:border-slate-700 overflow-hidden text-xs">
                        {([['diagram', Network, 'Diagram'], ['table', Table2, 'Table']] as const).map(([v, Icon, label]) => (
                            <button key={v} type="button" onClick={() => chooseView(v)}
                                className={clsx('flex items-center gap-1 px-3 py-1.5',
                                    view === v ? 'bg-indigo-600 text-white' : 'bg-white dark:bg-slate-900 text-gray-600 dark:text-slate-300 hover:bg-gray-50 dark:hover:bg-slate-800')}>
                                <Icon className="w-3.5 h-3.5" /> {label}
                            </button>
                        ))}
                    </div>
                    <div className={clsx('grid grid-cols-1 gap-4 items-start', view === 'diagram' ? 'xl:grid-cols-[minmax(0,1fr)_22rem]' : 'xl:grid-cols-[minmax(0,1fr)_18rem]')}>
                        {view === 'table' ? (
                            <div className="min-w-0"><MachineTableEditor readOnly={false} problems={lint.problems} counts={summary.data?.counts} /></div>
                        ) : (
                            <div className="mt-4 min-w-0">
                                <Suspense fallback={<div className="h-[70vh] flex items-center justify-center"><Loader2 className="w-5 h-5 animate-spin text-gray-400" /></div>}>
                                    <Canvas problems={lint.problems} counts={summary.data?.counts} active={active} onTransitionDrawn={setFocusFor} />
                                </Suspense>
                                <p className="mt-2 text-xs text-gray-400 dark:text-slate-500">
                                    Drag from a state's edge to another state to add a transition, or onto empty canvas to add a state as well.
                                    Drag an arrow's end to move it. Select a state or an arrow and press Delete to remove it;
                                    arrow keys move a selected state, Escape clears the selection.
                                </p>
                                <SimulatorDrawer draft={draft} onPath={onPath}
                                    blocked={hasErrors ? 'Fix the errors under Checks to simulate.' : ''} />
                            </div>
                        )}
                        <div className="xl:sticky xl:top-4 mt-4 space-y-4 min-w-0">
                            {view === 'diagram' && (
                                <Inspector readOnly={false} counts={summary.data?.counts}
                                    focusEvent={!!focusFor && focusFor === selectionKey}
                                    onViewInstances={() => setTab('instances')} />
                            )}
                            <LintPanel lint={lint} />
                        </div>
                    </div>
                </>
            )}
            {tab === 'instances' && <InstanceBrowser m={saved} />}
            {tab === 'bindings' && <MachineBindings m={saved} />}
        </div>
    )
}
