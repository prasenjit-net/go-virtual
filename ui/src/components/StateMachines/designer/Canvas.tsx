/**
 * The machine as a diagram. Nodes and edges are derived from the draft by
 * toFlow; React Flow keeps only what it measures. This first version is
 * read-only: clicking selects, "Auto layout" is the only change it makes.
 */
import { useCallback, useEffect, useMemo, useState } from 'react'
import {
    Background, BackgroundVariant, ConnectionMode, Controls, MarkerType, MiniMap, Panel, ReactFlow, ReactFlowProvider,
    useReactFlow, type EdgeTypes, type NodeChangeset, type NodeTypes,
} from '@xyflow/react'
import '@xyflow/react/dist/style.css'
import { LayoutGrid, Loader2, Maximize } from 'lucide-react'
import { useIsDark } from '../../../hooks/useIsDark'
import type { LintProblem } from '../../../types'
import { moveStates } from '../model/commands'
import { parseEdgeId, stateOfNode, toFlow, type FlowEdge, type FlowNode, type Overlays } from '../model/toFlow'
import { useDesigner } from '../store'
import { smallBtn } from '../ui'
import { AnyNode, StartNode } from './PseudoNodes'
import StateNode from './StateNode'
import TransitionEdge from './TransitionEdge'

const nodeTypes: NodeTypes = { state: StateNode, start: StartNode, any: AnyNode }
const edgeTypes: EdgeTypes = { transition: TransitionEdge }

function edgeColor(e: FlowEdge, dark: boolean): string {
    const d = e.data
    if (d?.kind === 'start') return dark ? '#e2e8f0' : '#1f2937'
    if (d?.lint === 'error') return '#ef4444'
    if (e.selected || d?.highlighted) return '#6366f1'
    if (e.animated) return '#10b981'
    if (d?.lint === 'warning') return '#f59e0b'
    return dark ? '#64748b' : '#94a3b8'
}

export interface CanvasProps {
    problems: LintProblem[]
    counts?: Record<string, number>
    active?: Overlays['active']
    readOnly?: boolean
}

function CanvasInner({ problems, counts, active, readOnly }: CanvasProps) {
    const draft = useDesigner((s) => s.draft)
    const selection = useDesigner((s) => s.selection)
    const select = useDesigner((s) => s.select)
    const apply = useDesigner((s) => s.apply)
    const dark = useIsDark()
    const rf = useReactFlow()
    const [laying, setLaying] = useState(false)

    const flow = useMemo(
        () => (draft ? toFlow(draft, { problems, counts, selection, active }) : { nodes: [], edges: [] }),
        [draft, problems, counts, selection, active],
    )

    // React Flow measures nodes and keeps the sizes on them: carry those over
    // when the draft gives new node objects, so nodes stay visible.
    const [nodes, setNodes] = useState<FlowNode[]>(flow.nodes)
    useEffect(() => {
        setNodes((prev) => {
            const old = new Map(prev.map((n) => [n.id, n]))
            return flow.nodes.map((n) => {
                const p = old.get(n.id)
                return p?.measured ? ({ ...n, measured: p.measured } as FlowNode) : n
            })
        })
    }, [flow.nodes])
    const onNodesChange = useCallback((changes: NodeChangeset<FlowNode>) => setNodes((ns) => changes.applyTo(ns)), [])

    const edges = useMemo(
        () => flow.edges.map((e) => {
            const color = edgeColor(e, dark)
            return { ...e, style: { stroke: color }, markerEnd: { type: MarkerType.ArrowClosed, width: 18, height: 18, color } }
        }),
        [flow.edges, dark],
    )

    const onNodeClick = useCallback((_: unknown, n: FlowNode) => {
        const name = stateOfNode(n.id)
        select(name ? { kind: 'state', name } : { kind: 'machine' })
    }, [select])

    const selectEdge = useCallback((id: string) => {
        const parsed = parseEdgeId(id)
        if (parsed) select({ kind: 'transition', id: parsed.transitionId })
    }, [select])

    // Labels are rendered outside the edge's SVG, so their clicks come here.
    const onClickCapture = useCallback((ev: React.MouseEvent) => {
        const label = (ev.target as HTMLElement).closest('[data-edge-id]')
        if (label) selectEdge(label.getAttribute('data-edge-id')!)
    }, [selectEdge])

    const autoLayout = useCallback(async () => {
        if (!draft) return
        setLaying(true)
        try {
            const { autoLayout: layoutOf } = await import('../model/layout')
            const positions = layoutOf(draft)
            apply((d) => moveStates(d, positions))
            window.setTimeout(() => rf.fitView({ padding: 0.2, duration: 300 }), 50)
        } finally {
            setLaying(false)
        }
    }, [draft, apply, rf])

    if (!draft) return null
    return (
        <div className="h-[70vh] min-h-[420px] rounded-xl border border-gray-200 dark:border-slate-800 bg-white dark:bg-slate-950 overflow-hidden" onClickCapture={onClickCapture}>
            <ReactFlow<FlowNode, FlowEdge>
                nodes={nodes}
                edges={edges}
                nodeTypes={nodeTypes}
                edgeTypes={edgeTypes}
                onNodesChange={onNodesChange}
                onNodeClick={onNodeClick}
                onEdgeClick={(_, e) => selectEdge(e.id)}
                onPaneClick={() => select(null)}
                connectionMode={ConnectionMode.Loose}
                nodesDraggable={false}
                nodesConnectable={false}
                edgesReconnectable={false}
                elementsSelectable={false}
                deleteKeyCode={null}
                snapToGrid
                snapGrid={[16, 16]}
                fitView
                fitViewOptions={{ padding: 0.2 }}
                minZoom={0.2}
                maxZoom={2}
                proOptions={{ hideAttribution: true }}
                // Let the card's background show in both themes.
                style={{ backgroundColor: 'transparent', ['--xy-background-color' as string]: 'transparent' }}
            >
                <Background variant={BackgroundVariant.Dots} gap={16} size={1} color={dark ? '#334155' : '#d1d5db'} />
                <Controls showInteractive={false} />
                <MiniMap pannable zoomable
                    bgColor={dark ? '#0f172a' : '#f8fafc'}
                    maskColor={dark ? 'rgba(2,6,23,0.6)' : 'rgba(226,232,240,0.6)'}
                    nodeColor={(n) => (n.type === 'state' ? (dark ? '#475569' : '#c7d2fe') : 'transparent')} />
                <Panel position="top-right" className="flex gap-2">
                    {!readOnly && (
                        <button type="button" className={`${smallBtn} bg-white dark:bg-slate-900`} onClick={autoLayout} disabled={laying}
                            title="Arrange the states left to right">
                            {laying ? <Loader2 className="w-3 h-3 animate-spin" /> : <LayoutGrid className="w-3 h-3" />} Auto layout
                        </button>
                    )}
                    <button type="button" className={`${smallBtn} bg-white dark:bg-slate-900`} onClick={() => rf.fitView({ padding: 0.2, duration: 300 })}>
                        <Maximize className="w-3 h-3" /> Fit
                    </button>
                </Panel>
            </ReactFlow>
        </div>
    )
}

export default function Canvas(props: CanvasProps) {
    return (
        <ReactFlowProvider>
            <CanvasInner {...props} />
        </ReactFlowProvider>
    )
}
