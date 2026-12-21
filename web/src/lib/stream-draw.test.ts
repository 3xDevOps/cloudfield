import { bendReach, drawEnter, drawLeave, place, rehearse, repaint, still, tileSize, type Field, type FieldRows, type Tile } from '@/lib/stream-draw'
import { traceField } from '@/lib/streamlines'

type Stroke = { alpha: number; points: number[] }

/** A canvas context that keeps each stroke's points (NaN starts a run) and strength, and draws nothing. */
function canvas(width: number, height: number) {
  const strokes: Stroke[] = []
  let path: number[] = []
  const state: Record<string | symbol, unknown> = { canvas: { width, height }, globalAlpha: 1, lineWidth: 1 }
  const calls = { count: 0 }
  const methods: Record<string, (...args: number[]) => void> = {
    beginPath: () => (path = []),
    moveTo: (x, y) => path.push(Number.NaN, Number.NaN, x!, y!),
    lineTo: (x, y) => path.push(x!, y!),
    stroke: () => strokes.push({ alpha: state.globalAlpha as number, points: path }),
  }
  const ctx = new Proxy(state, {
    get(target, key) {
      if (typeof key === 'string' && key in methods) {
        calls.count++
        return methods[key]
      }
      if (key in target) return target[key]
      calls.count++
      return () => ({ addColorStop() {} })
    },
    set(target, key, value) {
      target[key] = value
      return true
    },
  }) as unknown as CanvasRenderingContext2D
  return { ctx, strokes, calls }
}

/** Every drawn point, and the drawn length. */
function ink(strokes: Stroke[]) {
  const xs: number[] = []
  const ys: number[] = []
  let length = 0
  for (const { points } of strokes) {
    for (let n = 0; n < points.length; n += 2) {
      if (Number.isNaN(points[n]!)) continue
      xs.push(points[n]!)
      ys.push(points[n + 1]!)
      if (n >= 2 && !Number.isNaN(points[n - 2]!)) length += Math.hypot(points[n]! - points[n - 2]!, points[n + 1]! - points[n - 1]!)
    }
  }
  return { xs, ys, length, meanY: ys.reduce((s, y) => s + y, 0) / (ys.length || 1) }
}

const traced = traceField()
const colours = ['#cba6f7', '#b4befe', '#89b4fa', '#89dceb', '#94e2d5']
const mask = {} as CanvasImageSource
// A 1440 by 900 card with a 680 by 136 box docked near its foot, as in an empty session.
const box = { x0: 380, y0: 722, x1: 1060, y1: 858 }
let field: Field

function frame(draw: (ctx: CanvasRenderingContext2D) => unknown) {
  const { ctx, strokes } = canvas(field.width, field.height)
  const result = draw(ctx)
  return { ...ink(strokes), strokes, result }
}

const fromBox = (x: number, y: number) => Math.hypot(Math.max(0, box.x0 - x, x - box.x1), Math.max(0, box.y0 - y, y - box.y1))

/** The distance from (`x`, `y`) to the nearest line of the rest drawing. */
function toRest(x: number, y: number) {
  let best = Number.POSITIVE_INFINITY
  for (const L of field.lines) {
    for (let k = 0; k < L.n - 1; k++) {
      const [ax, ay, bx, by] = [L.X[k]!, L.Y[k]!, L.X[k + 1]!, L.Y[k + 1]!]
      if (Math.min(ax, bx) > x + best || Math.max(ax, bx) < x - best || Math.min(ay, by) > y + best || Math.max(ay, by) < y - best) continue
      const t = Math.max(0, Math.min(1, ((x - ax) * (bx - ax) + (y - ay) * (by - ay)) / ((bx - ax) ** 2 + (by - ay) ** 2 || 1)))
      best = Math.min(best, Math.hypot(ax + (bx - ax) * t - x, ay + (by - ay) * t - y))
    }
  }
  return best
}

beforeEach(() => {
  field = place(traced, { width: 1440, height: 900, cx: 720, cy: 790, box: { width: 680, height: 136 }, colours, lift: 0.35, level: 0.24 })
})

describe('the stream field on a canvas', () => {
  it('places the lines on the canvas and leaves every other one out for a narrow box', () => {
    expect(field.lines.length).toBeGreaterThan(80)
    const narrow = place(traced, { width: 390, height: 700, cx: 195, cy: 600, box: { width: 340, height: 120 }, colours, lift: 0, level: 0.24 })
    expect(narrow.lines.length).toBeLessThan(field.lines.length / 1.5)
  })

  it('paints its rest in tiles that each hold only their own part and together hold every line', () => {
    const cols = Math.ceil(field.width / tileSize)
    const rows = Math.ceil(field.height / tileSize)
    let total = 0
    for (let y = 0; y < rows; y++) {
      for (let x = 0; x < cols; x++) {
        const { ctx, strokes } = canvas(tileSize, tileSize)
        const tile = { ctx, x: x * tileSize, y: y * tileSize }
        repaint(field, [tile], 1, mask, tile.x, tile.y, tile.x + tileSize, tile.y + tileSize, still)
        const drawn = ink(strokes)
        expect(drawn.length).toBeGreaterThan(0)
        // A segment that crosses into the tile is drawn whole; none lies far outside it.
        for (const n of drawn.xs.keys()) {
          expect(drawn.xs[n]!).toBeGreaterThan(tile.x - 400)
          expect(drawn.xs[n]!).toBeLessThan(tile.x + tileSize + 400)
        }
        total += drawn.length
      }
    }
    let whole = 0
    for (const L of field.lines) whole += L.S[Math.min(L.n - 1, L.last + 1)]! - L.S[Math.max(0, L.first - 1)]!
    expect(total).toBeGreaterThan(whole * 0.98)
  })

  it('bends only the lines near the pointer, away from it, by a few pixels, and repaints only the tiles it meets', () => {
    const line = field.lines.find((L) => L.Y.some((y, n) => y > 150 && y < 250 && L.X[n]! > 400 && L.X[n]! < 500))!
    const k = line.Y.findIndex((y, n) => y > 150 && y < 250 && line.X[n]! > 400 && line.X[n]! < 500)
    const pointer = { x: line.X[k]! + line.NX[k]! * 8, y: line.Y[k]! + line.NY[k]! * 8 }
    const tiles = Array.from({ length: 15 }, (_, i) => ({ ...canvas(tileSize, tileSize), x: (i % 5) * tileSize, y: Math.floor(i / 5) * tileSize }))
    const nearest = (a: number) => {
      for (const tile of tiles) tile.strokes.length = tile.calls.count = 0
      const r = bendReach
      repaint(field, tiles as Tile[], 1, mask, pointer.x - r, pointer.y - r, pointer.x + r, pointer.y + r, { ...pointer, a })
      let best = Number.POSITIVE_INFINITY
      for (const { strokes } of tiles) {
        for (const { points } of strokes) {
          for (let n = 2; n < points.length; n += 2) {
            const [ax, ay, bx, by] = [points[n - 2]!, points[n - 1]!, points[n]!, points[n + 1]!]
            if (Number.isNaN(ax) || Number.isNaN(bx)) continue
            const t = Math.max(0, Math.min(1, ((pointer.x - ax) * (bx - ax) + (pointer.y - ay) * (by - ay)) / ((bx - ax) ** 2 + (by - ay) ** 2 || 1)))
            best = Math.min(best, Math.hypot(ax + (bx - ax) * t - pointer.x, ay + (by - ay) * t - pointer.y))
          }
        }
      }
      return best
    }
    const rest = nearest(0)
    const pushed = nearest(1)
    expect(pushed).toBeGreaterThan(rest + 1)
    expect(pushed).toBeLessThan(rest + 7)
    // The pointer sits in the top left tile, near its edge: one to four tiles are touched, the rest not at all.
    const touched = tiles.filter((tile) => tile.calls.count > 0).length
    expect(touched).toBeGreaterThanOrEqual(1)
    expect(touched).toBeLessThanOrEqual(4)
  })

  it('enters from upstream behind bright heads, dimmed beside the box, then hands over to the rest drawing', () => {
    const early = frame((ctx) => drawEnter(ctx, field, 0.15))
    const late = frame((ctx) => drawEnter(ctx, field, 0.6))
    expect(early.length).toBeGreaterThan(0)
    expect(early.meanY).toBeLessThan(late.meanY)
    expect(late.length).toBeGreaterThan(early.length)
    expect(Math.max(...late.strokes.map((s) => s.alpha))).toBeGreaterThan(field.level * 1.5)
    expect(late.result).toBe(0)
    for (let u = 0.3; u < 0.95; u += 0.05) {
      const { strokes } = frame((ctx) => drawEnter(ctx, field, u))
      const bright = ink(strokes.filter((s) => s.alpha > field.level * 2.2))
      for (const n of bright.xs.keys()) expect(fromBox(bright.xs[n]!, bright.ys[n]!)).toBeGreaterThan(26)
    }
    const done = frame((ctx) => drawEnter(ctx, field, 1))
    expect(done.result).toBe(1)
    expect(done.length).toBe(0)
  })

  it('surges: the lines break into streaks with bright heads and are carried off downstream', () => {
    const rest = field.lines.reduce((sum, L) => sum + L.S[L.n - 1]!, 0)
    const steps = [0.1, 0.4, 0.7, 0.95].map((u) => frame((ctx) => drawLeave(ctx, field, 'surge', u)))
    expect(steps[0]!.length).toBeLessThan(rest)
    for (let n = 1; n < steps.length; n++) {
      expect(steps[n]!.length).toBeLessThan(steps[n - 1]!.length)
      expect(steps[n]!.meanY).toBeGreaterThan(steps[n - 1]!.meanY)
    }
    expect(Math.max(...steps[1]!.strokes.map((s) => s.alpha))).toBeGreaterThan(field.level * 1.5)
    expect(frame((ctx) => drawLeave(ctx, field, 'surge', 1)).length).toBe(0)
  })

  it('ripples out from the caret, bowing only the lines its ring passes, then runs out downstream', () => {
    const caret: [number, number] = [400, 790]
    // Before the current runs out, the ring alone moves the lines; its bright crest rides on it.
    const ring = frame((ctx) => drawLeave(ctx, field, { ripple: caret }, 0.12))
    const r = (n: number) => Math.hypot(ring.xs[n]! - caret[0], ring.ys[n]! - caret[1])
    const radii = [...ring.xs.keys()].map(r)
    const crest = ink(ring.strokes.filter((s) => s.alpha > field.level * 1.5))
    expect(crest.xs.length).toBeGreaterThan(20)
    const crestRadius = crest.xs.reduce((sum, x, n) => sum + Math.hypot(x - caret[0], crest.ys[n]! - caret[1]), 0) / crest.xs.length
    let moved = 0
    for (const n of radii.keys()) {
      if (n % 7) continue
      const off = toRest(ring.xs[n]!, ring.ys[n]!)
      if (Math.abs(radii[n]! - crestRadius) > 170) expect(off).toBeLessThan(0.5)
      else moved = Math.max(moved, off)
    }
    expect(moved).toBeGreaterThan(3)
    expect(moved).toBeLessThan(14)
    const steps = [0.4, 0.7, 0.95].map((u) => frame((ctx) => drawLeave(ctx, field, { ripple: caret }, u)))
    for (let n = 1; n < steps.length; n++) {
      expect(steps[n]!.length).toBeLessThan(steps[n - 1]!.length)
      expect(steps[n]!.meanY).toBeGreaterThan(steps[n - 1]!.meanY)
    }
    expect(frame((ctx) => drawLeave(ctx, field, { ripple: caret }, 1)).length).toBe(0)
  })

  it('combs the streaks flat onto the terminal rows, clears what lies outside its text block early, then leaves nothing', () => {
    const rows: FieldRows = { top: 120, pitch: 20, count: 12, left: 16, right: 700, text: { 0: [16, 400, 0.5] } }
    const onRow = (y: number) => Math.abs((y - rows.top) / rows.pitch - Math.round((y - rows.top) / rows.pitch))
    const flat = frame((ctx) => drawLeave(ctx, field, { comb: rows }, 0.66))
    expect(flat.ys.length).toBeGreaterThan(0)
    for (const y of flat.ys) expect(onRow(y)).toBeLessThan(0.01)
    for (const y of flat.ys) expect(y).toBeLessThan(rows.top + rows.pitch * (rows.count + 0.5))
    const moving = frame((ctx) => drawLeave(ctx, field, { comb: rows }, 0.1))
    expect(moving.ys.some((y) => onRow(y) > 0.1)).toBe(true)
    expect(moving.ys.some((y) => y > rows.top + rows.pitch * (rows.count + 2))).toBe(true)
    expect(frame((ctx) => drawLeave(ctx, field, { comb: rows }, 1)).length).toBe(0)
  })

  it('rehearses every motion on a scratch canvas', () => {
    const { ctx, strokes } = canvas(8, 8)
    rehearse(ctx, field, mask)
    expect(strokes.length).toBeGreaterThan(0)
  })
})
