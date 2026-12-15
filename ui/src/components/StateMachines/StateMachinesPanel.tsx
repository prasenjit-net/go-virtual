/**
 * Spec detail: the spec's state machines, with their state, binding and
 * live instance counts. New, Duplicate and Delete; the name opens the editor.
 */
import { useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Copy, Loader2, Plus, ToggleLeft, ToggleRight, Trash2, Workflow, X } from 'lucide-react'
import clsx from 'clsx'
import { stateMachinesApi } from '../../services/api'
import type { MachineVisibility, StateMachine } from '../../types'
import { duplicateMachine, freeName, newMachine } from './model/commands'
import { importInto, parseMachine, type MachineDefinition } from './model/io'
import { Card, inputCls, primaryBtn, smallBtn } from './ui'

const NAME_RE = /^[A-Za-z][A-Za-z0-9_.-]{0,63}$/

export function machinePath(specId: string, machineId: string) {
    return `/specs/${specId}/state-machines/${machineId}`
}

function MachineRow({ m, onDuplicate, onDelete }: {
    m: StateMachine
    onDuplicate: () => void
    onDelete: () => void
}) {
    const queryClient = useQueryClient()
    const bindings = useQuery({ queryKey: ['smBindings', m.id], queryFn: () => stateMachinesApi.bindings(m.id) })
    const summary = useQuery({
        queryKey: ['smSummary', m.id, ''],
        queryFn: () => stateMachinesApi.summary(m.id),
        retry: false,
    })
    const toggle = useMutation({
        mutationFn: () => stateMachinesApi.update(m.id, { ...m, enabled: !m.enabled }, m.rev),
        onSuccess: () => queryClient.invalidateQueries({ queryKey: ['stateMachines', m.specId] }),
    })
    return (
        <div className="py-2 flex items-center gap-3">
            <Workflow className="w-4 h-4 text-indigo-500 flex-shrink-0" />
            <div className="flex-1 min-w-0">
                <Link to={machinePath(m.specId, m.id)} className="font-mono text-sm font-medium text-indigo-700 dark:text-indigo-300 hover:underline">
                    {m.name}
                </Link>
                {m.description && <p className="text-xs text-gray-500 dark:text-slate-400 truncate">{m.description}</p>}
            </div>
            <span className="text-xs text-gray-500 dark:text-slate-400 whitespace-nowrap">
                {m.states.length} state{m.states.length === 1 ? '' : 's'}
            </span>
            <span className="text-xs text-gray-500 dark:text-slate-400 whitespace-nowrap">
                {bindings.data ? `${bindings.data.length} binding${bindings.data.length === 1 ? '' : 's'}` : '…'}
            </span>
            <span className="text-xs text-gray-500 dark:text-slate-400 whitespace-nowrap" title="Live instances">
                {summary.data ? `${summary.data.total} live` : summary.isError ? '—' : '…'}
            </span>
            <span className={clsx('text-xs px-1.5 py-0.5 rounded-full',
                m.visibility === 'global'
                    ? 'bg-amber-100 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300'
                    : 'bg-gray-100 text-gray-600 dark:bg-slate-800 dark:text-slate-300')}>
                {m.visibility}
            </span>
            <button
                type="button"
                title={m.enabled ? 'Enabled: click to disable' : 'Disabled: click to enable'}
                onClick={() => toggle.mutate()}
                className={m.enabled ? 'text-green-500 hover:text-green-600' : 'text-gray-300 dark:text-slate-600 hover:text-gray-400'}
            >
                {m.enabled ? <ToggleRight className="w-4 h-4" /> : <ToggleLeft className="w-4 h-4" />}
            </button>
            <button type="button" title="Duplicate" onClick={onDuplicate} className="p-1 text-gray-400 hover:text-indigo-600 rounded">
                <Copy className="w-3.5 h-3.5" />
            </button>
            <button type="button" title="Delete" onClick={onDelete} className="p-1 text-gray-400 hover:text-red-500 rounded">
                <Trash2 className="w-3.5 h-3.5" />
            </button>
        </div>
    )
}

function NewMachineModal({ specId, taken, onClose }: { specId: string; taken: string[]; onClose: () => void }) {
    const navigate = useNavigate()
    const queryClient = useQueryClient()
    const [name, setName] = useState('')
    const [visibility, setVisibility] = useState<MachineVisibility>('session')
    // A definition read from a file, to start from instead of an empty machine.
    const [fromFile, setFromFile] = useState<{ file: string; def: MachineDefinition } | null>(null)
    const [fileError, setFileError] = useState('')
    const readFile = async (f: File) => {
        let text: string
        try {
            text = await f.text()
        } catch (e) {
            setFileError(`${f.name} could not be read: ${(e as Error).message}`)
            setFromFile(null)
            return
        }
        const r = parseMachine(text)
        if ('error' in r) { setFileError(r.error); setFromFile(null); return }
        setFileError('')
        setFromFile({ file: f.name, def: r.definition })
        setVisibility(r.definition.visibility)
        if (!name.trim() && r.definition.name) setName(freeName(r.definition.name, taken))
    }
    const create = useMutation({
        mutationFn: () => {
            const base = newMachine(specId, name.trim(), visibility)
            const m = fromFile ? { ...importInto(base, fromFile.def), visibility } : base
            return stateMachinesApi.create(specId, m)
        },
        onSuccess: (m) => {
            queryClient.invalidateQueries({ queryKey: ['stateMachines', specId] })
            navigate(machinePath(specId, m.id))
        },
    })
    const nameError = !name.trim() ? '' : !NAME_RE.test(name.trim())
        ? "Start with a letter; use letters, digits, '_', '.' and '-'."
        : taken.includes(name.trim()) ? 'The spec already has a machine with this name.' : ''
    return (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 backdrop-blur-sm p-4">
            <div className="bg-white dark:bg-slate-800 rounded-xl shadow-2xl w-full max-w-md border border-gray-200 dark:border-slate-700">
                <div className="flex items-center justify-between px-5 py-4 border-b border-gray-200 dark:border-slate-700">
                    <h2 className="text-base font-semibold text-gray-900 dark:text-white">New state machine</h2>
                    <button onClick={onClose} className="p-1 text-gray-400 hover:text-gray-600"><X className="w-4 h-4" /></button>
                </div>
                <div className="px-5 py-4 space-y-4">
                    <div>
                        <label className="block text-sm font-medium text-gray-700 dark:text-slate-300 mb-1">Name</label>
                        <input autoFocus value={name} onChange={(e) => setName(e.target.value)} placeholder="order" className={clsx(inputCls, 'w-full')} />
                        {nameError && <p className="text-xs text-red-500 mt-1">{nameError}</p>}
                    </div>
                    <div>
                        <label className="block text-sm font-medium text-gray-700 dark:text-slate-300 mb-1">Instances are kept</label>
                        <div className="space-y-1 text-sm text-gray-700 dark:text-slate-300">
                            <label className="flex items-start gap-2">
                                <input type="radio" checked={visibility === 'session'} onChange={() => setVisibility('session')} className="mt-1" />
                                <span><b>Per session</b>: each client sees its own instances. Needs the session header.</span>
                            </label>
                            <label className="flex items-start gap-2">
                                <input type="radio" checked={visibility === 'global'} onChange={() => setVisibility('global')} className="mt-1" />
                                <span><b>Global</b>: every client sees the same instances.</span>
                            </label>
                        </div>
                    </div>
                    <div>
                        <label className="block text-sm font-medium text-gray-700 dark:text-slate-300 mb-1">Start from a file (optional)</label>
                        <input type="file" accept=".json,application/json" aria-label="Definition file"
                            className="block w-full text-xs text-gray-600 dark:text-slate-300 file:mr-2 file:px-2 file:py-1 file:rounded file:border file:border-gray-300 dark:file:border-slate-600 file:bg-white dark:file:bg-slate-900 file:text-xs"
                            onChange={(e) => { const f = e.target.files?.[0]; if (f) void readFile(f); else setFromFile(null) }} />
                        {fromFile && (
                            <p className="text-xs text-gray-500 dark:text-slate-400 mt-1">
                                {fromFile.def.states.length} states, {fromFile.def.transitions.length} transitions from {fromFile.file}.
                                The checks run when the machine opens.
                            </p>
                        )}
                        {fileError && <p className="text-xs text-red-500 mt-1">{fileError}</p>}
                    </div>
                    {create.error && <p className="text-sm text-red-600">{(create.error as Error).message}</p>}
                </div>
                <div className="px-5 py-3 border-t border-gray-200 dark:border-slate-700 flex justify-end gap-2">
                    <button onClick={onClose} className={smallBtn}>Cancel</button>
                    <button onClick={() => create.mutate()} disabled={!name.trim() || !!nameError || create.isPending} className={primaryBtn}>
                        {create.isPending && <Loader2 className="w-3.5 h-3.5 animate-spin" />} Create
                    </button>
                </div>
            </div>
        </div>
    )
}

function DeleteMachineModal({ m, onClose }: { m: StateMachine; onClose: () => void }) {
    const queryClient = useQueryClient()
    const bindings = useQuery({ queryKey: ['smBindings', m.id], queryFn: () => stateMachinesApi.bindings(m.id) })
    const summary = useQuery({ queryKey: ['smSummary', m.id, ''], queryFn: () => stateMachinesApi.summary(m.id), retry: false })
    const del = useMutation({
        mutationFn: () => stateMachinesApi.delete(m.id, m.rev),
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: ['stateMachines', m.specId] })
            queryClient.invalidateQueries({ queryKey: ['stateBindings'] })
            onClose()
        },
    })
    const n = bindings.data?.length ?? 0
    const live = summary.data?.total ?? 0
    return (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 backdrop-blur-sm p-4">
            <div className="bg-white dark:bg-slate-800 rounded-xl shadow-2xl w-full max-w-md border border-gray-200 dark:border-slate-700">
                <div className="px-5 py-4 border-b border-gray-200 dark:border-slate-700">
                    <h2 className="text-base font-semibold text-gray-900 dark:text-white">Delete {m.name}?</h2>
                </div>
                <div className="px-5 py-4 text-sm text-gray-700 dark:text-slate-300 space-y-2">
                    <p>This also deletes:</p>
                    <ul className="list-disc ml-5">
                        <li>{n} binding{n === 1 ? '' : 's'}{bindings.data && n > 0 ? `: ${bindings.data.map((b) => b.name).join(', ')}` : ''}</li>
                        <li>{live} live instance{live === 1 ? '' : 's'}</li>
                    </ul>
                    {del.error && <p className="text-red-600">{(del.error as Error).message}</p>}
                </div>
                <div className="px-5 py-3 border-t border-gray-200 dark:border-slate-700 flex justify-end gap-2">
                    <button onClick={onClose} className={smallBtn}>Cancel</button>
                    <button onClick={() => del.mutate()} disabled={del.isPending}
                        className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium rounded-lg bg-red-600 hover:bg-red-700 text-white disabled:opacity-50">
                        {del.isPending && <Loader2 className="w-3.5 h-3.5 animate-spin" />} Delete
                    </button>
                </div>
            </div>
        </div>
    )
}

export default function StateMachinesPanel({ specId }: { specId: string }) {
    const queryClient = useQueryClient()
    const navigate = useNavigate()
    const [creating, setCreating] = useState(false)
    const [deleting, setDeleting] = useState<StateMachine | null>(null)
    const { data: machines = [], isLoading } = useQuery({
        queryKey: ['stateMachines', specId],
        queryFn: () => stateMachinesApi.listBySpec(specId),
    })
    const duplicate = useMutation({
        mutationFn: (m: StateMachine) => stateMachinesApi.create(specId, duplicateMachine(m, machines.map((x) => x.name))),
        onSuccess: (m) => {
            queryClient.invalidateQueries({ queryKey: ['stateMachines', specId] })
            navigate(machinePath(specId, m.id))
        },
    })
    const sorted = [...machines].sort((a, b) => a.name.localeCompare(b.name))

    return (
        <Card
            className="mt-6"
            icon={<Workflow className="w-4 h-4 text-indigo-500" />}
            title={<>State Machines {machines.length > 0 && <span className="ml-1 text-xs px-1.5 py-0.5 rounded-full bg-indigo-100 dark:bg-indigo-900/30 text-indigo-700 dark:text-indigo-300">{machines.length}</span>}</>}
            actions={<button type="button" onClick={() => setCreating(true)} className={primaryBtn}><Plus className="w-3.5 h-3.5" /> New Machine</button>}
        >
            {isLoading && <div className="flex items-center gap-2 text-sm text-gray-400"><Loader2 className="w-4 h-4 animate-spin" /> Loading…</div>}
            {!isLoading && sorted.length === 0 && (
                <div className="py-6 text-center">
                    <Workflow className="w-8 h-8 text-gray-200 dark:text-slate-700 mx-auto mb-2" />
                    <p className="text-sm text-gray-400 dark:text-slate-500">No state machines yet</p>
                    <p className="text-xs text-gray-400 dark:text-slate-500 mt-1">
                        A machine keeps the state of things like orders across requests. Bind it to operations below to send events, then
                        use <code className="font-mono">{'{{.State.<outputKey>.state}}'}</code> in responses.
                    </p>
                </div>
            )}
            {sorted.length > 0 && (
                <div className="divide-y divide-gray-100 dark:divide-slate-800">
                    {sorted.map((m) => (
                        <MachineRow key={m.id} m={m} onDuplicate={() => duplicate.mutate(m)} onDelete={() => setDeleting(m)} />
                    ))}
                </div>
            )}
            {duplicate.error && <p className="text-sm text-red-600 mt-2">{(duplicate.error as Error).message}</p>}
            {creating && <NewMachineModal specId={specId} taken={machines.map((m) => m.name)} onClose={() => setCreating(false)} />}
            {deleting && <DeleteMachineModal m={deleting} onClose={() => setDeleting(null)} />}
        </Card>
    )
}
