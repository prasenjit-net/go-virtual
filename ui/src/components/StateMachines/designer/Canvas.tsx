/**
 * The machine as a diagram. Nodes and edges are derived from the draft by
 * toFlow; React Flow keeps only what it measures and where a node is while
 * it is dragged. Every gesture becomes a command on the draft:
 *
 * - drag a state or final state from the palette, or double-click the canvas
 * - drag from a state's edge to another state to add a transition; drop it
 *   on empty canvas to add a connected state; from the start dot, to pick
 *   the initial state
 * - drag an edge's end to another state to move it
 * - Delete or Backspace removes the selected state or edge
 * - a drag commits the new positions as one undo step
 */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
    Background, BackgroundVariant, ConnectionMode, Controls, MarkerType, MiniMap, Panel, ReactFlow, ReactFlowProvider,
    useReactFlow, type Connection, type EdgeTypes, type FinalConnectionState, type NodeChangeset, type NodeTypes,
} from '@xyflow/react'
import '@xyflow/react/dist/style.css'
import { LayoutGrid, Loader2, Maximize } from 'lucide-react'
import { useIsDark } from '../../../hooks/useIsDark'
import type { LintProblem } from '../../../types'
import { addState, moveStates } from '../model/commands'
import { connect, connectToNewState, deleteSelection, isValidTarget, reconnectEdge } from '../model/canvasEdits'
import { GRID, NODE_HEIGHT, NODE_WIDTH, parseEdgeId, snap, stateNodeId, stateOfNode, toFlow, type FlowEdge, type FlowNode, type Overlays } from '../model/toFlow'
import { useDesigner } from '../store'
import { smallBtn } from '../ui'
import Palette, { PALETTE_MIME } from './Palette'
import { AnyNode, StartNode } from './PseudoNodes'
import StateNode from './StateNode'
import TransitionEdge from './TransitionEdge'

const nodeTypes: NodeTypes = { state: StateNode, start: StartNode, any: AnyNode }
const edgeTypes: EdgeTypes = { transition: TransitionEdge }

function edgeColor(e: FlowEdge, dark: boolean): string {
    const d = e.data
    if (d?.lint === 'error') return '#ef4444'
    if (e.selected || d?.highlighted) return '#6366f1'
    if (e.animated) return '#10b981'
    if (d?.kind === 'start') return dark ? '#e2e8f0' : '#1f2937'
    if (d?.lint === 'warning') return '#f59e0b'
    return dark ? '#64748b' : '#94a3b8'
}

export interface CanvasProps {
    problems: LintProblem[]
    counts?: Record<string, number>
    active?: Overlays['active']
    readOnly?: boolean
    /** A transition was drawn: the inspector focuses its event. */
    onTransitionDrawn?: (id: string) => void
}

const NUDGE: Record<string, [number, number]> = {
    ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1],
}

function typing(target: EventTarget | null) {
    const t = target as HTMLElement | null
    return !!t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable)
}

// A number is pixels to xyflow, so 0.2 would mean no margin at all.
const FIT = { padding: '8%' } as const

// Canvas widths, in px, below which the overlays shrink.
const COMPACT_WIDTH = 560
const HINT_WIDTH = 1000

function CanvasInner({ problems, counts, active, readOnly, onTransitionDrawn }: CanvasProps) {
    const draft = useDesigner((s) => s.draft)
    const selection = useDesigner((s) => s.selection)
    const select = useDesigner((s) => s.select)
    const apply = useDesigner((s) => s.apply)
    const dark = useIsDark()
    const rf = useReactFlow()
    const [laying, setLaying] = useState(false)
    // The canvas, not the window, decides the overlays: it is a column beside the inspector on wide screens.
    const box = useRef<HTMLDivElement>(null)
    const [width, setWidth] = useState(0)
    // Until the person pans or zooms, keep the diagram fitted when the canvas changes size.
    const moved = useRef(false)
    useEffect(() => {
        const el = box.current
        if (!el) return
        let frame = 0
        const ro = new ResizeObserver(([entry]) => {
            cancelAnimationFrame(frame)
            frame = requestAnimationFrame(() => {
                setWidth(entry.contentRect.width)
                if (!moved.current) void rf.fitView(FIT)
            })
        })
        ro.observe(el)
        return () => { cancelAnimationFrame(frame); ro.disconnect() }
    }, [rf])
    const fit = useCallback(() => {
        moved.current = false
        void rf.fitView({ ...FIT, duration: 300 })
    }, [rf])
    const compact = width > 0 && width < COMPACT_WIDTH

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
            const style = e.data?.timed && !e.animated ? { stroke: color, strokeDasharray: '6 4' } : { stroke: color }
            return { ...e, style, markerEnd: { type: MarkerType.ArrowClosed, width: 18, height: 18, color } }
        }),
        [flow.edges, dark],
    )

    const onNodeClick = useCallback((_: unknown, n: FlowNode) => {
        const name = stateOfNode(n.id)
        select(name ? { kind: 'state', name } : { kind: 'machine' })
    }, [select])

    const selectEdge = useCallback((id: string) => {
        const parsed = parseEdgeId(id)
        if (parsed) select({ kind: 'transition', id: parsed.transitionId, from: parsed.from })
    }, [select])

    // ── Editing ──────────────────────────────────────────────────────────
    const current = () => useDesigner.getState().draft
    /** Where a new state goes for a pointer at (x, y) on screen: centred, on the grid. */
    const dropPoint = useCallback((x: number, y: number) => {
        const p = rf.screenToFlowPosition({ x, y })
        return snap({ x: p.x - NODE_WIDTH / 2, y: p.y - NODE_HEIGHT / 2 })
    }, [rf])

    const placeState = useCallback((x: number, y: number, final = false) => {
        let name = ''
        apply((d) => { const r = addState(d, { position: dropPoint(x, y), final }); name = r.name; return r.draft })
        if (name) select({ kind: 'state', name })
    }, [apply, dropPoint, select])

    const onConnect = useCallback((c: Connection) => {
        const d = current()
        if (!d) return
        const r = connect(d, c.source, c.target)
        if (!r) return
        apply(() => r.draft)
        if (r.kind === 'transition') {
            select({ kind: 'transition', id: r.id, from: r.from })
            onTransitionDrawn?.(r.id)
        }
    }, [apply, select, onTransitionDrawn])

    // Where a connection drag started, so a click on a handle is not a drop.
    const connectStart = useRef<{ x: number; y: number } | null>(null)
    const onConnectStart = useCallback((ev: MouseEvent | TouchEvent) => {
        const pt = 'touches' in ev ? ev.touches[0] : ev
        connectStart.current = pt ? { x: pt.clientX, y: pt.clientY } : null
    }, [])

    const onConnectEnd = useCallback((ev: MouseEvent | TouchEvent, state: FinalConnectionState) => {
        if (state.isValid || !state.fromNode) return
        const pt = 'changedTouches' in ev ? ev.changedTouches[0] : ev
        const start = connectStart.current
        if (!start || Math.hypot(pt.clientX - start.x, pt.clientY - start.y) < 12) return
        const under = document.elementFromPoint(pt.clientX, pt.clientY)
        // Dropped on a state's body rather than on one of its handles: connect to it.
        const nodeEl = under?.closest('.react-flow__node')
        if (nodeEl) {
            const id = nodeEl.getAttribute('data-id')
            if (id && isValidTarget(id)) onConnect({ source: state.fromNode.id, target: id, sourceHandle: null, targetHandle: null })
            return
        }
        if (!under?.classList.contains('react-flow__pane')) return
        const d = current()
        if (!d) return
        const r = connectToNewState(d, state.fromNode.id, dropPoint(pt.clientX, pt.clientY))
        if (!r) return
        apply(() => r.draft)
        if (r.id) {
            select({ kind: 'transition', id: r.id, from: r.from })
            onTransitionDrawn?.(r.id)
        } else {
            select({ kind: 'state', name: r.state })
        }
    }, [apply, dropPoint, select, onTransitionDrawn, onConnect])

    const onReconnect = useCallback((old: FlowEdge, c: Connection) => {
        apply((d) => reconnectEdge(d, old.id, c.source, c.target))
    }, [apply])

    const onNodeDragStop = useCallback((_: unknown, __: FlowNode, dragged: FlowNode[]) => {
        const positions: Record<string, { x: number; y: number }> = {}
        for (const n of dragged) {
            const name = stateOfNode(n.id)
            if (name) positions[name] = snap(n.position)
        }
        if (Object.keys(positions).length) apply((d) => moveStates(d, positions))
    }, [apply])

    // Where each state is drawn now, for nudging with the arrow keys.
    const drawnAt = useRef(new Map<string, { x: number; y: number }>())
    drawnAt.current = new Map(flow.nodes.map((n) => [n.id, n.position]))

    const onKeyDown = useCallback((ev: React.KeyboardEvent) => {
        if (typing(ev.target)) return
        if (ev.key === 'Escape') { select(null); return }
        if (readOnly) return
        const step = NUDGE[ev.key]
        if (step) {
            const sel = useDesigner.getState().selection
            if (sel?.kind !== 'state') return
            const at = drawnAt.current.get(stateNodeId(sel.name))
            if (!at) return
            ev.preventDefault()
            const k = ev.shiftKey ? GRID * 4 : GRID
            const to = snap({ x: at.x + step[0] * k, y: at.y + step[1] * k })
            apply((d) => moveStates(d, { [sel.name]: to }), `nudge:${sel.name}`)
            return
        }
        if (ev.key !== 'Delete' && ev.key !== 'Backspace') return
        const d = current()
        if (!d) return
        const r = deleteSelection(d, useDesigner.getState().selection, counts)
        if (!r) return
        ev.preventDefault()
        if (r.confirm && !window.confirm(r.confirm)) return
        apply(() => r.draft)
        select(null)
    }, [readOnly, counts, apply, select])

    const onDoubleClick = useCallback((ev: React.MouseEvent) => {
        if (readOnly || !(ev.target as Element).classList.contains('react-flow__pane')) return
        placeState(ev.clientX, ev.clientY)
    }, [readOnly, placeState])

    const onDrop = useCallback((ev: React.DragEvent) => {
        const kind = ev.dataTransfer.getData(PALETTE_MIME)
        if (readOnly || !kind) return
        ev.preventDefault()
        placeState(ev.clientX, ev.clientY, kind === 'final')
    }, [readOnly, placeState])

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
            window.setTimeout(fit, 50)
        } finally {
            setLaying(false)
        }
    }, [draft, apply, fit])

    if (!draft) return null
    return (
        <div
            ref={box}
            className="h-[70vh] min-h-[420px] rounded-xl border border-gray-200 dark:border-slate-800 bg-white dark:bg-slate-950 overflow-hidden focus:outline-none"
            tabIndex={0}
            onClickCapture={onClickCapture}
            onKeyDown={onKeyDown}
            onDoubleClick={onDoubleClick}
            onDragOver={(e) => { if (!readOnly && e.dataTransfer.types.includes(PALETTE_MIME)) { e.preventDefault(); e.dataTransfer.dropEffect = 'copy' } }}
            onDrop={onDrop}
            aria-label="State machine diagram"
        >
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
                nodesDraggable={!readOnly}
                nodesConnectable={!readOnly}
                edgesReconnectable={!readOnly}
                // Selection lives in the designer store; deletion is ours too.
                elementsSelectable={false}
                deleteKeyCode={null}
                zoomOnDoubleClick={false}
                isValidConnection={(c) => isValidTarget(c.target)}
                onConnect={onConnect}
                onConnectStart={onConnectStart}
                onConnectEnd={onConnectEnd}
                onReconnect={onReconnect}
                onNodeDragStop={onNodeDragStop}
                snapToGrid
                snapGrid={[16, 16]}
                fitView
                fitViewOptions={FIT}
                // A move with an event came from the person, not from fitView.
                onMoveStart={(ev) => { if (ev) moved.current = true }}
                minZoom={0.2}
                maxZoom={2}
                proOptions={{ hideAttribution: true }}
                // Let the card's background show in both themes.
                style={{ backgroundColor: 'transparent', ['--xy-background-color' as string]: 'transparent' }}
            >
                {!readOnly && <Palette compact={compact} hint={width >= HINT_WIDTH} />}
                <Background variant={BackgroundVariant.Dots} gap={16} size={1} color={dark ? '#334155' : '#d1d5db'} />
                <Controls showInteractive={false} />
                {!compact && <MiniMap pannable zoomable
                    bgColor={dark ? '#0f172a' : '#f8fafc'}
                    maskColor={dark ? 'rgba(2,6,23,0.6)' : 'rgba(226,232,240,0.6)'}
                    nodeColor={(n) => (n.type === 'state' ? (dark ? '#475569' : '#c7d2fe') : 'transparent')} />}
                <Panel position="top-right" className="flex gap-2">
                    {!readOnly && (
                        <button type="button" className={`${smallBtn} bg-white dark:bg-slate-900`} onClick={autoLayout} disabled={laying}
                            title="Arrange the states left to right" aria-label="Auto layout">
                            {laying ? <Loader2 className="w-3 h-3 animate-spin" /> : <LayoutGrid className="w-3 h-3" />}{!compact && ' Auto layout'}
                        </button>
                    )}
                    <button type="button" className={`${smallBtn} bg-white dark:bg-slate-900`} onClick={fit}
                        title="Fit the diagram to the canvas" aria-label="Fit">
                        <Maximize className="w-3 h-3" />{!compact && ' Fit'}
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
