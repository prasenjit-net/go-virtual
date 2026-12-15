/**
 * A machine's live instances: counts per state, a filtered list, and for one
 * instance its attributes and history, with sending an event, setting the
 * state, and deleting. Session machines list every session's instances
 * and their seeds, unless a session is given or the seeds are picked. A
 * seed is what a session sees for a key it has no instance of, until its
 * first applied event copies the seed into the session.
 */
import { useState } from 'react'
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Loader2, RefreshCw, Send, Trash2, X } from 'lucide-react'
import clsx from 'clsx'
import { ApiError, stateMachinesApi } from '../../services/api'
import type { StateInstance, StateMachine, StateResult } from '../../types'
import { eventNames } from './model/commands'
import { Card, StatusBadge, inputCls, primaryBtn, sessionOfScope, showValue, smallBtn } from './ui'

function parseJSONObject(text: string): Record<string, unknown> | string {
    if (!text.trim()) return {}
    try {
        const v = JSON.parse(text)
        if (v && typeof v === 'object' && !Array.isArray(v)) return v as Record<string, unknown>
        return 'Give a JSON object, such as {"amount": 10}.'
    } catch (e) {
        return (e as Error).message
    }
}

function unavailable(err: unknown) {
    return err instanceof ApiError && err.status === 503
}

/** How a scope reads in the browser: a session's ID, "seed", or nothing. */
function scopeLabel(scope: string): string {
    if (scope === 'seed') return 'seed'
    const s = sessionOfScope(scope)
    return s ? `session ${s}` : ''
}

function InstanceDetail({ m, key_, scope, onClose }: {
    m: StateMachine; key_: string; scope: string; onClose: () => void
}) {
    const queryClient = useQueryClient()
    const q = useQuery({
        queryKey: ['smInstance', m.id, scope, key_],
        queryFn: () => stateMachinesApi.instance(m.id, key_, scope),
        retry: false,
    })
    const refresh = () => {
        queryClient.invalidateQueries({ queryKey: ['smInstance', m.id] })
        queryClient.invalidateQueries({ queryKey: ['smInstances', m.id] })
        queryClient.invalidateQueries({ queryKey: ['smSummary', m.id] })
    }
    const [event, setEvent] = useState(eventNames(m)[0] ?? '')
    const [attrs, setAttrs] = useState('')
    const [idem, setIdem] = useState('')
    const [result, setResult] = useState<StateResult | null>(null)
    const send = useMutation({
        mutationFn: () => {
            const a = parseJSONObject(attrs)
            if (typeof a === 'string') throw new Error(a)
            return stateMachinesApi.sendEvent(m.id, key_, { event, attributes: a, idempotencyKey: idem || undefined }, scope)
        },
        onSuccess: (r) => { setResult(r); refresh() },
    })
    const inst = q.data
    const [setTo, setSetTo] = useState('')
    const [setAttrsText, setSetAttrsText] = useState('')
    const put = useMutation({
        mutationFn: () => {
            const a = setAttrsText.trim() ? parseJSONObject(setAttrsText) : undefined
            if (typeof a === 'string') throw new Error(a)
            return stateMachinesApi.setInstance(m.id, key_, { state: setTo || inst?.state || m.initialState, attributes: a }, inst?.version ?? 0, scope)
        },
        onSuccess: () => { setSetAttrsText(''); refresh() },
    })
    const del = useMutation({
        mutationFn: () => stateMachinesApi.deleteInstance(m.id, key_, scope),
        onSuccess: () => { refresh(); onClose() },
    })
    const missing = q.error instanceof ApiError && q.error.status === 404

    return (
        <div className="border border-gray-200 dark:border-slate-700 rounded-lg p-4 space-y-4">
            <div className="flex items-center gap-2">
                <h4 className="font-mono text-sm font-semibold text-gray-900 dark:text-slate-100">{key_}</h4>
                {scopeLabel(scope) && <span className="text-xs text-gray-500">{scopeLabel(scope)}</span>}
                {inst && <span className="text-xs px-1.5 py-0.5 rounded bg-indigo-100 dark:bg-indigo-900/30 text-indigo-700 dark:text-indigo-300 font-mono">{inst.state}</span>}
                {inst?.unknownState && <span className="text-xs text-red-600">the machine no longer has this state</span>}
                <button type="button" onClick={onClose} className="ml-auto p-1 text-gray-400 hover:text-gray-600"><X className="w-4 h-4" /></button>
            </div>
            {q.isLoading && <Loader2 className="w-4 h-4 animate-spin text-gray-400" />}
            {missing && scope === 'seed' && <p className="text-xs text-gray-500">No seed with this key yet. Setting the state creates one: every session then sees it until its first event copies it.</p>}
            {missing && scope !== 'seed' && <p className="text-xs text-gray-500">No instance with this key yet. Sending an event {m.onMissingInstance === 'create' ? 'creates it' : 'is rejected: this machine does not create instances on a missing key'}, and setting the state creates it.</p>}
            {inst && (
                <div className="grid grid-cols-1 md:grid-cols-2 gap-4 text-xs">
                    <div>
                        <p className="font-medium text-gray-600 dark:text-slate-400 mb-1">Attributes</p>
                        {Object.keys(inst.attributes).length === 0 ? <p className="text-gray-400 italic">none</p> : (
                            <table className="font-mono">
                                <tbody>
                                    {Object.entries(inst.attributes).map(([k, v]) => (
                                        <tr key={k}><td className="pr-3 text-gray-500">{k}</td><td className="text-gray-800 dark:text-slate-200">{showValue(v)}</td></tr>
                                    ))}
                                </tbody>
                            </table>
                        )}
                        <p className="mt-2 text-gray-500">version {inst.version} · {inst.eventCount} event{inst.eventCount === 1 ? '' : 's'}</p>
                        {inst.stateSince && <p className="text-gray-500">in <span className="font-mono">{inst.state}</span> since {new Date(inst.stateSince).toLocaleString()}</p>}
                        <p className="text-gray-500">updated {new Date(inst.updatedAt).toLocaleString()}</p>
                        {inst.expiresAt && <p className="text-gray-500">expires {new Date(inst.expiresAt).toLocaleString()}</p>}
                    </div>
                    <div>
                        <p className="font-medium text-gray-600 dark:text-slate-400 mb-1">History (newest last)</p>
                        {inst.history.length === 0 ? <p className="text-gray-400 italic">none</p> : (
                            <ol className="space-y-0.5 font-mono max-h-48 overflow-y-auto">
                                {inst.history.map((h, i) => (
                                    <li key={i} className="text-gray-700 dark:text-slate-300">
                                        <span className="text-gray-400">{new Date(h.at).toLocaleTimeString()}</span> {h.from || '∅'} → {h.to} <span className="text-gray-500">({h.event || 'timer'})</span>
                                    </li>
                                ))}
                            </ol>
                        )}
                    </div>
                </div>
            )}
            <div className="border-t border-gray-100 dark:border-slate-800 pt-3 space-y-2">
                <p className="text-xs font-medium text-gray-600 dark:text-slate-400">Send an event, as a bound request would</p>
                <div className="flex flex-wrap items-center gap-2">
                    <input value={event} onChange={(e) => setEvent(e.target.value)} list="sm-browser-events" placeholder="event" className={clsx(inputCls, 'w-36 font-mono')} />
                    <datalist id="sm-browser-events">{eventNames(m).map((e) => <option key={e} value={e} />)}</datalist>
                    <input value={attrs} onChange={(e) => setAttrs(e.target.value)} placeholder='attributes: {"amount": 10}' className={clsx(inputCls, 'flex-1 min-w-48 font-mono')} />
                    <input value={idem} onChange={(e) => setIdem(e.target.value)} placeholder="idempotency key" className={clsx(inputCls, 'w-36')} />
                    <button type="button" onClick={() => send.mutate()} disabled={!event || send.isPending} className={primaryBtn}>
                        <Send className="w-3.5 h-3.5" /> Send
                    </button>
                </div>
                {send.error && <p className="text-xs text-red-600">{(send.error as Error).message}</p>}
                {result && (
                    <div className="text-xs flex flex-wrap items-center gap-2">
                        <StatusBadge status={result._status} />
                        {result._status === 'applied' && <span className="font-mono">{result.created ? 'created in ' : `${result.previousState} → `}{result.state}</span>}
                        {result._status !== 'applied' && result.state && <span className="font-mono">in {result.state}</span>}
                        {result.reason && <span className="text-gray-600 dark:text-slate-400">{result.reason}{result.detail ? `: ${result.detail}` : ''}</span>}
                        {result.candidates.length > 0 && (
                            <span className="text-gray-500">tried {result.candidates.map((c) => `${c.transition}${c.guardHeld ? '✓' : '✗'}`).join(' ')}</span>
                        )}
                    </div>
                )}
            </div>
            <div className="border-t border-gray-100 dark:border-slate-800 pt-3 space-y-2">
                <p className="text-xs font-medium text-gray-600 dark:text-slate-400">Set directly, for seeding or repair (no transition is checked)</p>
                <div className="flex flex-wrap items-center gap-2">
                    <select aria-label="State to set" value={setTo || inst?.state || m.initialState} onChange={(e) => setSetTo(e.target.value)} className={clsx(inputCls, 'font-mono')}>
                        {m.states.map((s) => <option key={s.name} value={s.name}>{s.name}</option>)}
                    </select>
                    <input value={setAttrsText} onChange={(e) => setSetAttrsText(e.target.value)} placeholder="attributes (JSON object; empty keeps them)" className={clsx(inputCls, 'flex-1 min-w-48 font-mono')} />
                    <button type="button" onClick={() => put.mutate()} disabled={put.isPending} className={smallBtn}>Set</button>
                    {inst && (
                        <button type="button" onClick={() => { if (window.confirm(`Delete instance ${key_}?`)) del.mutate() }} className={clsx(smallBtn, 'text-red-600')}>
                            <Trash2 className="w-3 h-3" /> Delete
                        </button>
                    )}
                </div>
                {put.error && <p className="text-xs text-red-600">{(put.error as Error).message}</p>}
            </div>
        </div>
    )
}

export default function InstanceBrowser({ m }: { m: StateMachine }) {
    const queryClient = useQueryClient()
    const [session, setSession] = useState('')
    const [seeds, setSeeds] = useState(false)
    const [state, setState] = useState('')
    const [prefix, setPrefix] = useState('')
    const [open, setOpen] = useState<{ key: string; scope: string } | null>(null)
    const [newKey, setNewKey] = useState('')
    const isSession = m.visibility === 'session'
    // The scope picked: the seeds, one session, or (undefined) every scope.
    const scope = !isSession ? 'global' : seeds ? 'seed' : session ? `session:${session}` : undefined
    const scopeParam = isSession ? scope : undefined

    const summary = useQuery({
        queryKey: ['smSummary', m.id, scopeParam ?? ''],
        queryFn: () => stateMachinesApi.summary(m.id, scopeParam),
        retry: false,
    })
    const list = useInfiniteQuery({
        queryKey: ['smInstances', m.id, scopeParam ?? '', state, prefix],
        queryFn: ({ pageParam }) => stateMachinesApi.instances(m.id, { scope: scopeParam, state, prefix, cursor: pageParam, limit: 50 }),
        initialPageParam: '' as string,
        getNextPageParam: (last) => last.nextCursor || undefined,
        retry: false,
    })
    const reset = useMutation({
        mutationFn: () => stateMachinesApi.deleteInstances(m.id, scopeParam),
        onSuccess: () => {
            setOpen(null)
            queryClient.invalidateQueries({ queryKey: ['smInstances', m.id] })
            queryClient.invalidateQueries({ queryKey: ['smSummary', m.id] })
        },
    })

    if (unavailable(summary.error) || unavailable(list.error)) {
        return <Card title="Instances" className="mt-4"><p className="text-sm text-gray-500">This server keeps no state machine instances.</p></Card>
    }

    const instances: StateInstance[] = list.data?.pages.flatMap((p) => p.instances) ?? []
    const canReset = !!scope

    return (
        <Card
            title="Instances"
            className="mt-4"
            actions={
                <>
                    <button type="button" className={smallBtn} onClick={() => {
                        queryClient.invalidateQueries({ queryKey: ['smInstances', m.id] })
                        queryClient.invalidateQueries({ queryKey: ['smSummary', m.id] })
                    }}><RefreshCw className="w-3 h-3" /> Refresh</button>
                    <button type="button" className={clsx(smallBtn, 'text-red-600')} disabled={!canReset || reset.isPending}
                        title={canReset ? 'Delete every instance in this scope' : 'Give a session, or pick the seeds, to reset'}
                        onClick={() => {
                            const where = scope === 'seed' ? ' (its seeds)' : isSession ? ` in session ${session}` : ''
                            if (window.confirm(`Delete every instance of ${m.name}${where}?`)) reset.mutate()
                        }}>
                        <Trash2 className="w-3 h-3" /> Reset
                    </button>
                </>
            }
        >
            <div className="flex flex-wrap items-center gap-2 mb-3">
                {isSession && (
                    <>
                        <input value={session} onChange={(e) => { setSession(e.target.value.trim()); setOpen(null) }} disabled={seeds}
                            aria-label="Session" placeholder="session (all when empty)" className={clsx(inputCls, 'w-56', seeds && 'opacity-50')} />
                        <label className="flex items-center gap-1 text-xs text-gray-600 dark:text-slate-400"
                            title="Seeds are what every session sees for a key it has no instance of, until its first event copies the seed">
                            <input type="checkbox" checked={seeds} onChange={(e) => { setSeeds(e.target.checked); setOpen(null) }} />
                            Seeds
                        </label>
                    </>
                )}
                <select value={state} onChange={(e) => setState(e.target.value)} className={clsx(inputCls, 'font-mono')}>
                    <option value="">every state</option>
                    {m.states.map((s) => <option key={s.name} value={s.name}>{s.name}</option>)}
                </select>
                <input value={prefix} onChange={(e) => setPrefix(e.target.value)} placeholder="key starts with" className={clsx(inputCls, 'w-40 font-mono')} />
                <span className="ml-auto text-xs text-gray-500">{summary.data ? `${summary.data.total} instance${summary.data.total === 1 ? '' : 's'}` : ''}</span>
            </div>
            {summary.data && summary.data.total > 0 && (
                <div className="flex flex-wrap gap-1.5 mb-3">
                    {Object.entries(summary.data.counts).sort().map(([s, n]) => (
                        <button key={s} type="button" onClick={() => setState(state === s ? '' : s)}
                            className={clsx('text-xs px-2 py-0.5 rounded-full font-mono border',
                                state === s ? 'bg-indigo-600 text-white border-indigo-600' : 'border-gray-300 dark:border-slate-700 text-gray-700 dark:text-slate-300')}>
                            {s} {n}
                        </button>
                    ))}
                </div>
            )}
            {list.isLoading && <Loader2 className="w-4 h-4 animate-spin text-gray-400" />}
            {list.error && !unavailable(list.error) && <p className="text-sm text-red-600">{(list.error as Error).message}</p>}
            {!list.isLoading && instances.length === 0 && <p className="text-sm text-gray-400 dark:text-slate-500">No instances{state || prefix ? ' match' : ' yet'}.</p>}
            {instances.length > 0 && (
                <table className="w-full text-xs">
                    <thead>
                        <tr className="text-left text-gray-500 dark:text-slate-400">
                            <th className="pb-1 font-medium">Key</th>
                            {isSession && <th className="pb-1 font-medium">Session</th>}
                            <th className="pb-1 font-medium">State</th>
                            <th className="pb-1 font-medium text-right">Events</th>
                            <th className="pb-1 font-medium text-right">Updated</th>
                        </tr>
                    </thead>
                    <tbody className="divide-y divide-gray-100 dark:divide-slate-800">
                        {instances.map((inst) => {
                            const instScope = inst.scope ?? 'global'
                            const selected = open?.key === inst.key && open.scope === instScope
                            return (
                                <tr key={`${instScope}/${inst.key}`} onClick={() => setOpen({ key: inst.key, scope: instScope })}
                                    className={clsx('cursor-pointer hover:bg-gray-50 dark:hover:bg-slate-800', selected && 'bg-indigo-50 dark:bg-indigo-950/40')}>
                                    <td className="py-1 font-mono">{inst.key}</td>
                                    {isSession && (instScope === 'seed'
                                        ? <td className="py-1 text-gray-500 italic">seed</td>
                                        : <td className="py-1 font-mono text-gray-500 truncate max-w-[10rem]">{sessionOfScope(instScope)}</td>)}
                                    <td className={clsx('py-1 font-mono', inst.unknownState && 'text-red-600')}>{inst.state}</td>
                                    <td className="py-1 text-right">{inst.eventCount}</td>
                                    <td className="py-1 text-right text-gray-500">{new Date(inst.updatedAt).toLocaleString()}</td>
                                </tr>
                            )
                        })}
                    </tbody>
                </table>
            )}
            {list.hasNextPage && (
                <button type="button" className={clsx(smallBtn, 'mt-2')} onClick={() => list.fetchNextPage()} disabled={list.isFetchingNextPage}>
                    {list.isFetchingNextPage && <Loader2 className="w-3 h-3 animate-spin" />} More
                </button>
            )}
            <div className="mt-4 flex items-center gap-2">
                <input value={newKey} onChange={(e) => setNewKey(e.target.value)} aria-label="Instance key" placeholder="open an instance by key" className={clsx(inputCls, 'w-56 font-mono')} />
                <button type="button" className={smallBtn} disabled={!newKey.trim() || !scope}
                    title={!scope ? 'Give a session, or pick the seeds, first' : undefined}
                    onClick={() => { if (scope) setOpen({ key: newKey.trim(), scope }); setNewKey('') }}>Open</button>
            </div>
            {open && (
                <div className="mt-4">
                    <InstanceDetail key={`${open.scope}/${open.key}`} m={m} key_={open.key} scope={open.scope} onClose={() => setOpen(null)} />
                </div>
            )}
        </Card>
    )
}
