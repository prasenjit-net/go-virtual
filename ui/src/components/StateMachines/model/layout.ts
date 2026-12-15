/**
 * Auto layout with dagre, left to right. Imported only when "Auto layout"
 * is used, so dagre is not in the designer's first load.
 */
import { Graph, layout } from '@dagrejs/dagre'
import type { NodeLayout } from '../../../types'
import { ANY, type Draft } from './commands'
import { NODE_HEIGHT, NODE_WIDTH, snap } from './toFlow'

export function autoLayout(d: Draft): Record<string, NodeLayout> {
    const g = new Graph({ multigraph: true })
    g.setGraph({ rankdir: 'LR', nodesep: 80, ranksep: 160, marginx: 0, marginy: 0 })
    g.setDefaultEdgeLabel(() => ({}))
    for (const s of d.states) g.setNode(s.name, { width: NODE_WIDTH, height: NODE_HEIGHT })
    const known = new Set(d.states.map((s) => s.name))
    for (const t of d.transitions) {
        for (const f of t.from) {
            // Self-loops and "any state" edges do not shape the layout.
            if (f === ANY || f === t.to || !known.has(f) || !known.has(t.to)) continue
            g.setEdge(f, t.to, {}, `${t.id}@${f}`)
        }
    }
    layout(g)
    const out: Record<string, NodeLayout> = {}
    for (const s of d.states) {
        const n = g.node(s.name)
        out[s.name] = snap({ x: (n.x ?? 0) - NODE_WIDTH / 2, y: (n.y ?? 0) - NODE_HEIGHT / 2 })
    }
    return out
}
