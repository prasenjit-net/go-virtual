/**
 * The editor of a state machine binding: a step of a spec's, an operation's
 * or a response config's processing pipeline that sends an event to an
 * instance, or reads one. The result is in templates as
 * {{.State.<outputKey>.*}} and in conditions as source "state".
 */
import { useState } from 'react'
import { Loader2, Plus, ToggleLeft, ToggleRight, Workflow, X } from 'lucide-react'
import clsx from 'clsx'
import ConditionEditor from '../shared/ConditionEditor'
import type {
    FieldMappingRule, Operation, StateBindingInput, StateBindingMode, StateMachine, StateMachineBinding,
} from '../../types'
import { ANY, eventNames } from './model/commands'
import { inputCls, primaryBtn, smallBtn } from './ui'

/** Where a binding is attached. */
export type BindingScope = 'spec' | 'operation' | 'response'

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

const SCOPE_HINT: Record<BindingScope, string> = {
    spec: 'A step of the spec pipeline: it runs on every request to the spec, before the proxy check and the operation\'s pipeline. Later steps, response conditions and templates can use the result.',
    operation: 'A step of this operation\'s pipeline: it runs on every request to the operation, before a response is chosen. Later steps, response conditions and templates can use the result.',
    response: 'A step of this response\'s pipeline: it runs only when this response is chosen, so use it to change state only on the outcome this response stands for.',
}

export interface Hints { path: string[]; query: string[]; header: string[]; body: string[] }

export function hintsOf(op?: Operation): Hints {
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

function RuleInput({ rule, onChange, hints, id, label, keyPlaceholder, literalOptions }: {
    rule: FieldMappingRule
    onChange: (r: FieldMappingRule) => void
    hints: Hints
    id: string
    /** The accessible name of the value input; its source select gets "<label> source". */
    label: string
    keyPlaceholder?: string
    literalOptions?: string[]
}) {
    const options = rule.sourceType === 'literal' ? (literalOptions ?? []) : keyOptions(rule.sourceType, hints)
    return (
        <div className="flex items-center gap-1.5">
            <select aria-label={`${label} source`} value={rule.sourceType} onChange={(e) => onChange({ ...rule, sourceType: e.target.value as FieldMappingRule['sourceType'] })} className={inputCls}>
                {SOURCES.map((s) => <option key={s.value} value={s.value}>{s.label}</option>)}
            </select>
            <input aria-label={label} value={rule.sourceKey} onChange={(e) => onChange({ ...rule, sourceKey: e.target.value })}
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

function emptyInput(m: StateMachine | undefined, order: number): StateBindingInput {
    const first = m ? eventNames(m)[0] : undefined
    return {
        machineId: m?.id ?? '',
        name: m?.name ?? '',
        outputKey: m?.name.replace(/[^A-Za-z0-9_]/g, '_').replace(/^([0-9])/, '_$1') ?? '',
        mode: 'event',
        event: { targetField: '', sourceType: 'literal', sourceKey: first ?? '' },
        instanceKey: { targetField: '', sourceType: 'path', sourceKey: '' },
        attributes: [],
        order,
        enabled: true,
    }
}

export function toInput(b: StateMachineBinding): StateBindingInput {
    return {
        machineId: b.machineId, name: b.name, outputKey: b.outputKey, mode: b.mode,
        event: b.event ?? { targetField: '', sourceType: 'literal', sourceKey: '' },
        instanceKey: b.instanceKey, idempotencyKey: b.idempotencyKey, attributes: b.attributes ?? [],
        when: b.when, order: b.order, enabled: b.enabled,
    }
}

export function BindingModal({ binding, machines, hints, scope, order = 0, onSave, onClose, saving, error }: {
    binding?: StateMachineBinding
    machines: StateMachine[]
    hints: Hints
    scope: BindingScope
    /** The order a new binding starts with: the end of the pipeline. */
    order?: number
    onSave: (input: StateBindingInput) => void
    onClose: () => void
    saving: boolean
    error: string | null
}) {
    const [f, setF] = useState<StateBindingInput>(() => binding ? toInput(binding) : emptyInput(machines[0], order))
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
            <div role="dialog" aria-modal="true" aria-label={`${binding ? 'Edit' : 'New'} state machine binding`}
                className="bg-white dark:bg-slate-800 rounded-xl shadow-2xl w-full max-w-2xl max-h-[90vh] flex flex-col border border-gray-200 dark:border-slate-700">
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
                        <RuleInput id="smb-key" label="Instance key" rule={f.instanceKey} hints={hints} onChange={(r) => set({ instanceKey: r })} />
                    </div>

                    {f.mode === 'event' && (
                        <>
                            <div>
                                <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">Event</label>
                                <RuleInput id="smb-event" label="Event" rule={f.event!} hints={hints} literalOptions={events} keyPlaceholder="event name"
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
                                                <RuleInput id={`smb-attr-${i}`} label={`Attribute ${a.targetField || i + 1}`} rule={a} hints={hints}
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
                                        <div className="flex-1"><RuleInput id="smb-idem" label="Idempotency key" rule={f.idempotencyKey} hints={hints} onChange={(r) => set({ idempotencyKey: r })} /></div>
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

/** One line for a binding: what it sends or reads, on which instance. */
export function describe(b: StateMachineBinding, m?: StateMachine): string {
    const key = `${b.instanceKey.sourceType}:${b.instanceKey.sourceKey}`
    if (b.mode === 'query') return `read ${m?.name ?? '?'}[${key}]`
    const ev = b.event?.sourceType === 'literal' ? b.event.sourceKey : `${b.event?.sourceType}:${b.event?.sourceKey}`
    return `${ev} → ${m?.name ?? '?'}[${key}]`
}
