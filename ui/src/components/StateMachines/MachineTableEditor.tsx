/**
 * The form and table view of a machine: settings, states, attributes and
 * transitions. Every change goes through a command on the designer store.
 */
import { useEffect, useRef, useState, type Ref } from 'react'
import {
    ArrowDown, ArrowUp, ChevronDown, ChevronRight, Flag, Plus, Trash2, X,
} from 'lucide-react'
import clsx from 'clsx'
import ConditionEditor, { GUARD_SOURCES } from '../shared/ConditionEditor'
import type {
    LintProblem, MachineAttrType, MachineTransition, StateMachine, StoreFrom, StoreOp, StoreRule,
} from '../../types'
import { STORE_META_KEYS } from '../../types'
import * as cmd from './model/commands'
import { useDesigner, type Selection } from './store'
import { Card, TypedValueInput, inputCls, smallBtn } from './ui'

type Problems = LintProblem[]

function problemsFor(problems: Problems, match: (p: LintProblem) => boolean) {
    const mine = problems.filter(match)
    return {
        error: mine.some((p) => p.severity === 'error'),
        warning: mine.some((p) => p.severity === 'warning'),
        messages: mine.map((p) => p.message),
    }
}

function rowCls(selected: boolean, p: { error: boolean; warning: boolean }) {
    return clsx(
        'rounded-lg transition-colors',
        selected && 'bg-indigo-50 dark:bg-indigo-950/40',
        p.error ? 'ring-1 ring-red-400' : p.warning ? 'ring-1 ring-amber-400' : '',
    )
}

/** DOM id of the row for a selection, so the lint panel can scroll to it. */
export function rowId(s: Selection): string {
    if (!s) return ''
    switch (s.kind) {
        case 'state': return `sm-state-${s.name}`
        case 'transition': return `sm-transition-${s.id}`
        case 'attribute': return `sm-attr-${s.name}`
        default: return 'sm-settings'
    }
}

/**
 * A name field that commits on blur or Enter, since a rename is refused
 * while the name is empty or taken. Escape puts the old name back.
 */
export function NameInput({ value, onCommit, disabled, className, placeholder }: {
    value: string
    onCommit: (v: string) => boolean
    disabled?: boolean
    className?: string
    placeholder?: string
}) {
    const [text, setText] = useState(value)
    const [bad, setBad] = useState(false)
    useEffect(() => { setText(value); setBad(false) }, [value])
    const commit = () => {
        if (text === value) return
        const ok = onCommit(text)
        setBad(!ok)
        if (!ok) setText(value)
    }
    return (
        <input
            value={text}
            disabled={disabled}
            placeholder={placeholder}
            onChange={(e) => setText(e.target.value)}
            onBlur={commit}
            onKeyDown={(e) => {
                if (e.key === 'Enter') (e.target as HTMLInputElement).blur()
                if (e.key === 'Escape') setText(value)
            }}
            title={bad ? 'That name is empty or already used' : undefined}
            className={clsx(inputCls, 'font-mono', bad && 'border-red-500', className)}
        />
    )
}

// ── Settings ─────────────────────────────────────────────────────────────────

function Settings({ d, readOnly, problems }: { d: StateMachine; readOnly: boolean; problems: Problems }) {
    const apply = useDesigner((s) => s.apply)
    const seal = useDesigner((s) => s.seal)
    const p = problemsFor(problems, (x) => !x.state && !x.transition && !x.attribute)
    return (
        <Card title="Settings" className="mt-4">
            <div id="sm-settings" className="grid grid-cols-1 md:grid-cols-2 gap-4">
                <div>
                    <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">Name</label>
                    <input value={d.name} disabled={readOnly} onBlur={seal}
                        onChange={(e) => apply((x) => cmd.updateMachine(x, { name: e.target.value }), 'machine:name')}
                        className={clsx(inputCls, 'w-full font-mono')} />
                </div>
                <div>
                    <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">Description</label>
                    <input value={d.description ?? ''} disabled={readOnly} onBlur={seal}
                        onChange={(e) => apply((x) => cmd.updateMachine(x, { description: e.target.value }), 'machine:description')}
                        className={clsx(inputCls, 'w-full')} />
                </div>
                <div>
                    <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">Instances are kept</label>
                    <select value={d.visibility} disabled={readOnly}
                        onChange={(e) => apply((x) => cmd.updateMachine(x, { visibility: e.target.value as StateMachine['visibility'] }))}
                        className={clsx(inputCls, 'w-full')}>
                        <option value="session">per session (each client has its own)</option>
                        <option value="global">globally (shared by every client)</option>
                    </select>
                </div>
                <div>
                    <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">An event for an instance that does not exist</label>
                    <select value={d.onMissingInstance} disabled={readOnly}
                        onChange={(e) => apply((x) => cmd.updateMachine(x, { onMissingInstance: e.target.value as StateMachine['onMissingInstance'] }))}
                        className={clsx(inputCls, 'w-full')}>
                        <option value="create">creates it in the initial state</option>
                        <option value="reject">is rejected (not_found)</option>
                    </select>
                </div>
            </div>
            {p.messages.length > 0 && (
                <ul className="mt-3 text-xs text-red-600 dark:text-red-400 list-disc ml-5">
                    {p.messages.map((m, i) => <li key={i}>{m}</li>)}
                </ul>
            )}
        </Card>
    )
}

// ── States ───────────────────────────────────────────────────────────────────

function States({ d, readOnly, problems, counts }: {
    d: StateMachine; readOnly: boolean; problems: Problems; counts?: Record<string, number>
}) {
    const apply = useDesigner((s) => s.apply)
    const seal = useDesigner((s) => s.seal)
    const select = useDesigner((s) => s.select)
    const selection = useDesigner((s) => s.selection)
    return (
        <Card
            title={`States (${d.states.length})`}
            className="mt-4"
            actions={!readOnly && (
                <button type="button" className={smallBtn} onClick={() => {
                    let name = ''
                    apply((x) => { const r = cmd.addState(x); name = r.name; return r.draft })
                    if (name) select({ kind: 'state', name })
                }}><Plus className="w-3 h-3" /> State</button>
            )}
        >
            <div className="overflow-x-auto -mx-1 px-1">
            <table className="w-full min-w-[30rem] text-sm">
                <thead>
                    <tr className="text-left text-xs text-gray-500 dark:text-slate-400">
                        <th className="pb-2 font-medium w-16">Initial</th>
                        <th className="pb-2 font-medium">Name</th>
                        <th className="pb-2 font-medium">Description</th>
                        <th className="pb-2 font-medium w-14 text-center">Final</th>
                        <th className="pb-2 font-medium w-16 text-right">Live</th>
                        <th className="w-8" />
                    </tr>
                </thead>
                <tbody>
                    {d.states.map((st) => {
                        const p = problemsFor(problems, (x) => x.state === st.name && !x.transition)
                        const selected = selection?.kind === 'state' && selection.name === st.name
                        return (
                            <tr key={st.name} id={`sm-state-${st.name}`} className={rowCls(selected, p)}
                                onClick={() => select({ kind: 'state', name: st.name })}
                                title={p.messages.join('\n') || undefined}>
                                <td className="py-1 pr-2">
                                    <input type="radio" name="initial" checked={d.initialState === st.name} disabled={readOnly}
                                        onChange={() => apply((x) => cmd.setInitial(x, st.name))} />
                                </td>
                                <td className="py-1 pr-2">
                                    <NameInput value={st.name} disabled={readOnly} className="w-full"
                                        onCommit={(v) => {
                                            const before = useDesigner.getState().draft
                                            apply((x) => cmd.renameState(x, st.name, v))
                                            const after = useDesigner.getState().draft
                                            if (before !== after) select({ kind: 'state', name: v.trim() })
                                            return before !== after
                                        }} />
                                </td>
                                <td className="py-1 pr-2">
                                    <input value={st.description ?? ''} disabled={readOnly} onBlur={seal}
                                        onChange={(e) => apply((x) => cmd.updateState(x, st.name, { description: e.target.value }), `state:${st.name}:description`)}
                                        className={clsx(inputCls, 'w-full')} />
                                </td>
                                <td className="py-1 text-center">
                                    <input type="checkbox" checked={!!st.final} disabled={readOnly}
                                        onChange={(e) => apply((x) => cmd.setFinal(x, st.name, e.target.checked))} />
                                </td>
                                <td className="py-1 text-right font-mono text-xs text-gray-500 dark:text-slate-400">
                                    {counts ? (counts[st.name] ?? 0) : '—'}
                                </td>
                                <td className="py-1 text-right">
                                    {!readOnly && (
                                        <button type="button" title="Delete state" className="p-1 text-gray-400 hover:text-red-500"
                                            onClick={(e) => {
                                                e.stopPropagation()
                                                const live = counts?.[st.name] ?? 0
                                                const n = d.transitions.filter((t) => t.to === st.name || t.from.includes(st.name)).length
                                                const warn = [
                                                    n > 0 ? `${n} transition${n === 1 ? '' : 's'} use it and will change or go.` : '',
                                                    live > 0 ? `${live} live instance${live === 1 ? ' is' : 's are'} in it.` : '',
                                                ].filter(Boolean).join(' ')
                                                if (warn && !window.confirm(`Delete state ${st.name}? ${warn}`)) return
                                                apply((x) => cmd.deleteStates(x, [st.name]))
                                            }}>
                                            <Trash2 className="w-3.5 h-3.5" />
                                        </button>
                                    )}
                                </td>
                            </tr>
                        )
                    })}
                </tbody>
            </table>
            </div>
        </Card>
    )
}

// ── Attributes ───────────────────────────────────────────────────────────────

function Attributes({ d, readOnly, problems }: { d: StateMachine; readOnly: boolean; problems: Problems }) {
    const apply = useDesigner((s) => s.apply)
    const select = useDesigner((s) => s.select)
    const selection = useDesigner((s) => s.selection)
    return (
        <Card
            title={`Attributes (${d.attributes.length})`}
            className="mt-4"
            actions={!readOnly && (
                <button type="button" className={smallBtn} onClick={() => apply((x) => cmd.addAttribute(x).draft)}>
                    <Plus className="w-3 h-3" /> Attribute
                </button>
            )}
        >
            {d.attributes.length === 0 ? (
                <p className="text-xs text-gray-400 dark:text-slate-500">
                    Attributes are values an instance keeps, such as an amount or a tracking number. Transitions write them with store rules.
                </p>
            ) : (
                <div className="overflow-x-auto -mx-1 px-1">
                <table className="w-full min-w-[24rem] text-sm">
                    <thead>
                        <tr className="text-left text-xs text-gray-500 dark:text-slate-400">
                            <th className="pb-2 font-medium">Name</th>
                            <th className="pb-2 font-medium w-28 sm:w-32">Type</th>
                            <th className="pb-2 font-medium">Default</th>
                            <th className="w-8" />
                        </tr>
                    </thead>
                    <tbody>
                        {d.attributes.map((a) => {
                            const p = problemsFor(problems, (x) => x.attribute === a.name && !x.transition)
                            const selected = selection?.kind === 'attribute' && selection.name === a.name
                            return (
                                <tr key={a.name} id={`sm-attr-${a.name}`} className={rowCls(selected, p)}
                                    onClick={() => select({ kind: 'attribute', name: a.name })} title={p.messages.join('\n') || undefined}>
                                    <td className="py-1 pr-2">
                                        <NameInput value={a.name} disabled={readOnly} className="w-full"
                                            onCommit={(v) => {
                                                const before = useDesigner.getState().draft
                                                apply((x) => cmd.renameAttribute(x, a.name, v))
                                                return before !== useDesigner.getState().draft
                                            }} />
                                    </td>
                                    <td className="py-1 pr-2">
                                        <select value={a.type} disabled={readOnly} className={clsx(inputCls, 'w-full')}
                                            onChange={(e) => apply((x) => cmd.updateAttribute(x, a.name, { type: e.target.value as MachineAttrType, default: undefined }))}>
                                            <option value="string">string</option>
                                            <option value="number">number</option>
                                            <option value="boolean">boolean</option>
                                        </select>
                                    </td>
                                    <td className="py-1 pr-2">
                                        <TypedValueInput type={a.type} value={a.default} placeholder="none" className="w-full"
                                            onChange={(v) => apply((x) => cmd.updateAttribute(x, a.name, { default: v }), `attr:${a.name}:default`)} />
                                    </td>
                                    <td className="py-1 text-right">
                                        {!readOnly && (
                                            <button type="button" title="Delete attribute" className="p-1 text-gray-400 hover:text-red-500"
                                                onClick={(e) => { e.stopPropagation(); apply((x) => cmd.deleteAttributes(x, [a.name])) }}>
                                                <Trash2 className="w-3.5 h-3.5" />
                                            </button>
                                        )}
                                    </td>
                                </tr>
                            )
                        })}
                    </tbody>
                </table>
                </div>
            )}
        </Card>
    )
}

// ── Transitions ──────────────────────────────────────────────────────────────

export function FromPicker({ d, t, readOnly }: { d: StateMachine; t: MachineTransition; readOnly: boolean }) {
    const apply = useDesigner((s) => s.apply)
    const [open, setOpen] = useState(false)
    const ref = useRef<HTMLDivElement>(null)
    useEffect(() => {
        if (!open) return
        const close = (e: MouseEvent) => { if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false) }
        document.addEventListener('mousedown', close)
        return () => document.removeEventListener('mousedown', close)
    }, [open])
    const any = t.from.includes(cmd.ANY)
    const toggle = (name: string) => {
        let from: string[]
        if (name === cmd.ANY) from = any ? [] : [cmd.ANY]
        else from = t.from.includes(name) ? t.from.filter((f) => f !== name) : [...t.from.filter((f) => f !== cmd.ANY), name]
        apply((x) => cmd.updateTransition(x, t.id, { from }))
    }
    return (
        <div ref={ref} className="relative">
            <button type="button" disabled={readOnly} onClick={() => setOpen((o) => !o)}
                className={clsx(inputCls, 'w-full text-left font-mono truncate', t.from.length === 0 && 'text-red-500')}>
                {any ? 'any state' : t.from.length ? t.from.join(', ') : 'none'}
            </button>
            {open && (
                <div className="absolute z-20 mt-1 w-56 max-h-64 overflow-y-auto rounded-lg border border-gray-200 dark:border-slate-700 bg-white dark:bg-slate-900 shadow-lg p-2 space-y-1">
                    <label className="flex items-center gap-2 text-sm text-gray-700 dark:text-slate-300">
                        <input type="checkbox" checked={any} onChange={() => toggle(cmd.ANY)} />
                        <span className="italic">any state that is not final</span>
                    </label>
                    <hr className="border-gray-200 dark:border-slate-700" />
                    {d.states.map((s) => (
                        <label key={s.name} className="flex items-center gap-2 text-sm font-mono text-gray-700 dark:text-slate-300">
                            <input type="checkbox" checked={t.from.includes(s.name)} onChange={() => toggle(s.name)} />
                            {s.name}
                        </label>
                    ))}
                </div>
            )}
        </div>
    )
}

export function StoreRules({ d, t, readOnly }: { d: StateMachine; t: MachineTransition; readOnly: boolean }) {
    const apply = useDesigner((s) => s.apply)
    const seal = useDesigner((s) => s.seal)
    const rules = t.store ?? []
    const set = (next: StoreRule[], mergeKey?: string) => apply((x) => cmd.updateTransition(x, t.id, { store: next }), mergeKey)
    const update = (i: number, patch: Partial<StoreRule>, mergeKey?: string) => {
        const next = rules.map((r, j) => {
            if (j !== i) return r
            const out: StoreRule = { ...r, ...patch }
            if (out.op === 'unset') { delete out.from; delete out.key; delete out.value; delete out.required }
            if (out.from !== 'literal') delete out.value
            if (out.from === 'literal') delete out.key
            if (out.from !== 'event') delete out.required
            return out
        })
        set(next, mergeKey)
    }
    return (
        <div>
            <div className="flex items-center justify-between mb-1">
                <label className="text-xs font-medium text-gray-600 dark:text-slate-400">Store rules: attributes written when this transition is taken</label>
                {!readOnly && (
                    <button type="button" className="text-xs text-indigo-600 hover:text-indigo-700 flex items-center gap-1"
                        disabled={d.attributes.length === 0}
                        title={d.attributes.length === 0 ? 'Declare an attribute first' : undefined}
                        onClick={() => set([...rules, { op: 'set', attribute: d.attributes[0]?.name ?? '', from: 'event', key: d.attributes[0]?.name ?? '' }])}>
                        <Plus className="w-3 h-3" /> Rule
                    </button>
                )}
            </div>
            {rules.length === 0 && <p className="text-xs text-gray-400 dark:text-slate-500 italic">None</p>}
            <div className="space-y-1">
                {rules.map((r, i) => {
                    const attr = d.attributes.find((a) => a.name === r.attribute)
                    return (
                        <div key={i} className="flex items-center gap-1.5 flex-wrap">
                            <select value={r.op} disabled={readOnly} className={inputCls}
                                onChange={(e) => update(i, { op: e.target.value as StoreOp, from: e.target.value === 'unset' ? undefined : (r.from ?? 'event') })}>
                                <option value="set">set</option>
                                <option value="increment">increment</option>
                                <option value="unset">unset</option>
                            </select>
                            <select value={r.attribute} disabled={readOnly} className={clsx(inputCls, 'font-mono')}
                                onChange={(e) => update(i, { attribute: e.target.value })}>
                                {!attr && <option value={r.attribute}>{r.attribute || '—'}</option>}
                                {d.attributes.map((a) => <option key={a.name} value={a.name}>{a.name}</option>)}
                            </select>
                            {r.op !== 'unset' && (
                                <>
                                    <span className="text-xs text-gray-400">{r.op === 'increment' ? 'by' : 'from'}</span>
                                    <select value={r.from ?? 'event'} disabled={readOnly} className={inputCls}
                                        onChange={(e) => {
                                            const from = e.target.value as StoreFrom
                                            update(i, { from, key: from === 'meta' ? 'now' : from === 'attribute' ? d.attributes[0]?.name : from === 'event' ? r.attribute : undefined })
                                        }}>
                                        <option value="event">event attribute</option>
                                        <option value="attribute">stored attribute</option>
                                        <option value="literal">value</option>
                                        <option value="meta">meta</option>
                                    </select>
                                    {r.from === 'literal' ? (
                                        <TypedValueInput type={attr?.type ?? 'string'} value={r.value} className="w-32"
                                            onChange={(v) => update(i, { value: v }, `t:${t.id}:store:${i}:value`)} />
                                    ) : r.from === 'meta' ? (
                                        <select value={r.key ?? ''} disabled={readOnly} className={inputCls}
                                            onChange={(e) => update(i, { key: e.target.value })}>
                                            {STORE_META_KEYS.map((k) => <option key={k} value={k}>{k}</option>)}
                                        </select>
                                    ) : r.from === 'attribute' ? (
                                        <select value={r.key ?? ''} disabled={readOnly} className={clsx(inputCls, 'font-mono')}
                                            onChange={(e) => update(i, { key: e.target.value })}>
                                            {d.attributes.map((a) => <option key={a.name} value={a.name}>{a.name}</option>)}
                                        </select>
                                    ) : (
                                        <input value={r.key ?? ''} disabled={readOnly} placeholder="event attribute" onBlur={seal}
                                            className={clsx(inputCls, 'w-36 font-mono')}
                                            onChange={(e) => update(i, { key: e.target.value }, `t:${t.id}:store:${i}:key`)} />
                                    )}
                                    {(r.from ?? 'event') === 'event' && (
                                        <label className="flex items-center gap-1 text-xs text-gray-600 dark:text-slate-400" title="Reject the event when the attribute is missing, instead of skipping this rule">
                                            <input type="checkbox" checked={!!r.required} disabled={readOnly}
                                                onChange={(e) => update(i, { required: e.target.checked || undefined })} />
                                            required
                                        </label>
                                    )}
                                </>
                            )}
                            {!readOnly && (
                                <button type="button" className="text-gray-400 hover:text-red-500" onClick={() => set(rules.filter((_, j) => j !== i))}>
                                    <X className="w-3.5 h-3.5" />
                                </button>
                            )}
                        </div>
                    )
                })}
            </div>
        </div>
    )
}

/**
 * What takes a transition: an event name, or a delay for a timed transition.
 * The select switches between the two.
 */
export function TriggerInput({ t, readOnly, list, className, inputRef }: {
    t: MachineTransition
    readOnly: boolean
    list: string
    className?: string
    inputRef?: Ref<HTMLInputElement>
}) {
    const apply = useDesigner((s) => s.apply)
    const seal = useDesigner((s) => s.seal)
    const timed = !!t.after
    return (
        <span className="inline-flex items-center gap-1">
            <select value={timed ? 'after' : 'on'} disabled={readOnly} aria-label="Taken by"
                title="Taken by an event, or on its own after a delay"
                onClick={(e) => e.stopPropagation()}
                onChange={(e) => apply((x) => cmd.setTimed(x, t.id, e.target.value === 'after'))}
                className={clsx(inputCls, 'px-1 text-xs')}>
                <option value="on">on</option>
                <option value="after">after</option>
            </select>
            {timed ? (
                <input ref={inputRef} value={t.after ?? ''} disabled={readOnly} onBlur={seal} aria-label="Delay"
                    onChange={(e) => apply((x) => cmd.updateTransition(x, t.id, { after: e.target.value }), `t:${t.id}:after`)}
                    className={clsx(inputCls, 'font-mono', className)} placeholder="30s" title="A duration such as 30s, 5m or 1h30m" />
            ) : (
                <input ref={inputRef} value={t.event} disabled={readOnly} list={list} onBlur={seal} aria-label="Event"
                    onChange={(e) => apply((x) => cmd.updateTransition(x, t.id, { event: e.target.value }), `t:${t.id}:event`)}
                    className={clsx(inputCls, 'font-mono', className)} placeholder="event" />
            )}
        </span>
    )
}

function TransitionRow({ d, t, index, readOnly, problems, events }: {
    d: StateMachine; t: MachineTransition; index: number; readOnly: boolean; problems: Problems; events: string[]
}) {
    const apply = useDesigner((s) => s.apply)
    const seal = useDesigner((s) => s.seal)
    const select = useDesigner((s) => s.select)
    const selection = useDesigner((s) => s.selection)
    const selected = selection?.kind === 'transition' && selection.id === t.id
    const [open, setOpen] = useState(false)
    useEffect(() => { if (selected) setOpen(true) }, [selected])
    const p = problemsFor(problems, (x) => x.transition === t.id)
    const summary = cmd.guardSummary(t.guard)
    return (
        <div id={`sm-transition-${t.id}`} className={clsx(rowCls(selected, p), 'p-2')} onClick={() => select({ kind: 'transition', id: t.id })}>
            {/* Wraps on narrow screens: source; trigger and target; guard summary; id and buttons. */}
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5">
                <div className="flex items-center gap-2 w-full sm:w-auto">
                    <span className="w-6 shrink-0 text-right text-xs font-mono text-gray-400">{index + 1}</span>
                    <button type="button" onClick={() => setOpen((o) => !o)} className="text-gray-400 hover:text-gray-600" title={open ? 'Collapse' : 'Expand'}>
                        {open ? <ChevronDown className="w-3.5 h-3.5" /> : <ChevronRight className="w-3.5 h-3.5" />}
                    </button>
                    <div className="flex-1 min-w-0 sm:flex-none sm:w-40"><FromPicker d={d} t={t} readOnly={readOnly} /></div>
                </div>
                <div className="flex items-center gap-2 w-full sm:w-auto">
                    <span className="text-gray-400">—</span>
                    <TriggerInput t={t} readOnly={readOnly} list="sm-events" className="w-24" />
                    <span className="text-gray-400">→</span>
                    <select value={t.to} disabled={readOnly} className={clsx(inputCls, 'w-0 flex-1 sm:flex-none sm:w-36 font-mono')}
                        onChange={(e) => apply((x) => cmd.updateTransition(x, t.id, { to: e.target.value }))}>
                        {!d.states.some((s) => s.name === t.to) && <option value={t.to}>{t.to || '—'}</option>}
                        {d.states.map((s) => <option key={s.name} value={s.name}>{s.name}</option>)}
                    </select>
                </div>
                <span className="basis-full pl-8 sm:pl-0 sm:basis-0 sm:flex-1 min-w-0 max-sm:empty:hidden text-xs text-gray-500 dark:text-slate-400 truncate font-mono" title={summary}>
                    {summary && `[${summary}]`}
                    {t.store?.length ? ` · ${t.store.length} store rule${t.store.length === 1 ? '' : 's'}` : ''}
                </span>
                <div className="flex items-center gap-1 ml-auto">
                <span className="text-[10px] font-mono text-gray-400 mr-1">{t.id}</span>
                {!readOnly && (
                    <>
                        <button type="button" title="Try earlier" className="p-0.5 text-gray-400 hover:text-gray-700 disabled:opacity-30" disabled={index === 0}
                            onClick={(e) => { e.stopPropagation(); apply((x) => cmd.moveTransition(x, t.id, -1)) }}>
                            <ArrowUp className="w-3.5 h-3.5" />
                        </button>
                        <button type="button" title="Try later" className="p-0.5 text-gray-400 hover:text-gray-700 disabled:opacity-30" disabled={index === d.transitions.length - 1}
                            onClick={(e) => { e.stopPropagation(); apply((x) => cmd.moveTransition(x, t.id, 1)) }}>
                            <ArrowDown className="w-3.5 h-3.5" />
                        </button>
                        <button type="button" title="Delete transition" className="p-0.5 text-gray-400 hover:text-red-500"
                            onClick={(e) => { e.stopPropagation(); apply((x) => cmd.deleteTransitions(x, [t.id])) }}>
                            <Trash2 className="w-3.5 h-3.5" />
                        </button>
                    </>
                )}
                </div>
            </div>
            {p.messages.length > 0 && (
                <ul className="ml-8 sm:ml-14 mt-1 text-xs list-disc pl-4">
                    {problems.filter((x) => x.transition === t.id).map((x, i) => (
                        <li key={i} className={x.severity === 'error' ? 'text-red-600 dark:text-red-400' : 'text-amber-600 dark:text-amber-400'}>{x.message}</li>
                    ))}
                </ul>
            )}
            {open && (
                <div className="sm:ml-14 mt-3 space-y-4" onClick={(e) => e.stopPropagation()}>
                    <div>
                        <label className="block text-xs font-medium text-gray-600 dark:text-slate-400 mb-1">Description</label>
                        <input value={t.description ?? ''} disabled={readOnly} onBlur={seal}
                            onChange={(e) => apply((x) => cmd.updateTransition(x, t.id, { description: e.target.value }), `t:${t.id}:description`)}
                            className={clsx(inputCls, 'w-full')} />
                    </div>
                    <ConditionEditor
                        compact
                        label="Guard: taken only when this holds"
                        emptyHint="No guard: always taken when the event arrives in a source state."
                        sources={GUARD_SOURCES}
                        value={t.guard}
                        onChange={(g) => apply((x) => cmd.updateTransition(x, t.id, { guard: g }), `t:${t.id}:guard`)}
                    />
                    <p className="text-[11px] text-gray-400 dark:text-slate-500 -mt-2">
                        <b>event</b> reads the event's attributes, <b>attribute</b> the instance's stored attributes (before this transition), <b>instance</b> one of state, key and eventCount.
                    </p>
                    <StoreRules d={d} t={t} readOnly={readOnly} />
                </div>
            )}
            {events.length > 0 && index === 0 && (
                <datalist id="sm-events">{events.map((e) => <option key={e} value={e} />)}</datalist>
            )}
        </div>
    )
}

function Transitions({ d, readOnly, problems }: { d: StateMachine; readOnly: boolean; problems: Problems }) {
    const apply = useDesigner((s) => s.apply)
    const select = useDesigner((s) => s.select)
    const events = cmd.eventNames(d)
    return (
        <Card
            title={`Transitions (${d.transitions.length})`}
            className="mt-4"
            actions={!readOnly && (
                <button type="button" className={smallBtn} disabled={d.states.length === 0} onClick={() => {
                    const from = d.initialState || d.states[0]?.name
                    let id = ''
                    apply((x) => { const r = cmd.addTransition(x, from, from); id = r.id; return r.draft })
                    if (id) select({ kind: 'transition', id })
                }}><Plus className="w-3 h-3" /> Transition</button>
            )}
        >
            {d.transitions.length === 0 ? (
                <p className="text-xs text-gray-400 dark:text-slate-500">
                    A transition moves an instance from one state to another when an event arrives. They are tried in this order; the first whose guard holds is taken.
                </p>
            ) : (
                <div className="space-y-1">
                    {d.transitions.map((t, i) => (
                        <TransitionRow key={t.id} d={d} t={t} index={i} readOnly={readOnly} problems={problems} events={events} />
                    ))}
                </div>
            )}
        </Card>
    )
}

export default function MachineTableEditor({ readOnly, problems, counts }: {
    readOnly: boolean
    problems: Problems
    counts?: Record<string, number>
}) {
    const d = useDesigner((s) => s.draft)
    if (!d) return null
    return (
        <div>
            <Settings d={d} readOnly={readOnly} problems={problems} />
            <States d={d} readOnly={readOnly} problems={problems} counts={counts} />
            <Attributes d={d} readOnly={readOnly} problems={problems} />
            <Transitions d={d} readOnly={readOnly} problems={problems} />
            {d.states.some((s) => s.final) && (
                <p className="mt-2 text-xs text-gray-400 dark:text-slate-500 flex items-center gap-1">
                    <Flag className="w-3 h-3" /> An instance in a final state takes no more events.
                </p>
            )}
        </div>
    )
}
