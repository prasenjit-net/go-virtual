import { memo } from 'react'
import { Handle, Position, type NodeProps } from '@xyflow/react'
import clsx from 'clsx'
import type { StateFlowNode } from '../model/toFlow'

const HANDLES = [Position.Top, Position.Right, Position.Bottom, Position.Left]

const handleCls = '!w-2.5 !h-2.5 !bg-indigo-400 !border-white dark:!border-slate-900 opacity-0 group-hover:opacity-100 transition-opacity'

/**
 * A state: its name, a double border when final, a live-count badge, a lint
 * ring, and a highlight while simulating. Each side has a handle that can
 * start or end a connection (ConnectionMode.Loose).
 */
function StateNode({ data, selected, isConnectable }: NodeProps<StateFlowNode>) {
    return (
        <div
            title={[data.description, ...data.messages].filter(Boolean).join('\n') || undefined}
            className={clsx(
                'group relative flex items-center justify-center min-w-[150px] h-12 px-4 rounded-xl text-sm font-mono font-medium',
                'bg-white dark:bg-slate-800 text-gray-900 dark:text-slate-100 shadow-sm',
                data.final ? 'border-4 border-double' : 'border-2',
                data.active
                    ? 'border-emerald-500 ring-4 ring-emerald-300/60 dark:ring-emerald-700/60'
                    : selected
                        ? 'border-indigo-500'
                        : 'border-gray-300 dark:border-slate-600',
                !data.active && data.lint === 'error' && 'ring-2 ring-red-500 ring-offset-2 dark:ring-offset-slate-950',
                !data.active && data.lint === 'warning' && 'ring-2 ring-amber-400 ring-offset-2 dark:ring-offset-slate-950',
            )}
        >
            {HANDLES.map((p) => (
                <Handle key={p} id={p} type="source" position={p} isConnectable={isConnectable} className={handleCls} />
            ))}
            <span className="truncate max-w-[200px]">{data.name}</span>
            {data.count !== undefined && data.count > 0 && (
                <span
                    title={`${data.count} live instance${data.count === 1 ? '' : 's'}`}
                    className="absolute -top-2.5 -right-2.5 min-w-[1.4rem] h-5 px-1 rounded-full bg-indigo-600 text-white text-[11px] leading-5 text-center font-sans"
                >
                    {data.count}
                </span>
            )}
        </div>
    )
}

export default memo(StateNode)
