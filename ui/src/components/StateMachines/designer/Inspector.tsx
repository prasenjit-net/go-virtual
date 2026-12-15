/**
 * Beside the canvas: edit what is selected. A state, a transition (all of
 * it, whichever edge was clicked), or the machine's settings and
 * attributes. Every field is a command on the draft.
 */
import { useEffect, useRef } from 'react'
import { ArrowDown, ArrowUp, Flag, Play, Plus, Trash2 } from 'lucide-react'
import clsx from 'clsx'
import ConditionEditor, { GUARD_SOURCES } from '../../shared/ConditionEditor'
import type { MachineAttrType, StateMachine } from '../../../types'
import { FromPicker, NameInput, StoreRules, TriggerInput } from '../MachineTableEditor'
import * as cmd from '../model/commands'
import { deleteSelection } from '../model/canvasEdits'
import { useDesigner } from '../store'
import { TypedValueInput, inputCls, smallBtn } from '../ui'

const label = 'block text-[11px] font-medium text-gray-500 dark:text-slate-400 mb-0.5'

function Section({ title, children }: { title: string; children: React.ReactNode }) {
    return (
        <div className="bg-white dark:bg-slate-900 rounded-xl shadow-sm border border-gray-200 dark:border-slate-800 p-3 space-y-3 text-xs">
            <p className="text-sm font-semibold text-gray-900 dark:text-slate-100">{title}</p>
            {children}
        </div>
    )
}

function StateInspector({ d, name, readOnly, counts, onViewInstances }: {
    d: StateMachine; name: string; readOnly: boolean; counts?: Record<string, number>; onViewInstances: () => void
}) {
    const apply = useDesigner((s) => s.apply)
    const seal = useDesigner((s) => s.seal)
    const select = useDesigner((s) => s.select)
    const s = d.states.find((x) => x.name === name)
    if (!s) return null
    const live = counts?.[name] ?? 0
    const remove = () => {
        const r = deleteSelection(d, { kind: 'state', name }, counts)
        if (!r || (r.confirm && !window.confirm(r.confirm))) return
        apply(() => r.draft)
        select(null)
    }
    return (
        <Section title="State">
            <div>
                <label className={label}>Name</label>
                <NameInput value={s.name} disabled={readOnly} className="w-full"
                    onCommit={(v) => {
                        const before = useDesigner.getState().draft
                        apply((x) => cmd.renameState(x, name, v))
                        const changed = before !== useDesigner.getState().draft
                        if (changed) select({ kind: 'state', name: v.trim() })
                        return changed
                    }} />
            </div>
            <div>
                <label className={label}>Description</label>
                <input value={s.description ?? ''} disabled={readOnly} onBlur={seal}
                    onChange={(e) => apply((x) => cmd.updateState(x, name, { description: e.target.value }), `state:${name}:description`)}
                    className={clsx(inputCls, 'w-full')} />
            </div>
            <div className="flex items-center gap-3 flex-wrap">
                <label className="flex items-center gap-1.5 text-gray-700 dark:text-slate-300">
                    <input type="checkbox" checked={!!s.final} disabled={readOnly}
                        onChange={(e) => apply((x) => cmd.setFinal(x, name, e.target.checked))} />
                    <Flag className="w-3 h-3" /> Final
                </label>
                {d.initialState === name
                    ? <span className="text-gray-500">Initial state</span>
                    : <button type="button" className={smallBtn} disabled={readOnly} onClick={() => apply((x) => cmd.setInitial(x, name))}>
                        <Play className="w-3 h-3" /> Make initial
                    </button>}
            </div>
            {counts && (
                <p className="text-gray-500">
                    {live} live instance{live === 1 ? '' : 's'}
                    {live > 0 && <button type="button" className="ml-2 text-indigo-600 hover:underline" onClick={onViewInstances}>view</button>}
                </p>
            )}
            {!readOnly && (
                <button type="button" className={clsx(smallBtn, 'text-red-600')} onClick={remove}>
                    <Trash2 className="w-3 h-3" /> Delete state
                </button>
            )}
        </Section>
    )
}

function TransitionInspector({ d, id, readOnly, focusEvent }: { d: StateMachine; id: string; readOnly: boolean; focusEvent: boolean }) {
    const apply = useDesigner((s) => s.apply)
    const seal = useDesigner((s) => s.seal)
    const select = useDesigner((s) => s.select)
    const eventRef = useRef<HTMLInputElement>(null)
    useEffect(() => {
        if (focusEvent) { eventRef.current?.focus(); eventRef.current?.select() }
    }, [focusEvent, id])
    const index = d.transitions.findIndex((x) => x.id === id)
    const t = d.transitions[index]
    if (!t) return null
    const events = cmd.eventNames(d)
    return (
        <Section title={`Transition ${t.id}`}>
            <div>
                <label className={label}>{t.after ? 'Taken after' : 'Event'}</label>
                <TriggerInput t={t} readOnly={readOnly} list="sm-inspector-events" inputRef={eventRef} className="w-full" />
                <datalist id="sm-inspector-events">{events.map((e) => <option key={e} value={e} />)}</datalist>
                {t.after && (
                    <p className="mt-1 text-[11px] text-gray-400 dark:text-slate-500">
                        Taken on its own once an instance has been in a source state this long, when it is next read or sent an event.
                        The guard can read the instance and its attributes; there is no event.
                    </p>
                )}
            </div>
            <div className="grid grid-cols-2 gap-2">
                <div>
                    <label className={label}>From</label>
                    <FromPicker d={d} t={t} readOnly={readOnly} />
                </div>
                <div>
                    <label className={label}>To</label>
                    <select value={t.to} disabled={readOnly} className={clsx(inputCls, 'w-full font-mono')}
                        onChange={(e) => apply((x) => cmd.updateTransition(x, id, { to: e.target.value }))}>
                        {d.states.map((s) => <option key={s.name} value={s.name}>{s.name}</option>)}
                    </select>
                </div>
            </div>
            <div className="flex items-center gap-2 text-gray-500">
                Tried {index + 1} of {d.transitions.length}
                {!readOnly && (
                    <>
                        <button type="button" className={smallBtn} title="Try earlier" disabled={index === 0}
                            onClick={() => apply((x) => cmd.moveTransition(x, id, -1))}><ArrowUp className="w-3 h-3" /></button>
                        <button type="button" className={smallBtn} title="Try later" disabled={index === d.transitions.length - 1}
                            onClick={() => apply((x) => cmd.moveTransition(x, id, 1))}><ArrowDown className="w-3 h-3" /></button>
                    </>
                )}
            </div>
            <div>
                <label className={label}>Description</label>
                <input value={t.description ?? ''} disabled={readOnly} onBlur={seal}
                    onChange={(e) => apply((x) => cmd.updateTransition(x, id, { description: e.target.value }), `t:${id}:description`)}
                    className={clsx(inputCls, 'w-full')} />
            </div>
            <ConditionEditor compact label="Guard" emptyHint="No guard: always taken."
                sources={GUARD_SOURCES} value={t.guard}
                onChange={(g) => apply((x) => cmd.updateTransition(x, id, { guard: g }), `t:${id}:guard`)} />
            <StoreRules d={d} t={t} readOnly={readOnly} />
            {!readOnly && (
                <button type="button" className={clsx(smallBtn, 'text-red-600')}
                    onClick={() => {
                        const r = deleteSelection(d, { kind: 'transition', id })
                        if (!r || (r.confirm && !window.confirm(r.confirm))) return
                        apply(() => r.draft)
                        select(null)
                    }}>
                    <Trash2 className="w-3 h-3" /> Delete transition
                </button>
            )}
        </Section>
    )
}

function MachineInspector({ d, readOnly }: { d: StateMachine; readOnly: boolean }) {
    const apply = useDesigner((s) => s.apply)
    const seal = useDesigner((s) => s.seal)
    return (
        <>
            <Section title="Machine">
                <div>
                    <label className={label}>Name</label>
                    <input value={d.name} disabled={readOnly} onBlur={seal}
                        onChange={(e) => apply((x) => cmd.updateMachine(x, { name: e.target.value }), 'machine:name')}
                        className={clsx(inputCls, 'w-full font-mono')} />
                </div>
                <div>
                    <label className={label}>Description</label>
                    <input value={d.description ?? ''} disabled={readOnly} onBlur={seal}
                        onChange={(e) => apply((x) => cmd.updateMachine(x, { description: e.target.value }), 'machine:description')}
                        className={clsx(inputCls, 'w-full')} />
                </div>
                <div>
                    <label className={label}>Instances are kept</label>
                    <select value={d.visibility} disabled={readOnly} className={clsx(inputCls, 'w-full')}
                        onChange={(e) => apply((x) => cmd.updateMachine(x, { visibility: e.target.value as StateMachine['visibility'] }))}>
                        <option value="session">per session</option>
                        <option value="global">globally</option>
                    </select>
                </div>
                <div>
                    <label className={label}>Event for a missing instance</label>
                    <select value={d.onMissingInstance} disabled={readOnly} className={clsx(inputCls, 'w-full')}
                        onChange={(e) => apply((x) => cmd.updateMachine(x, { onMissingInstance: e.target.value as StateMachine['onMissingInstance'] }))}>
                        <option value="create">creates it</option>
                        <option value="reject">is rejected</option>
                    </select>
                </div>
            </Section>
            <Section title={`Attributes (${d.attributes.length})`}>
                {d.attributes.length === 0 && <p className="text-gray-400">None. Transitions store attributes with store rules.</p>}
                {d.attributes.map((a) => (
                    <div key={a.name} className="flex items-center gap-1">
                        <NameInput value={a.name} disabled={readOnly} className="w-24"
                            onCommit={(v) => {
                                const before = useDesigner.getState().draft
                                apply((x) => cmd.renameAttribute(x, a.name, v))
                                return before !== useDesigner.getState().draft
                            }} />
                        <select value={a.type} disabled={readOnly} className={inputCls}
                            onChange={(e) => apply((x) => cmd.updateAttribute(x, a.name, { type: e.target.value as MachineAttrType, default: undefined }))}>
                            <option value="string">string</option>
                            <option value="number">number</option>
                            <option value="boolean">boolean</option>
                        </select>
                        <TypedValueInput type={a.type} value={a.default} placeholder="default" className="w-16 flex-1"
                            onChange={(v) => apply((x) => cmd.updateAttribute(x, a.name, { default: v }), `attr:${a.name}:default`)} />
                        {!readOnly && (
                            <button type="button" className="text-gray-400 hover:text-red-500" title="Delete attribute"
                                onClick={() => apply((x) => cmd.deleteAttributes(x, [a.name]))}>
                                <Trash2 className="w-3.5 h-3.5" />
                            </button>
                        )}
                    </div>
                ))}
                {!readOnly && (
                    <button type="button" className={smallBtn} onClick={() => apply((x) => cmd.addAttribute(x).draft)}>
                        <Plus className="w-3 h-3" /> Attribute
                    </button>
                )}
            </Section>
        </>
    )
}

export default function Inspector({ readOnly, counts, focusEvent, onViewInstances }: {
    readOnly: boolean
    counts?: Record<string, number>
    /** A transition was just drawn: focus its event field. */
    focusEvent: boolean
    onViewInstances: () => void
}) {
    const d = useDesigner((s) => s.draft)
    const sel = useDesigner((s) => s.selection)
    if (!d) return null
    if (sel?.kind === 'state') return <StateInspector key={sel.name} d={d} name={sel.name} readOnly={readOnly} counts={counts} onViewInstances={onViewInstances} />
    if (sel?.kind === 'transition') return <TransitionInspector key={sel.id} d={d} id={sel.id} readOnly={readOnly} focusEvent={focusEvent} />
    return <MachineInspector d={d} readOnly={readOnly} />
}
