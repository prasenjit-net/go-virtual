/** Small shared pieces for the state machine screens. */
import type { ReactNode } from 'react'
import clsx from 'clsx'
import type { MachineAttrType, MachineAttrValue, StateResultStatus } from '../../types'

export const inputCls =
    'px-2 py-1.5 border border-gray-300 dark:border-slate-700 rounded text-sm bg-white dark:bg-slate-950 text-gray-900 dark:text-slate-100 focus:outline-none focus:ring-1 focus:ring-indigo-500 disabled:opacity-60'

export const smallBtn =
    'inline-flex items-center gap-1 px-2 py-1 text-xs font-medium rounded border border-gray-300 dark:border-slate-700 text-gray-700 dark:text-slate-300 hover:bg-gray-50 dark:hover:bg-slate-800 disabled:opacity-50 disabled:cursor-not-allowed'

export const primaryBtn =
    'inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium rounded-lg bg-indigo-600 hover:bg-indigo-700 text-white disabled:opacity-50 disabled:cursor-not-allowed'

export function Card({ title, icon, actions, children, className }: {
    title: ReactNode
    icon?: ReactNode
    actions?: ReactNode
    children: ReactNode
    className?: string
}) {
    return (
        <div className={clsx('bg-white dark:bg-slate-900 rounded-xl shadow-sm border border-gray-200 dark:border-slate-800', className)}>
            <div className="px-4 py-3 border-b border-gray-200 dark:border-slate-800 flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                    {icon}
                    <h3 className="text-sm font-semibold text-gray-900 dark:text-slate-100 truncate">{title}</h3>
                </div>
                {actions && <div className="flex items-center gap-2">{actions}</div>}
            </div>
            <div className="p-4">{children}</div>
        </div>
    )
}

const STATUS_COLORS: Record<string, string> = {
    applied: 'bg-green-100 text-green-700 dark:bg-green-900/30 dark:text-green-300',
    found: 'bg-green-100 text-green-700 dark:bg-green-900/30 dark:text-green-300',
    duplicate: 'bg-sky-100 text-sky-700 dark:bg-sky-900/30 dark:text-sky-300',
    rejected: 'bg-amber-100 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300',
    not_found: 'bg-gray-100 text-gray-600 dark:bg-slate-800 dark:text-slate-300',
    skipped: 'bg-gray-100 text-gray-600 dark:bg-slate-800 dark:text-slate-300',
    error: 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-300',
}

export function StatusBadge({ status }: { status: StateResultStatus | string }) {
    return (
        <span className={clsx('text-xs px-1.5 py-0.5 rounded font-medium', STATUS_COLORS[status] ?? STATUS_COLORS.skipped)}>
            {status}
        </span>
    )
}

/** Reads a typed value from a text input: numbers and booleans by the attribute type. */
export function parseTyped(type: MachineAttrType, text: string): MachineAttrValue | undefined {
    if (text === '') return undefined
    if (type === 'number') {
        const n = Number(text)
        return Number.isFinite(n) ? n : undefined
    }
    if (type === 'boolean') return text === 'true'
    return text
}

/** An input for a value of an attribute type; empty means "none". */
export function TypedValueInput({ type, value, onChange, placeholder, className }: {
    type: MachineAttrType
    value: MachineAttrValue | undefined
    onChange: (v: MachineAttrValue | undefined) => void
    placeholder?: string
    className?: string
}) {
    if (type === 'boolean') {
        return (
            <select
                value={value === undefined || value === null ? '' : String(value)}
                onChange={(e) => onChange(parseTyped('boolean', e.target.value))}
                className={clsx(inputCls, className)}
            >
                <option value="">{placeholder ?? '—'}</option>
                <option value="true">true</option>
                <option value="false">false</option>
            </select>
        )
    }
    return (
        <input
            type={type === 'number' ? 'number' : 'text'}
            value={value === undefined || value === null ? '' : String(value)}
            onChange={(e) => onChange(parseTyped(type, e.target.value))}
            placeholder={placeholder}
            className={clsx(inputCls, className)}
        />
    )
}

/** Text of a stored value, for display. */
export function showValue(v: unknown): string {
    if (v === null || v === undefined) return 'null'
    if (typeof v === 'string') return JSON.stringify(v)
    return String(v)
}

/** "session:abc" → "abc"; "global" → "". */
export function sessionOfScope(scope?: string): string {
    return scope?.startsWith('session:') ? scope.slice('session:'.length) : ''
}
