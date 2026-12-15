import { memo } from 'react'
import { BaseEdge, EdgeLabelRenderer, useInternalNode, type EdgeProps } from '@xyflow/react'
import clsx from 'clsx'
import { bentEdge, selfLoop, type Rect } from '../model/geometry'
import type { FlowEdge } from '../model/toFlow'

function rectOf(n: ReturnType<typeof useInternalNode>): Rect | null {
    if (!n) return null
    const width = n.measured?.width ?? n.width
    const height = n.measured?.height ?? n.height
    if (!width || !height) return null
    return { x: n.internals.positionAbsolute.x, y: n.internals.positionAbsolute.y, width, height }
}

/**
 * A transition: a floating edge between the two nodes' borders, bent apart
 * from its parallels, or a loop for a self-transition, with a clickable
 * HTML label.
 */
function TransitionEdge({ id, source, target, data, selected, markerEnd, style }: EdgeProps<FlowEdge>) {
    const s = rectOf(useInternalNode(source))
    const t = rectOf(useInternalNode(target))
    if (!s || !t || !data) return null
    const geo = data.self ? selfLoop(s, data.loopIndex) : bentEdge(s, t, data.offset)
    return (
        <>
            <BaseEdge
                id={id}
                path={geo.path}
                markerEnd={markerEnd}
                interactionWidth={16}
                style={{ ...style, strokeWidth: selected || data.highlighted ? 2.5 : 1.5 }}
            />
            {data.label && (
                <EdgeLabelRenderer>
                    <div
                        className={clsx(
                            'nodrag nopan absolute px-1.5 py-0.5 rounded text-[11px] font-mono whitespace-nowrap pointer-events-auto cursor-pointer',
                            'bg-white/90 dark:bg-slate-900/90 border',
                            data.timed && 'italic',
                            selected || data.highlighted
                                ? 'border-indigo-500 text-indigo-700 dark:text-indigo-300'
                                : data.lint === 'error'
                                    ? 'border-red-400 text-red-700 dark:text-red-300'
                                    : 'border-gray-200 dark:border-slate-700 text-gray-700 dark:text-slate-300',
                        )}
                        style={{ transform: `translate(-50%, -50%) translate(${geo.labelX}px, ${geo.labelY}px)` }}
                        title={data.guard ? `Guard: ${data.guard}` : undefined}
                        data-edge-id={id}
                    >
                        {data.label}
                    </div>
                </EdgeLabelRenderer>
            )}
        </>
    )
}

export default memo(TransitionEdge)
