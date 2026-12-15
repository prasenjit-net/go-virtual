/** Beside the diagram: what is selected, read-only, with a way to edit it. */
import { guardSummary, ANY } from '../model/commands'
import { useDesigner } from '../store'
import { showValue, smallBtn } from '../ui'

export default function SelectionSummary({ onEdit, counts }: { onEdit: () => void; counts?: Record<string, number> }) {
    const d = useDesigner((s) => s.draft)
    const sel = useDesigner((s) => s.selection)
    if (!d) return null

    let body: JSX.Element
    if (sel?.kind === 'state') {
        const s = d.states.find((x) => x.name === sel.name)
        if (!s) return null
        const out = d.transitions.filter((t) => t.from.includes(s.name) || (t.from.includes(ANY) && !s.final))
        const inc = d.transitions.filter((t) => t.to === s.name)
        body = (
            <>
                <p className="font-mono font-semibold text-gray-900 dark:text-slate-100">{s.name}</p>
                <p className="text-gray-500">
                    {[d.initialState === s.name && 'initial', s.final && 'final'].filter(Boolean).join(', ') || 'state'}
                    {counts ? ` · ${counts[s.name] ?? 0} live` : ''}
                </p>
                {s.description && <p className="text-gray-600 dark:text-slate-300">{s.description}</p>}
                <p className="text-gray-500 mt-1">In: {inc.map((t) => t.event).join(', ') || 'none'}</p>
                <p className="text-gray-500">Out: {out.map((t) => `${t.event} → ${t.to}`).join(', ') || 'none'}</p>
            </>
        )
    } else if (sel?.kind === 'transition') {
        const t = d.transitions.find((x) => x.id === sel.id)
        if (!t) return null
        const g = guardSummary(t.guard)
        body = (
            <>
                <p className="font-mono font-semibold text-gray-900 dark:text-slate-100">{t.event === ANY ? 'any event' : t.event} <span className="text-gray-400 font-normal">({t.id})</span></p>
                <p className="font-mono text-gray-600 dark:text-slate-300">{t.from.map((f) => (f === ANY ? 'any state' : f)).join(', ')} → {t.to}</p>
                <p className="text-gray-500">Tried {d.transitions.indexOf(t) + 1} of {d.transitions.length}</p>
                {t.description && <p className="text-gray-600 dark:text-slate-300">{t.description}</p>}
                <p className="text-gray-500 mt-1">Guard: <span className="font-mono">{g || 'none'}</span></p>
                {t.store?.length ? (
                    <ul className="font-mono text-gray-500">
                        {t.store.map((r, i) => (
                            <li key={i}>{r.op} {r.attribute}{r.op !== 'unset' ? ` ← ${r.from === 'literal' ? showValue(r.value) : `${r.from ?? 'event'}.${r.key ?? ''}`}` : ''}</li>
                        ))}
                    </ul>
                ) : <p className="text-gray-500">No store rules</p>}
            </>
        )
    } else {
        body = (
            <>
                <p className="font-mono font-semibold text-gray-900 dark:text-slate-100">{d.name}</p>
                <p className="text-gray-500">
                    {d.states.length} states · {d.transitions.length} transitions · {d.attributes.length} attributes
                </p>
                <p className="text-gray-500">Instances kept {d.visibility === 'global' ? 'globally' : 'per session'}</p>
                <p className="text-gray-400 mt-1">Click a state or a transition.</p>
            </>
        )
    }
    return (
        <div className="bg-white dark:bg-slate-900 rounded-xl shadow-sm border border-gray-200 dark:border-slate-800 p-3 text-xs space-y-0.5">
            {body}
            {sel && sel.kind !== 'machine' && (
                <button type="button" className={`${smallBtn} mt-2`} onClick={onEdit}>Edit in table</button>
            )}
        </div>
    )
}
