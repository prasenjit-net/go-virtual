import { memo } from 'react'
import { Handle, Position, type NodeProps } from '@xyflow/react'
import type { PseudoFlowNode } from '../model/toFlow'

const hidden = '!opacity-0 !w-2 !h-2 !min-w-0 !min-h-0'

/** The start dot: its edge points at the initial state. */
export const StartNode = memo(function StartNode(_: NodeProps<PseudoFlowNode>) {
    return (
        <div title="Start: the edge from here marks the initial state" className="w-4 h-4 rounded-full bg-gray-800 dark:bg-slate-200">
            <Handle id="out" type="source" position={Position.Right} className={hidden} isConnectable={false} />
        </div>
    )
})

/** "Any state": a transition from every state that is not final. */
export const AnyNode = memo(function AnyNode(_: NodeProps<PseudoFlowNode>) {
    return (
        <div
            title="Any state that is not final"
            className="px-3 h-9 flex items-center rounded-xl border-2 border-dashed border-gray-400 dark:border-slate-500 text-xs italic text-gray-600 dark:text-slate-300 bg-white/70 dark:bg-slate-900/70"
        >
            any state
            <Handle id="out" type="source" position={Position.Bottom} className={hidden} isConnectable={false} />
        </div>
    )
})
