/** Things to drag onto the canvas: a state and a final state. */
import { Panel } from '@xyflow/react'

export const PALETTE_MIME = 'application/x-go-virtual-state'

function Item({ kind, children }: { kind: 'state' | 'final'; children: React.ReactNode }) {
    return (
        <div
            draggable
            onDragStart={(e) => {
                e.dataTransfer.setData(PALETTE_MIME, kind)
                e.dataTransfer.effectAllowed = 'copy'
            }}
            title="Drag onto the canvas"
            className={
                'cursor-grab active:cursor-grabbing select-none px-3 py-1.5 rounded-lg text-xs font-mono bg-white dark:bg-slate-800 ' +
                'text-gray-800 dark:text-slate-200 shadow-sm ' +
                (kind === 'final' ? 'border-4 border-double border-gray-400 dark:border-slate-500' : 'border-2 border-gray-300 dark:border-slate-600')
            }
        >
            {children}
        </div>
    )
}

export default function Palette({ compact = false, hint = false }: { compact?: boolean; hint?: boolean }) {
    return (
        <Panel position="top-left" className="flex items-center gap-2 bg-white/80 dark:bg-slate-900/80 rounded-lg p-1.5 border border-gray-200 dark:border-slate-700">
            <Item kind="state">State</Item>
            <Item kind="final">{compact ? 'Final' : 'Final state'}</Item>
            {hint && <span className="text-[11px] text-gray-400 dark:text-slate-500">or double-click the canvas · drag from a state's edge to connect</span>}
        </Panel>
    )
}
