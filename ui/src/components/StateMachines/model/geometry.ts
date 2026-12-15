/**
 * Edge geometry for the canvas. Edges are "floating": they run between the
 * borders of the two nodes, aimed along the curve, instead of fixed handles.
 * Parallel edges bend apart; a self-transition loops above its node.
 */

export interface XY { x: number; y: number }
export interface Rect { x: number; y: number; width: number; height: number }

export interface EdgePath {
    path: string
    labelX: number
    labelY: number
}

/** Space between parallel edges, at their middle. */
export const PARALLEL_SPACING = 36

export function center(r: Rect): XY {
    return { x: r.x + r.width / 2, y: r.y + r.height / 2 }
}

/** Where the line from the rectangle's centre toward `to` leaves the rectangle. */
export function boundaryPoint(r: Rect, to: XY): XY {
    const c = center(r)
    const dx = to.x - c.x
    const dy = to.y - c.y
    if (dx === 0 && dy === 0) return c
    const hw = r.width / 2
    const hh = r.height / 2
    // Scale the direction so it reaches the nearer of the two borders.
    const s = Math.min(dx === 0 ? Infinity : hw / Math.abs(dx), dy === 0 ? Infinity : hh / Math.abs(dy))
    return { x: c.x + dx * s, y: c.y + dy * s }
}

/**
 * The offset of edge `index` of `count` parallel edges, centred on zero:
 * 0 for a single edge, ±18 for two, -36/0/36 for three.
 */
export function parallelOffset(index: number, count: number, spacing = PARALLEL_SPACING): number {
    if (count <= 1) return 0
    return (index - (count - 1) / 2) * spacing
}

const round = (n: number) => Math.round(n * 10) / 10

/**
 * An edge from `src` to `tgt`, bent sideways by `offset` at its middle (to
 * the right of its direction on screen, where y grows downward, when
 * positive): a quadratic curve whose control point sits at twice the offset.
 */
export function bentEdge(src: Rect, tgt: Rect, offset: number): EdgePath {
    const a = center(src)
    const b = center(tgt)
    const dx = b.x - a.x
    const dy = b.y - a.y
    const len = Math.hypot(dx, dy) || 1
    // Normal of the direction a → b: its right-hand side on screen.
    const nx = -dy / len
    const ny = dx / len
    const mid = { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 }
    const ctrl = { x: mid.x + nx * offset * 2, y: mid.y + ny * offset * 2 }
    const s = boundaryPoint(src, offset === 0 ? b : ctrl)
    const t = boundaryPoint(tgt, offset === 0 ? a : ctrl)
    if (offset === 0) {
        return { path: `M ${round(s.x)},${round(s.y)} L ${round(t.x)},${round(t.y)}`, labelX: round((s.x + t.x) / 2), labelY: round((s.y + t.y) / 2) }
    }
    // The point at t = 0.5 of a quadratic curve.
    const lx = 0.25 * s.x + 0.5 * ctrl.x + 0.25 * t.x
    const ly = 0.25 * s.y + 0.5 * ctrl.y + 0.25 * t.y
    return {
        path: `M ${round(s.x)},${round(s.y)} Q ${round(ctrl.x)},${round(ctrl.y)} ${round(t.x)},${round(t.y)}`,
        labelX: round(lx),
        labelY: round(ly),
    }
}

/** A loop above the node for a self-transition; later loops are taller. */
export function selfLoop(r: Rect, index = 0): EdgePath {
    const cx = r.x + r.width / 2
    const top = r.y
    const h = 48 + 26 * index
    const w = 22 + 10 * index
    const sx = cx - 12
    const ex = cx + 12
    return {
        path: `M ${round(sx)},${round(top)} C ${round(sx - w)},${round(top - h)} ${round(ex + w)},${round(top - h)} ${round(ex)},${round(top)}`,
        labelX: round(cx),
        // The point at t = 0.5 of the cubic curve.
        labelY: round(top - 0.75 * h),
    }
}
