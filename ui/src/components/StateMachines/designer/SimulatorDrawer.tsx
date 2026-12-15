/**
 * The simulator: choose where an instance starts, send events, and watch the
 * path on the diagram. Runs use the draft, not the saved machine, and store
 * nothing. Every change (a new event, a step back, an edit to the draft)
 * replays the whole list, so what is shown is always what the draft does.
 */
import { useEffect, useMemo, useState } from 'react'
import { ChevronDown, ChevronUp, Clock, FlaskConical, Loader2, Play, RotateCcw, Undo2, X } from 'lucide-react'
import clsx from 'clsx'
import { stateMachinesApi } from '../../../services/api'
import type { MachineAttrValue, SimulateInput, SimulateStep, StateEventInput, StateMachine } from '../../../types'
import { ANY } from '../model/commands'
import { MAX_SIM_EVENTS, NEW_INSTANCE, durationMs, eventsFrom, fitStart, isWait, simPath, simulateRequest, timersFrom, type SimStart } from '../model/simulation'
import type { Overlays } from '../model/toFlow'
import { StatusBadge, TypedValueInput, inputCls, primaryBtn, showValue, smallBtn } from '../ui'

interface Run {
    steps: SimulateStep[]
    pending: boolean
    error?: string
}

const OPEN_KEY = 'sm.simulator'

/** Parses the event attributes field: blank, or a JSON object. */
export function parseEventAttributes(text: string): { attributes?: Record<string, unknown> } | { error: string } {
    if (text.trim() === '') return {}
    try {
        const v: unknown = JSON.parse(text)
        if (typeof v === 'object' && v !== null && !Array.isArray(v)) return { attributes: v as Record<string, unknown> }
    } catch {
        // reported below
    }
    return { error: 'Event attributes must be a JSON object, such as {"amount": 10}.' }
}

export default function SimulatorDrawer({ draft, blocked, onPath }: {
    draft: StateMachine
    /** Why a run cannot be made now (lint errors), or empty. */
    blocked: string
    onPath: (p: Overlays['active'] | undefined) => void
}) {
    const [open, setOpen] = useState(() => localStorage.getItem(OPEN_KEY) === 'open')
    const [startRaw, setStart] = useState<SimStart>(NEW_INSTANCE)
    const [events, setEvents] = useState<SimulateInput[]>([])
    const [cursor, setCursor] = useState<number | null>(null)
    const [run, setRun] = useState<Run>({ steps: [], pending: false })
    const [eventText, setEventText] = useState('')
    const [attrText, setAttrText] = useState('')
    const [idemKey, setIdemKey] = useState('')
    const [waitText, setWaitText] = useState('')
    const [inputError, setInputError] = useState('')

    const toggle = () => {
        const next = !open
        setOpen(next)
        localStorage.setItem(OPEN_KEY, next ? 'open' : 'closed')
    }

    // A start whose state was renamed or deleted falls back to a new instance.
    const start = useMemo(() => fitStart(draft, startRaw), [draft, startRaw])

    useEffect(() => {
        if (!open || blocked || events.length === 0) {
            setRun((r) => (r.steps.length === 0 && !r.pending && !r.error ? r : { steps: [], pending: false }))
            return
        }
        const ctrl = new AbortController()
        setRun((r) => ({ ...r, pending: true }))
        const timer = window.setTimeout(() => {
            stateMachinesApi.simulate(simulateRequest(draft, start, events), ctrl.signal)
                .then((r) => setRun({ steps: r.steps ?? [], pending: false }))
                .catch((err: Error) => {
                    if (err.name === 'AbortError') return
                    setRun({ steps: [], pending: false, error: err.message })
                })
        }, 250)
        return () => { window.clearTimeout(timer); ctrl.abort() }
    }, [open, blocked, draft, start, events])

    // A run still in flight may answer for more events than are left after a step back.
    const steps = useMemo(
        () => (run.steps.length <= events.length ? run.steps : run.steps.slice(0, events.length)),
        [run.steps, events.length],
    )
    const shown = cursor === null ? steps.length - 1 : Math.min(cursor, steps.length - 1)
    const path = useMemo(() => simPath(draft, start, steps, shown), [draft, start, steps, shown])

    useEffect(() => {
        onPath(open && !blocked ? path : undefined)
    }, [open, blocked, path, onPath])
    useEffect(() => () => onPath(undefined), [onPath])

    const here = path.state
    const suggestions = useMemo(() => eventsFrom(draft, here), [draft, here])
    const timers = useMemo(() => timersFrom(draft, here), [draft, here])

    const send = (name = eventText.trim()) => {
        if (!name) return
        const a = parseEventAttributes(attrText)
        if ('error' in a) { setInputError(a.error); return }
        if (events.length >= MAX_SIM_EVENTS) { setInputError(`At most ${MAX_SIM_EVENTS} events can be simulated at once.`); return }
        setInputError('')
        const ev: StateEventInput = { event: name }
        if (a.attributes) ev.attributes = a.attributes
        if (idemKey.trim()) ev.idempotencyKey = idemKey.trim()
        setEvents((es) => [...es, ev])
        setCursor(null)
        setEventText('')
        setIdemKey('')
    }
    /** Lets time pass: the timed transitions that fall due are taken. */
    const wait = (text = waitText.trim()) => {
        if (!text) return
        if (!(durationMs(text) > 0)) { setInputError(`"${text}" is not a duration: use one such as 30s, 5m or 1h30m.`); return }
        if (events.length >= MAX_SIM_EVENTS) { setInputError(`At most ${MAX_SIM_EVENTS} events can be simulated at once.`); return }
        setInputError('')
        setEvents((es) => [...es, { wait: text }])
        setCursor(null)
        setWaitText('')
    }
    const back = () => { setEvents((es) => es.slice(0, -1)); setCursor(null) }
    const restart = () => { setEvents([]); setCursor(null) }
    const chooseStart = (s: SimStart) => { setStart(s); setCursor(null) }

    const selected = shown >= 0 ? steps[shown] : undefined

    return (
        <section className="mt-3 rounded-xl border border-gray-200 dark:border-slate-800 bg-white dark:bg-slate-900" aria-label="Simulator">
            <button type="button" onClick={toggle} aria-expanded={open}
                className="w-full flex items-center gap-2 px-4 py-2 text-sm font-semibold text-gray-800 dark:text-slate-200">
                <FlaskConical className="w-4 h-4 text-emerald-500" /> Simulate
                {open && here && <span className="font-normal text-xs text-gray-500 dark:text-slate-400">now in <span className="font-mono">{here}</span></span>}
                {run.pending && <Loader2 className="w-3.5 h-3.5 animate-spin text-gray-400" />}
                <span className="ml-auto">{open ? <ChevronDown className="w-4 h-4" /> : <ChevronUp className="w-4 h-4" />}</span>
            </button>
            {open && (
                <div className="px-4 pb-4 border-t border-gray-100 dark:border-slate-800 pt-3 space-y-3">
                    <p className="text-xs text-gray-500 dark:text-slate-400">
                        Runs the unsaved draft with the same engine as real requests. Nothing is stored, and guards read only
                        the event, the instance's attributes and the instance.
                    </p>
                    <StartPicker draft={draft} start={start} onChange={chooseStart} />

                    {blocked ? (
                        <p className="text-sm text-amber-700 dark:text-amber-400">{blocked}</p>
                    ) : (
                        <>
                            <div className="flex flex-wrap items-end gap-2">
                                <label className="text-xs text-gray-500 dark:text-slate-400">
                                    Event
                                    <input className={clsx(inputCls, 'block w-40 font-mono mt-0.5')} value={eventText} list="sim-events"
                                        aria-label="Event to send"
                                        onChange={(e) => setEventText(e.target.value)}
                                        onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); send() } }} />
                                    <datalist id="sim-events">
                                        {suggestions.map((s) => <option key={s} value={s} />)}
                                    </datalist>
                                </label>
                                <label className="text-xs text-gray-500 dark:text-slate-400">
                                    Attributes
                                    <input className={clsx(inputCls, 'block w-56 font-mono mt-0.5')} value={attrText} placeholder='{"amount": 10}'
                                        onChange={(e) => setAttrText(e.target.value)}
                                        onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); send() } }} />
                                </label>
                                <label className="text-xs text-gray-500 dark:text-slate-400">
                                    Idempotency key
                                    <input className={clsx(inputCls, 'block w-32 font-mono mt-0.5')} value={idemKey} placeholder="optional"
                                        onChange={(e) => setIdemKey(e.target.value)}
                                        onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); send() } }} />
                                </label>
                                <button type="button" className={primaryBtn} onClick={() => send()} disabled={!eventText.trim()}>
                                    <Play className="w-3.5 h-3.5" /> Send
                                </button>
                                <label className="text-xs text-gray-500 dark:text-slate-400">
                                    Wait
                                    <input className={clsx(inputCls, 'block w-20 font-mono mt-0.5')} value={waitText} placeholder="30s"
                                        aria-label="Time to let pass"
                                        onChange={(e) => setWaitText(e.target.value)}
                                        onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); wait() } }} />
                                </label>
                                <button type="button" className={smallBtn} onClick={() => wait()} disabled={!waitText.trim()} title="Let time pass: timed transitions that fall due are taken">
                                    <Clock className="w-3.5 h-3.5" /> Wait
                                </button>
                                <button type="button" className={smallBtn} onClick={back} disabled={events.length === 0} title="Remove the last event">
                                    <Undo2 className="w-3.5 h-3.5" /> Step back
                                </button>
                                <button type="button" className={smallBtn} onClick={restart} disabled={events.length === 0} title="Remove every event">
                                    <RotateCcw className="w-3.5 h-3.5" /> Restart
                                </button>
                            </div>
                            {suggestions.length > 0 && (
                                <div className="flex flex-wrap items-center gap-1 text-xs">
                                    <span className="text-gray-400 dark:text-slate-500">From {here ?? `${draft.initialState} (new)`}:</span>
                                    {suggestions.map((s) => (
                                        <button key={s} type="button" onClick={() => send(s)}
                                            className="px-1.5 py-0.5 rounded font-mono bg-emerald-50 text-emerald-700 hover:bg-emerald-100 dark:bg-emerald-950 dark:text-emerald-300 dark:hover:bg-emerald-900">
                                            {s}
                                        </button>
                                    ))}
                                    {draft.transitions.some((t) => t.event === ANY) && (
                                        <span className="text-gray-400 dark:text-slate-500">· any other event may match a <span className="font-mono">*</span> transition</span>
                                    )}
                                </div>
                            )}
                            {timers.length > 0 && (
                                <div className="flex flex-wrap items-center gap-1 text-xs">
                                    <span className="text-gray-400 dark:text-slate-500">Timers from {here}:</span>
                                    {timers.map((t) => (
                                        <button key={t} type="button" onClick={() => wait(t)}
                                            className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded font-mono bg-sky-50 text-sky-700 hover:bg-sky-100 dark:bg-sky-950 dark:text-sky-300 dark:hover:bg-sky-900">
                                            <Clock className="w-3 h-3" /> wait {t}
                                        </button>
                                    ))}
                                </div>
                            )}
                            {inputError && <p className="text-xs text-red-600">{inputError}</p>}
                            {run.error && <p className="text-xs text-red-600">{run.error}</p>}

                            {events.length > 0 && (
                                <div className="grid grid-cols-1 md:grid-cols-[1fr_1fr] gap-3">
                                    <ol className="text-xs divide-y divide-gray-100 dark:divide-slate-800 border border-gray-100 dark:border-slate-800 rounded-lg max-h-64 overflow-auto">
                                        <li>
                                            <button type="button" onClick={() => setCursor(-1)}
                                                className={clsx('w-full text-left px-2 py-1 text-gray-500 dark:text-slate-400', shown === -1 && 'bg-indigo-50 dark:bg-indigo-950')}>
                                                Start: {start.state ? <span className="font-mono">{start.state}</span> : 'no instance yet'}
                                            </button>
                                        </li>
                                        {events.map((ev, i) => {
                                            const s = steps[i]
                                            return (
                                                <li key={i}>
                                                    <button type="button" onClick={() => setCursor(i === steps.length - 1 ? null : i)}
                                                        className={clsx('w-full text-left px-2 py-1 flex items-center gap-2', shown === i && 'bg-indigo-50 dark:bg-indigo-950')}>
                                                        <span className="w-5 text-right text-gray-400">{i + 1}</span>
                                                        <span className="font-mono">{isWait(ev) ? `wait ${ev.wait}` : ev.event}</span>
                                                        {s ? <StatusBadge status={s.result._status} /> : <Loader2 className="w-3 h-3 animate-spin text-gray-400" />}
                                                        {s && s.result._status === 'applied' && (
                                                            <span className="font-mono text-gray-500 dark:text-slate-400 truncate">
                                                                {s.result.previousState} → {s.result.state}
                                                            </span>
                                                        )}
                                                        {s && s.result._status !== 'applied' && s.result.reason && (
                                                            <span className="text-gray-500 dark:text-slate-400 truncate">{s.result.reason}</span>
                                                        )}
                                                    </button>
                                                </li>
                                            )
                                        })}
                                    </ol>
                                    <StepDetail step={selected} index={shown} />
                                </div>
                            )}
                        </>
                    )}
                </div>
            )}
        </section>
    )
}

function StartPicker({ draft, start, onChange }: { draft: StateMachine; start: SimStart; onChange: (s: SimStart) => void }) {
    return (
        <div className="flex flex-wrap items-end gap-2">
            <label className="text-xs text-gray-500 dark:text-slate-400">
                Start from
                <select className={clsx(inputCls, 'block mt-0.5 font-mono')} value={start.state}
                    aria-label="Start from"
                    onChange={(e) => onChange({ state: e.target.value, attributes: e.target.value ? start.attributes : {} })}>
                    <option value="">no instance ({draft.onMissingInstance === 'reject' ? 'events are rejected' : `created in ${draft.initialState}`})</option>
                    {draft.states.map((s) => <option key={s.name} value={s.name}>{s.name}</option>)}
                </select>
            </label>
            {start.state && draft.attributes.map((a) => (
                <label key={a.name} className="text-xs text-gray-500 dark:text-slate-400">
                    <span className="font-mono">{a.name}</span>
                    <TypedValueInput type={a.type} className="block w-28 mt-0.5"
                        value={start.attributes[a.name] as MachineAttrValue | undefined}
                        placeholder={a.default !== undefined ? showValue(a.default) : 'unset'}
                        onChange={(v) => {
                            const attributes = { ...start.attributes }
                            if (v === undefined) delete attributes[a.name]
                            else attributes[a.name] = v
                            onChange({ ...start, attributes })
                        }} />
                </label>
            ))}
            {start.state && Object.keys(start.attributes).length > 0 && (
                <button type="button" className={smallBtn} onClick={() => onChange({ ...start, attributes: {} })} title="Clear the start attributes">
                    <X className="w-3.5 h-3.5" />
                </button>
            )}
        </div>
    )
}

function StepDetail({ step, index }: { step?: SimulateStep; index: number }) {
    if (!step) {
        return <p className="text-xs text-gray-400 dark:text-slate-500 p-2">The instance before the first event.</p>
    }
    const r = step.result
    return (
        <div className="text-xs space-y-2 border border-gray-100 dark:border-slate-800 rounded-lg p-2 max-h-64 overflow-auto">
            <div className="flex items-center gap-2">
                <span className="text-gray-400">Step {index + 1}</span>
                <span className="font-mono">{step.wait ? `wait ${step.wait}` : step.event}</span>
                <StatusBadge status={r._status} />
                {r.created && <span className="text-emerald-600 dark:text-emerald-400">created the instance</span>}
            </div>
            {(r.reason || r.detail) && (
                <p className="text-gray-600 dark:text-slate-300">
                    {r.reason}{r.detail ? `: ${r.detail}` : ''}
                </p>
            )}
            {step.timed && step.timed.length > 0 && (
                <div>
                    <div className="text-gray-500 dark:text-slate-400 mb-0.5">{step.wait ? 'Timed transitions taken' : 'Timed transitions taken first'}</div>
                    <ul className="space-y-0.5">
                        {step.timed.map((t, i) => (
                            <li key={i} className="font-mono flex items-center gap-1.5">
                                <Clock className="w-3 h-3 text-sky-500" /> {t.transition}: {t.from} → {t.to}
                            </li>
                        ))}
                    </ul>
                </div>
            )}
            {step.wait && r.reason === 'nothing_due' && <p className="text-gray-500 dark:text-slate-400">No timed transition fell due.</p>}
            {r.candidates && r.candidates.length > 0 && (
                <div>
                    <div className="text-gray-500 dark:text-slate-400 mb-0.5">Transitions tried, in order</div>
                    <ul className="space-y-0.5">
                        {r.candidates.map((c) => (
                            <li key={c.transition} className="font-mono flex items-center gap-1.5">
                                <span className={c.guardHeld ? 'text-emerald-600' : 'text-red-500'}>{c.guardHeld ? '✓' : '✗'}</span>
                                {c.transition} → {c.to}
                                {!c.guardHeld && <span className="font-sans text-gray-400">guard did not hold</span>}
                            </li>
                        ))}
                    </ul>
                </div>
            )}
            {step.instance ? (
                <div>
                    <div className="text-gray-500 dark:text-slate-400 mb-0.5">
                        Instance: <span className="font-mono">{step.instance.state}</span>, version {step.instance.version}
                    </div>
                    {Object.keys(step.instance.attributes ?? {}).length > 0 ? (
                        <table className="font-mono">
                            <tbody>
                                {Object.entries(step.instance.attributes ?? {}).map(([k, v]) => (
                                    <tr key={k}><td className="pr-3 text-gray-500 dark:text-slate-400">{k}</td><td>{showValue(v)}</td></tr>
                                ))}
                            </tbody>
                        </table>
                    ) : (
                        <span className="text-gray-400 dark:text-slate-500">no attributes</span>
                    )}
                </div>
            ) : (
                <p className="text-gray-400 dark:text-slate-500">No instance yet.</p>
            )}
        </div>
    )
}
