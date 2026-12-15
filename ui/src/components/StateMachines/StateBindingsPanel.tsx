/**
 * State machine bindings on a spec, an operation or a response config: send
 * an event to an instance, or read one, on each matching request. The result
 * is in templates as {{.State.<outputKey>.*}} and in conditions as source
 * "state".
 */
import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Edit2, Loader2, Plus, ToggleLeft, ToggleRight, Trash2, Workflow, X } from 'lucide-react'
import clsx from 'clsx'
import { operationsApi, stateBindingsApi, stateMachinesApi, type StateBindingTarget } from '../../services/api'
import ConditionEditor from '../shared/ConditionEditor'
import type {
    FieldMappingRule, Operation, StateBindingInput, StateBindingMode, StateMachine, StateMachineBinding,
} from '../../types'
import { ANY, eventNames } from './model/commands'
import { Card, inputCls, primaryBtn, smallBtn } from './ui'

type Props =
    | { scope: 'spec'; specId: string }
    | { scope: 'operation'; operationId: string; specId?: string }
    | { scope: 'response'; operationId: string; responseId: string; specId?: string }

const IDENT_RE = /^[A-Za-z_][A-Za-z0-9_]*$/

const SOURCES: { value: FieldMappingRule['sourceType']; label: string }[] = [
    { value: 'path', label: 'path param' },
    { value: 'query', label: 'query param' },
    { value: 'header', label: 'header' },
    { value: 'body', label: 'body (JSON path)' },
    { value: 'session', label: 'session value' },
    { value: 'literal', label: 'literal' },
    { value: 'script', label: 'script output' },
    { value: 'collection', label: 'collection output' },
    { value: 'validation', label: 'validation output' },
]

const SCOPE_HINT: Record<Props['scope'], string> = {
    spec: 'Runs on every request to the spec, after the operation\'s pipeline and before a response is chosen, so response conditions can use the result.',
    operation: 'Runs on every request to this operation, after its pipeline and before a response is chosen, so response conditions can use the result.',
    response: 'Runs only when this response is chosen, after matching: use it to change state only on the outcome this response stands for.',
}

interface Hints { path: string[]; query: string[]; header: string[]; body: string[] }

function hintsOf(op?: Operation): Hints {
    return {
        path: op?.declaredPathParams ?? [],
        query: op?.declaredQueryParams ?? [],
        header: op?.declaredHeaderParams ?? [],
        body: op?.declaredBodyFields ?? [],
    }
}

function keyOptions(t: FieldMappingRule['sourceType'], h: Hints): string[] {
    if (t === 'path') return h.path
    if (t === 'query') return h.query
    if (t === 'header') return h.header
    if (t === 'body') return h.body
    return []
}

function RuleInput({ rule, onChange, hints, id, keyPlaceholder, literalOptions }: {
    rule: FieldMappingRule
    onChange: (r: FieldMappingRule) => void
    hints: Hints
    id: string
    keyPlaceholder?: string
    literalOptions?: string[]
}) {
    const options = rule.sourceType === 'literal' ? (literalOptions ?? []) : keyOptions(rule.sourceType, hints)
    return (
        <div className="flex items-center gap-1.5">
            <select value={rule.sourceType} onChange={(e) => onChange({ ...rule, sourceType: e.target.value as FieldMappingRule['sourceType'] })} className={inputCls}>
                {SOURCES.map((s) => <option key={s.value} value={s.value}>{s.label}</option>)}
            </select>
            <input value={rule.sourceKey} onChange={(e) => onChange({ ...rule, sourceKey: e.target.value })}
                list={options.length ? id : undefined}
                placeholder={rule.sourceType === 'literal' ? (keyPlaceholder ?? 'value') : 'key'}
                className={clsx(inputCls, 'flex-1 font-mono')} />
            {options.length > 0 && <datalist id={id}>{options.map((o) => <option key={o} value={o} />)}</datalist>}
        </div>
    )
}

/** Names an event binding may want to send: the event keys the machine's guards and store rules read. */
function eventAttributeNames(m?: StateMachine): string[] {
    if (!m) return []
    const names = new Set<string>()
    const walk = (n?: StateMachine['transitions'][number]['guard']) => {
        if (!n) return
        if (n.condition?.source === 'event' && n.condition.key) names.add(n.condition.key.split('.')[0])
        n.children?.forEach(walk)
    }
    for (const t of m.transitions) {
        walk(t.guard)
        for (const r of t.store ?? []) if ((r.from ?? 'event') === 'event' && r.op !== 'unset' && r.key) names.add(r.key)
    }
    return [...names].sort()
}

function emptyInput(m?: StateMachine): StateBindingInput {
    const first = m ? eventNames(m)[0] : undefined
    return {
        machineId: m?.id ?? '',
        name: m?.name ?? '',
        outputKey: m?.name.replace(/[^A-Za-z0-9_]/g, '_').replace(/^([0-9])/, '_$1') ?? '',
        mode: 'event',
        event: { targetField: '', sourceType: 'literal', sourceKey: first ?? '' },
        instanceKey: { targetField: '', sourceType: 'path', sourceKey: '' },
        attributes: [],
        order: 0,
        enabled: true,
    }
}

function toInput(b: StateMachineBinding): StateBindingInput {
    return {
        machineId: b.machineId, name: b.name, outputKey: b.outputKey, mode: b.mode,
        event: b.event ?? { targetField: '', sourceType: 'literal', sourceKey: '' },
        instanceKey: b.instanceKey, idempotencyKey: b.idempotencyKey, attributes: b.attributes ?? [],
        when: b.when, order: b.order, enabled: b.enabled,
    }
}

function BindingModal({ binding, machines, hints, scope, onSave, onClose, saving, error }: {
    binding?: StateMachineBinding
    machines: StateMachine[]
    hints: Hints
    scope: Props['scope']
    onSave: (input: StateBindingInput) => void
    onClose: () => void
    saving: boolean
    error: string | null
}) {
    const [f, setF] = useState<StateBindingInput>(() => binding ? toInput(binding) : emptyInput(machines[0]))
    const m = machines.find((x) => x.id === f.machineId)
    const events = m ? eventNames(m) : []
    const attrNames = eventAttributeNames(m)
    const set = (patch: Partial<StateBindingInput>) => setF((x) => ({ ...x, ...patch }))
    const problems: string[] = []
    if (!f.machineId) problems.push('Choose a machine.')
    if (!IDENT_RE.test(f.outputKey)) problems.push('The output key must start with a letter or _ and use letters, digits and _.')
    if (!f.instanceKey.sourceKey.trim()) problems.push('Say where the instance key comes from.')
    if (f.mode === 'event' && !f.event?.sourceKey.trim()) problems.push('Give the event.')
    const attrs = f.attributes ?? []

    const submit = () => {
        const out: StateBindingInput = { ...f, name: f.name.trim() || m?.name || f.outputKey }
        if (out.mode === 'query') {
            delete out.event
            delete out.idempotencyKey
            out.attributes = []
        }
        if (out.idempotencyKey && !out.idempotencyKey.sourceKey.trim()) delete out.idempotencyKey
        onSave(out)
    }

    return (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 backdrop-blur-sm p-4">
            <div className="bg-white dark:bg-slate-800 rounded-xl shadow-2xl w-full max-w-2xl max-h-[90vh] flex flex-col border border-gray-200 dark:border-slate-700">
                <div className="flex items-center justify-between px-5 py-4 border-b border-gray-200 dark:border-slate-700">
                    <div className="flex items-center gap-2">
                        <Workflow className="w-5 h-5 text-indigo-500" />
                        <h2 className="text-base font-semibold text-gray-900 dark:text-white">{binding ? 'Edit' : 'New'} state machine binding</h2>
                    </div>
                    <button onClick={onClose} className="p-1 text-gray-400 hover:text-gray-600"><X className="w-4 h-4" /></button>
                </div>
                <div className="flex-1 overflow-y-auto px-5 py-4 space-y-4 text-sm">
                    <p className="text-xs text-gray-500 dark:text-slate-400">{SCOPE_HINT[scope]}</p>
                    <div className="grid grid-cols-2 gap-3">
                        <div>
                            <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">Machine</label>
                            <select value={f.machineId} onChange={(e) => {
                                const next = machines.find((x) => x.id === e.target.value)
                                set({ machineId: e.target.value, event: f.event?.sourceType === 'literal' ? { ...f.event, sourceKey: next ? eventNames(next)[0] ?? '' : '' } : f.event })
                            }} className={clsx(inputCls, 'w-full font-mono')}>
                                {!m && <option value="">—</option>}
                                {machines.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}
                            </select>
                        </div>
                        <div>
                            <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">Mode</label>
                            <select value={f.mode} onChange={(e) => set({ mode: e.target.value as StateBindingMode })} className={clsx(inputCls, 'w-full')}>
                                <option value="event">send an event</option>
                                <option value="query">read the instance (changes nothing)</option>
                            </select>
                        </div>
                        <div>
                            <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">Name</label>
                            <input value={f.name} onChange={(e) => set({ name: e.target.value })} className={clsx(inputCls, 'w-full')} />
                        </div>
                        <div>
                            <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">Output key</label>
                            <input value={f.outputKey} onChange={(e) => set({ outputKey: e.target.value })} className={clsx(inputCls, 'w-full font-mono')} />
                            <p className="text-[11px] text-gray-400 mt-0.5 font-mono">{`{{.State.${f.outputKey || 'key'}.state}}`}</p>
                        </div>
                    </div>

                    <div>
                        <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">Instance key: which instance, such as the order ID in the path</label>
                        <RuleInput id="smb-key" rule={f.instanceKey} hints={hints} onChange={(r) => set({ instanceKey: r })} />
                    </div>

                    {f.mode === 'event' && (
                        <>
                            <div>
                                <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">Event</label>
                                <RuleInput id="smb-event" rule={f.event!} hints={hints} literalOptions={events} keyPlaceholder="event name"
                                    onChange={(r) => set({ event: r })} />
                                {m && f.event?.sourceType === 'literal' && f.event.sourceKey && !events.includes(f.event.sourceKey)
                                    && !m.transitions.some((t) => t.event === ANY) && (
                                    <p className="text-[11px] text-amber-600 mt-0.5">No transition of {m.name} takes this event: it will always be rejected.</p>
                                )}
                            </div>
                            <div>
                                <div className="flex items-center justify-between mb-1">
                                    <label className="text-xs font-medium text-gray-600 dark:text-slate-400">Event attributes: values the guards and store rules read</label>
                                    <button type="button" className="text-xs text-indigo-600 hover:text-indigo-700 flex items-center gap-1"
                                        onClick={() => set({ attributes: [...attrs, { targetField: attrNames.find((n) => !attrs.some((a) => a.targetField === n)) ?? '', sourceType: 'body', sourceKey: '' }] })}>
                                        <Plus className="w-3 h-3" /> Attribute
                                    </button>
                                </div>
                                {attrs.length === 0 && <p className="text-xs text-gray-400 italic">None{attrNames.length ? `; the machine reads ${attrNames.join(', ')}` : ''}</p>}
                                <div className="space-y-1">
                                    {attrs.map((a, i) => (
                                        <div key={i} className="flex items-center gap-1.5">
                                            <input value={a.targetField} placeholder="name" list="smb-attr-names"
                                                onChange={(e) => set({ attributes: attrs.map((x, j) => (j === i ? { ...x, targetField: e.target.value } : x)) })}
                                                className={clsx(inputCls, 'w-32 font-mono')} />
                                            <span className="text-gray-400">=</span>
                                            <div className="flex-1">
                                                <RuleInput id={`smb-attr-${i}`} rule={a} hints={hints}
                                                    onChange={(r) => set({ attributes: attrs.map((x, j) => (j === i ? { ...r, targetField: x.targetField } : x)) })} />
                                            </div>
                                            <button type="button" className="text-gray-400 hover:text-red-500" onClick={() => set({ attributes: attrs.filter((_, j) => j !== i) })}>
                                                <X className="w-3.5 h-3.5" />
                                            </button>
                                        </div>
                                    ))}
                                </div>
                                <datalist id="smb-attr-names">{attrNames.map((n) => <option key={n} value={n} />)}</datalist>
                            </div>
                            <div>
                                <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">
                                    Idempotency key (optional): a retried request with the same key gets the first result back
                                </label>
                                <div className="flex items-center gap-2">
                                    <input type="checkbox" checked={!!f.idempotencyKey}
                                        onChange={(e) => set({ idempotencyKey: e.target.checked ? { targetField: '', sourceType: 'header', sourceKey: 'Idempotency-Key' } : undefined })} />
                                    {f.idempotencyKey && (
                                        <div className="flex-1"><RuleInput id="smb-idem" rule={f.idempotencyKey} hints={hints} onChange={(r) => set({ idempotencyKey: r })} /></div>
                                    )}
                                </div>
                            </div>
                        </>
                    )}

                    <ConditionEditor
                        compact
                        label="When (optional): run only when this holds"
                        emptyHint="Always runs."
                        value={f.when}
                        onChange={(w) => set({ when: w })}
                    />

                    <div className="flex items-center gap-4">
                        <div className="w-24">
                            <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">Order</label>
                            <input type="number" value={f.order} onChange={(e) => set({ order: Number(e.target.value) })} className={clsx(inputCls, 'w-full')} />
                        </div>
                        <button type="button" onClick={() => set({ enabled: !f.enabled })}
                            className={clsx('flex items-center gap-1.5 text-sm mt-4', f.enabled ? 'text-green-600' : 'text-gray-400')}>
                            {f.enabled ? <ToggleRight className="w-5 h-5" /> : <ToggleLeft className="w-5 h-5" />}
                            {f.enabled ? 'Enabled' : 'Disabled'}
                        </button>
                    </div>
                    {problems.length > 0 && (
                        <ul className="text-xs text-amber-600 list-disc ml-5">{problems.map((p) => <li key={p}>{p}</li>)}</ul>
                    )}
                    {error && <p className="text-sm text-red-600">{error}</p>}
                </div>
                <div className="px-5 py-3 border-t border-gray-200 dark:border-slate-700 flex justify-end gap-2">
                    <button onClick={onClose} className={smallBtn}>Cancel</button>
                    <button onClick={submit} disabled={problems.length > 0 || saving} className={primaryBtn}>
                        {saving && <Loader2 className="w-3.5 h-3.5 animate-spin" />} {binding ? 'Update' : 'Create'}
                    </button>
                </div>
            </div>
        </div>
    )
}

function describe(b: StateMachineBinding, m?: StateMachine): string {
    const key = `${b.instanceKey.sourceType}:${b.instanceKey.sourceKey}`
    if (b.mode === 'query') return `read ${m?.name ?? '?'}[${key}]`
    const ev = b.event?.sourceType === 'literal' ? b.event.sourceKey : `${b.event?.sourceType}:${b.event?.sourceKey}`
    return `${ev} → ${m?.name ?? '?'}[${key}]`
}

export default function StateBindingsPanel(props: Props) {
    const queryClient = useQueryClient()
    const target: StateBindingTarget = props.scope === 'spec'
        ? { scope: 'spec', specId: props.specId }
        : props.scope === 'operation'
            ? { scope: 'operation', operationId: props.operationId }
            : { scope: 'response', operationId: props.operationId, responseId: props.responseId }
    const operationId = props.scope === 'spec' ? undefined : props.operationId
    const op = useQuery({
        queryKey: ['operation', operationId],
        queryFn: () => operationsApi.get(operationId!),
        enabled: !!operationId,
    })
    const specId = props.specId ?? op.data?.specId
    const machines = useQuery({
        queryKey: ['stateMachines', specId],
        queryFn: () => stateMachinesApi.listBySpec(specId!),
        enabled: !!specId,
    })
    const queryKey = ['stateBindings', props.scope, props.scope === 'spec' ? props.specId : props.scope === 'operation' ? props.operationId : props.responseId]
    const list = useQuery({ queryKey, queryFn: () => stateBindingsApi.list(target) })
    const hints = useMemo(() => hintsOf(op.data), [op.data])

    const [editing, setEditing] = useState<StateMachineBinding | 'new' | null>(null)
    const [error, setError] = useState<string | null>(null)
    const done = () => {
        queryClient.invalidateQueries({ queryKey: ['stateBindings'] })
        queryClient.invalidateQueries({ queryKey: ['smBindings'] })
        setEditing(null)
        setError(null)
    }
    const save = useMutation({
        mutationFn: (input: StateBindingInput) => editing && editing !== 'new'
            ? stateBindingsApi.update(editing.id, input, editing.rev)
            : stateBindingsApi.create(target, input),
        onSuccess: done,
        onError: (e: Error) => setError(e.message),
    })
    const toggle = useMutation({
        mutationFn: (b: StateMachineBinding) => stateBindingsApi.update(b.id, { ...toInput(b), enabled: !b.enabled }, b.rev),
        onSuccess: done,
    })
    const del = useMutation({
        mutationFn: (b: StateMachineBinding) => stateBindingsApi.delete(b.id, b.rev),
        onSuccess: done,
    })

    const ms = machines.data ?? []
    const bindings = [...(list.data ?? [])].sort((a, b) => a.order - b.order || a.name.localeCompare(b.name))
    const noMachines = machines.isSuccess && ms.length === 0

    return (
        <Card
            className="mt-6"
            icon={<Workflow className="w-4 h-4 text-indigo-500" />}
            title={<>State Machine Bindings <span className="ml-1 text-xs px-1.5 py-0.5 rounded-full bg-gray-100 dark:bg-slate-800 text-gray-500 dark:text-slate-400">{props.scope}-scoped</span></>}
            actions={
                <button type="button" className={primaryBtn} disabled={ms.length === 0}
                    title={noMachines ? 'The spec has no state machines yet' : undefined}
                    onClick={() => { setError(null); setEditing('new') }}>
                    <Plus className="w-3.5 h-3.5" /> New Binding
                </button>
            }
        >
            {list.isLoading && <Loader2 className="w-4 h-4 animate-spin text-gray-400" />}
            {!list.isLoading && bindings.length === 0 && (
                <p className="text-xs text-gray-400 dark:text-slate-500">
                    {noMachines
                        ? 'Create a state machine on the spec page first.'
                        : <>No bindings. {SCOPE_HINT[props.scope]}</>}
                </p>
            )}
            {bindings.length > 0 && (
                <div className="divide-y divide-gray-100 dark:divide-slate-800">
                    {bindings.map((b) => {
                        const m = ms.find((x) => x.id === b.machineId)
                        return (
                            <div key={b.id} className="py-2 flex items-center gap-2">
                                <span className="text-xs font-mono text-gray-400 w-6 text-right">{b.order}</span>
                                <span className="text-sm font-medium text-gray-800 dark:text-slate-200">{b.name}</span>
                                <span className="text-xs font-mono text-gray-500 dark:text-slate-400 flex-1 truncate">{describe(b, m)}</span>
                                <code className="text-xs font-mono text-indigo-600 dark:text-indigo-300">{`.State.${b.outputKey}`}</code>
                                {b.when && <span className="text-[10px] px-1 rounded bg-gray-100 dark:bg-slate-800 text-gray-500">when</span>}
                                <button type="button" onClick={() => toggle.mutate(b)}
                                    className={b.enabled ? 'text-green-500 hover:text-green-600' : 'text-gray-300 dark:text-slate-600'}>
                                    {b.enabled ? <ToggleRight className="w-4 h-4" /> : <ToggleLeft className="w-4 h-4" />}
                                </button>
                                <button type="button" className="p-1 text-gray-400 hover:text-indigo-600" onClick={() => { setError(null); setEditing(b) }}>
                                    <Edit2 className="w-3.5 h-3.5" />
                                </button>
                                <button type="button" className="p-1 text-gray-400 hover:text-red-500"
                                    onClick={() => { if (window.confirm(`Delete binding ${b.name}?`)) del.mutate(b) }}>
                                    <Trash2 className="w-3.5 h-3.5" />
                                </button>
                            </div>
                        )
                    })}
                </div>
            )}
            {editing && (
                <BindingModal
                    binding={editing === 'new' ? undefined : editing}
                    machines={ms}
                    hints={hints}
                    scope={props.scope}
                    onSave={(input) => save.mutate(input)}
                    onClose={() => setEditing(null)}
                    saving={save.isPending}
                    error={error}
                />
            )}
        </Card>
    )
}
