// The stream field on canvas: its rest drawing in tiles, the pointer's bend,
// and the frames of its enter and its leaves. A frame function draws the frame
// at `u`, from 0 to 1 of its motion's length, so its duration stays a token.

import { boxWidth, reach, type Streamline } from '@/lib/streamlines'

/** A drawing context: the page's own canvas, or one handed to the drawing worker. */
export type Ctx = CanvasRenderingContext2D | OffscreenCanvasRenderingContext2D

/** Colour bands along the splash's run: one solid colour per band strokes several times faster than a gradient. */
const bands = 16
/** A line's level is out of six, so a stroke can fade in steps without a path of its own. */
const full = 6
const strokes = [1, 0.72, 0.46]
/** Narrower than this share of the box the field is drawn for, every other line is left out and the rest are thicker, so the spacing holds. */
const thin = 0.75
const cell = 32
/** The rest drawing's tiles, in CSS pixels: a bend repaints, and the browser uploads, only the one to four it touches. */
export const tileSize = 300
/** The fade is a slow gradient, kept at a quarter of the field's size. */
export const maskScale = 0.25
/** Strength across the field, as stops of an ellipse 2.4 by 1.52 fields wide: dimmer where the lines crowd the box's ends, strongest a little way out, and nothing at the edge. */
const fadeStops: [number, number][] = [[0, 0.6], [0.3, 0.65], [0.45, 1], [0.8, 0.55], [1, 0]]

/** The pointer pushes lines apart along their normals, most `sigma` px from it, by at most `depth`, and not at all past `lens`. */
export const bend = { depth: 6, sigma: 36, lens: 104 }
/** How far from the pointer a bend may draw. */
export const bendReach = bend.lens + bend.depth + 2
/** Each head leaves the upstream edge as the front reaches it (`front` px per enter, up to `wait`) and runs at least `speed` along its line per enter; all are in by `finish`, and the rest drawing takes over in the last `blend`. A head dims to a third between `far` and `near` px from the box, where the lines crowd beside the words. */
const enter = { speed: 1190, front: 1310, wait: 0.55, jitter: 0.085, finish: 0.95, tail: 56, chunks: 4, blend: 0.2, near: 16, far: 48 }

interface Streaks {
  /** The gaps between streaks open to this share between `g0` and `g1`. */
  gap: number
  g0: number
  g1: number
  /** Travel per streak at the start. */
  period: number
  /** Streaks lengthen by this share by `s1`. */
  stretch: number
  /** Each line is carried off downstream between `s0` and `s1`. */
  s0: number
  s1: number
  /** Bright heads on the heaviest lines, as a share of a streak. */
  heads: number
  /** The lines brighten by this share as the current quickens. */
  swell: number
}
const surge: Streaks = { gap: 0.5, g0: 0.06, g1: 0.42, period: 120, stretch: 1.3, s0: 0.08, s1: 0.9, heads: 0.38, swell: 0.41 }
const runOut: Streaks = { gap: 0.34, g0: 0, g1: 0.39, period: 120, stretch: 0.6, s0: 0, s1: 0.93, heads: 0, swell: 0 }
/** A ring leaves the caret and passes the field's far corner by `out`, bowing the lines by up to `swell` px over a wave `width` px long and brightening them `lift` times at its crest; the current runs out behind it from `after`. */
const ripple = { out: 0.72, swell: 12, width: 46, lift: 3, after: 0.18 }
/** The streaks stop by `g1`, slide on by `shift`, and lie flat on the rows between `c0` and `c1`; streaks outside the terminal's text block are gone by `clear`. */
const comb = { gap: 0.46, g0: 0.03, g1: 0.31, period: 110, shift: 0.07, c0: 0.18, c1: 0.65, clear: 0.48, swell: 0.25 }

const clamp = (x: number) => (x < 0 ? 0 : x > 1 ? 1 : x)
const smooth = (a: number, b: number, x: number) => {
  const t = clamp((x - a) / (b - a))
  return t * t * (3 - 2 * t)
}
const inOut = (x: number) => (x < 0.5 ? 4 * x * x * x : 1 - (-2 * x + 2) ** 3 / 2)
const hash = (n: number) => {
  const s = Math.sin(n * 127.1 + 311.7) * 43758.5453
  return s - Math.floor(s)
}

/** Strokes gathered by strength and colour band, kept between frames so a frame allocates nothing; a coarse ink keeps half the bands. */
class Ink {
  private readonly points: Float32Array[] = []
  private readonly size = new Int32Array(3 * 8 * bands)
  private readonly used: number[] = []
  private key = -1
  private x = 0
  private y = 0
  constructor(private readonly coarse = false) {}

  clear() {
    for (const key of this.used) this.size[key] = 0
    this.used.length = 0
    this.key = -1
  }

  /** The next point starts a new run. */
  lift() {
    this.key = -1
  }

  /** A point at strength `group` (a line's weight times eight plus its level out of six) in colour band `band`. */
  to(x: number, y: number, group: number, band: number) {
    const key = group * bands + (this.coarse ? band & ~1 : band)
    if (key !== this.key) {
      // NaN marks a move; a run that changes key carries on from its last point.
      this.put(key, Number.NaN, Number.NaN)
      if (this.key >= 0) this.put(key, this.x, this.y)
      this.key = key
    }
    this.put(key, x, y)
    this.x = x
    this.y = y
  }

  private put(key: number, x: number, y: number) {
    let buffer = this.points[key]
    const n = this.size[key]!
    if (!n) this.used.push(key)
    if (!buffer || n + 2 > buffer.length) {
      const grown = new Float32Array(Math.max(256, (buffer?.length ?? 0) * 2))
      if (buffer) grown.set(buffer.subarray(0, n))
      this.points[key] = buffer = grown
    }
    buffer[n] = x
    buffer[n + 1] = y
    this.size[key] = n + 2
  }

  stroke(ctx: Ctx, colours: string[], scale: number) {
    for (const key of this.used) {
      const group = Math.floor(key / bands)
      const alpha = Math.min(1, strokes[group >> 3]! * ((group & 7) / full) * scale)
      if (alpha <= 0) continue
      const buffer = this.points[key]!
      const n = this.size[key]!
      ctx.beginPath()
      for (let i = 0; i < n; i += 2) {
        if (Number.isNaN(buffer[i]!)) {
          i += 2
          ctx.moveTo(buffer[i]!, buffer[i + 1]!)
        } else ctx.lineTo(buffer[i]!, buffer[i + 1]!)
      }
      ctx.globalAlpha = alpha
      ctx.strokeStyle = colours[key % bands]!
      ctx.stroke()
    }
    ctx.globalAlpha = 1
  }
}

interface Line {
  n: number
  weight: number
  X: Float32Array
  Y: Float32Array
  /** Distance along the line. */
  S: Float32Array
  NX: Float32Array
  NY: Float32Array
  /** Each point's distance from the box. */
  D: Float32Array
  /** The colour band of the segment that starts at each point. */
  band: Uint8Array
  t: Float32Array
  /** The first and last points on the canvas, and the travel times just outside them. */
  first: number
  last: number
  tEntry: number
  tExit: number
  /** A fixed share, 0 to 1, that staggers the line's streaks and head. */
  h: number
  /** When its head leaves, as a share of the enter, and its speed, in travel per enter. */
  d: number
  k: number
  /** The index of its first segment among all the field's segments. */
  o: number
}

/** The lines placed on one canvas, indexed by cell for the pointer, with their colours and the inks that draw them. */
export interface Field {
  width: number
  height: number
  cx: number
  cy: number
  scale: number
  lw: number
  lines: Line[]
  /** Each segment's line, and the segments each cell lists, one cell's after another from `cellStart`. */
  segLine: Uint16Array
  cellStart: Int32Array
  cellItems: Int32Array
  cols: number
  rows: number
  /** A segment is in the latest gather when its mark is `tick`; `lo` and `hi` bound the gather. */
  mark: Uint32Array
  tick: number
  lo: number
  hi: number
  ink: string[]
  lit: string[]
  /** The rest drawing's strength, which the motion frames draw at. */
  level: number
  /** How much brighter a moving line draws than a line at rest, for being thinner. */
  gain: number
  still: Ink
  moving: Ink
  bright: Ink[]
}

/** The terminal rows a comb lays the lines on, in pixels from the field's top left. */
export interface FieldRows {
  /** The first row's centre and the distance between rows. */
  top: number
  pitch: number
  /** The text block: how many rows it holds, and its left and right edges. */
  count: number
  left: number
  right: number
  /** The rows that hold text: its left and right edges, and when it lands, as a share of the comb. */
  text: Record<number, [left: number, right: number, at: number]>
}

/** How the field leaves: the current surges off downstream, ripples out from a point in the field and runs out, or combs flat into terminal rows. */
export type Leave = 'surge' | { ripple: [x: number, y: number] } | { comb: FieldRows }

const hex = (colour: string) => {
  const v = Number.parseInt(colour.trim().slice(1), 16)
  return [(v >> 16) & 255, (v >> 8) & 255, v & 255]
}

/** Five colours spread over the bands; `lift` moves each toward white. */
function palette(colours: string[], lift: number): string[] {
  const rgb = colours.map(hex)
  const stops = [0, 0.3, 0.55, 0.78, 1]
  return Array.from({ length: bands }, (_, b) => {
    const u = (b + 0.5) / bands
    let i = 0
    while (i < 3 && u > stops[i + 1]!) i++
    const g = (u - stops[i]!) / (stops[i + 1]! - stops[i]!)
    const mixed = rgb[i]!.map((v, j) => v + (rgb[i + 1]![j]! - v) * g)
    return `rgb(${mixed.map((v) => Math.round(v + (255 - v) * lift)).join(' ')})`
  })
}

/**
 * The traced lines around a box centred at (`cx`, `cy`), on a canvas `width`
 * by `height`. `colours` are the run's five colours; `lift` brightens the
 * heads toward white.
 */
export function place(
  traced: Streamline[],
  o: { width: number; height: number; cx: number; cy: number; box: { width: number; height: number }; colours: string[]; lift: number; level: number },
): Field {
  const { width, height, cx, cy } = o
  const scale = o.box.width / boxWidth
  const hw = o.box.width / 2
  const hh = o.box.height / 2
  const narrow = scale < thin
  const gx = cx - 700 * scale
  const gy = cy - 460
  const gdx = 1400 * scale
  const gdy = 920
  const g2 = gdx * gdx + gdy * gdy
  const bandAt = (x: number, y: number) => Math.max(0, Math.min(bands - 1, Math.floor((((x - gx) * gdx + (y - gy) * gdy) / g2) * bands)))
  const lines: Line[] = []
  let segments = 0
  traced.forEach((src, si) => {
    if (narrow && src.odd) return
    const n = src.times.length
    const [X, Y, S, NX, NY, D] = [0, 0, 0, 0, 0, 0].map(() => new Float32Array(n)) as [Float32Array, Float32Array, Float32Array, Float32Array, Float32Array, Float32Array]
    const band = new Uint8Array(n)
    let first = -1
    let last = -1
    for (let k = 0; k < n; k++) {
      X[k] = cx + src.points[k * 2]! * scale
      Y[k] = cy + src.points[k * 2 + 1]!
      D[k] = Math.hypot(Math.max(0, Math.abs(X[k]! - cx) - hw), Math.max(0, Math.abs(Y[k]! - cy) - hh))
      if (k) {
        S[k] = S[k - 1]! + Math.hypot(X[k]! - X[k - 1]!, Y[k]! - Y[k - 1]!)
        band[k - 1] = bandAt((X[k]! + X[k - 1]!) / 2, (Y[k]! + Y[k - 1]!) / 2)
      }
      if (X[k]! > -6 && X[k]! < width + 6 && Y[k]! > -6 && Y[k]! < height + 6) {
        if (first < 0) first = k
        last = k
      }
    }
    if (first < 0) return
    band[n - 1] = band[Math.max(0, n - 2)]!
    for (let k = 0; k < n; k++) {
      const a = Math.max(0, k - 1)
      const b = Math.min(n - 1, k + 1)
      const tx = X[b]! - X[a]!
      const ty = Y[b]! - Y[a]!
      const l = Math.hypot(tx, ty) || 1
      NX[k] = -ty / l
      NY[k] = tx / l
    }
    const t = src.times
    const h = hash(si + 1)
    const tEntry = t[Math.max(0, first - 1)]!
    const tExit = t[Math.min(n - 1, last + 1)]!
    // The front comes from upstream, up and to the left: the current leans 0.22 rad off straight down.
    const d = Math.min(enter.wait, Math.max(0, X[first]! * 0.22 + Y[first]! * 0.98) / enter.front) + h * enter.jitter
    const k = Math.max(enter.speed, (tExit - tEntry + enter.tail) / (enter.finish - d))
    lines.push({ n, weight: src.weight, X, Y, S, NX, NY, D, band, t, first, last, tEntry, tExit, h, d, k, o: segments })
    segments += n - 1
  })
  const cols = Math.ceil(width / cell)
  const rows = Math.ceil(height / cell)
  const segLine = new Uint16Array(segments)
  const cellStart = new Int32Array(cols * rows + 1)
  // Every segment on the canvas, listed in each cell its box touches: counted, then filled.
  const visit = (list: (c: number, g: number) => void) =>
    lines.forEach((L, li) => {
      for (let k = Math.max(0, L.first - 1); k < Math.min(L.n - 1, L.last + 1); k++) {
        segLine[L.o + k] = li
        const x0 = Math.max(0, Math.floor(Math.min(L.X[k]!, L.X[k + 1]!) / cell))
        const x1 = Math.min(cols - 1, Math.floor(Math.max(L.X[k]!, L.X[k + 1]!) / cell))
        const y0 = Math.max(0, Math.floor(Math.min(L.Y[k]!, L.Y[k + 1]!) / cell))
        const y1 = Math.min(rows - 1, Math.floor(Math.max(L.Y[k]!, L.Y[k + 1]!) / cell))
        for (let y = y0; y <= y1; y++) for (let x = x0; x <= x1; x++) list(y * cols + x, L.o + k)
      }
    })
  visit((c) => cellStart[c + 1]!++)
  for (let c = 0; c < cols * rows; c++) cellStart[c + 1]! += cellStart[c]!
  const cellItems = new Int32Array(cellStart[cols * rows]!)
  const fill = cellStart.slice(0, -1)
  visit((c, g) => (cellItems[fill[c]!++] = g))
  return {
    width, height, cx, cy, scale, lw: narrow ? 1.4 : 1, lines, segLine, cellStart, cellItems, cols, rows,
    mark: new Uint32Array(segments), tick: 0, lo: 0, hi: -1,
    ink: palette(o.colours, 0), lit: palette(o.colours, o.lift), level: o.level, gain: 1,
    still: new Ink(), moving: new Ink(true), bright: Array.from({ length: enter.chunks }, () => new Ink(true)),
  }
}

/** Paints the fade into `ctx`, a canvas `maskScale` times the field's size. */
export function paintMask(ctx: Ctx, field: Field) {
  const rx = reach.x * field.scale * maskScale
  const ry = reach.y * maskScale
  const x = field.cx * maskScale
  const y = field.cy * maskScale
  ctx.setTransform(1, 0, 0, 1, 0, 0)
  ctx.clearRect(0, 0, ctx.canvas.width, ctx.canvas.height)
  ctx.setTransform(rx, 0, 0, ry, x, y)
  const gradient = ctx.createRadialGradient(0, 0, 0, 0, 0, 1)
  for (const [at, alpha] of fadeStops) gradient.addColorStop(at, `rgb(0 0 0 / ${alpha})`)
  ctx.fillStyle = gradient
  ctx.fillRect(-x / rx, -y / ry, ctx.canvas.width / rx, ctx.canvas.height / ry)
  ctx.setTransform(1, 0, 0, 1, 0, 0)
}

/** The fade as a CSS mask, for the motion canvas: it costs no script on any frame. */
export function fadeMask(field: Pick<Field, 'cx' | 'cy' | 'scale'>): string {
  const stops = fadeStops.map(([at, alpha]) => `rgb(0 0 0 / ${alpha}) ${at * 100}%`).join(', ')
  return `radial-gradient(${reach.x * field.scale}px ${reach.y}px at ${field.cx}px ${field.cy}px, ${stops})`
}

/** The pointer at (`x`, `y`) in the field, bending at share `a` of its full depth. */
export interface Bend {
  x: number
  y: number
  a: number
}

export const still: Bend = { x: 0, y: 0, a: 0 }

/** Marks the segments the index lists in the rectangle. */
function gather(field: Field, x0: number, y0: number, x1: number, y1: number) {
  const { cellStart, cellItems, mark, cols } = field
  const tick = ++field.tick
  let lo = mark.length
  let hi = -1
  for (let gy = Math.max(0, Math.floor(y0 / cell)); gy <= Math.min(field.rows - 1, Math.floor(y1 / cell)); gy++) {
    for (let gx = Math.max(0, Math.floor(x0 / cell)); gx <= Math.min(cols - 1, Math.floor(x1 / cell)); gx++) {
      for (let i = cellStart[gy * cols + gx]!; i < cellStart[gy * cols + gx + 1]!; i++) {
        const g = cellItems[i]!
        mark[g] = tick
        if (g < lo) lo = g
        if (g > hi) hi = g
      }
    }
  }
  field.lo = lo
  field.hi = hi
}

/** The gathered segments into `ink`, pushed apart around the pointer. */
function trace(field: Field, ink: Ink, { x: bx, y: by, a }: Bend) {
  const { depth, sigma, lens } = bend
  const r2max = lens * lens
  const K = (depth * a * Math.sqrt(Math.E)) / sigma
  const s2 = 2 * sigma * sigma
  const { lines, segLine, mark, tick } = field
  let group = 0
  const put = (x: number, y: number, nx: number, ny: number, b: number) => {
    const dx = x - bx
    const dy = y - by
    const r2 = dx * dx + dy * dy
    if (K && r2 < r2max) {
      const push = K * (dx * nx + dy * ny) * Math.exp(-r2 / s2) * (1 - r2 / r2max) ** 2
      x += nx * push
      y += ny * push
    }
    ink.to(x, y, group, b)
  }
  let previous = -2
  for (let g = field.lo; g <= field.hi; g++) {
    if (mark[g] !== tick) continue
    const L = lines[segLine[g]!]!
    const k = g - L.o
    group = L.weight * 8 + full
    if (g !== previous + 1 || k === 0) {
      ink.lift()
      put(L.X[k]!, L.Y[k]!, L.NX[k]!, L.NY[k]!, L.band[k]!)
    }
    previous = g
    const ax = L.X[k]!
    const ay = L.Y[k]!
    const cx = L.X[k + 1]!
    const cy = L.Y[k + 1]!
    const near = K && Math.min(ax, cx) - lens < bx && Math.max(ax, cx) + lens > bx && Math.min(ay, cy) - lens < by && Math.max(ay, cy) + lens > by
    // A long straight run bends in its middle, so near the pointer it is cut into 4px steps.
    const steps = near ? Math.ceil((L.S[k + 1]! - L.S[k]!) / 4) : 1
    for (let j = 1; j <= steps; j++) {
      const f = j / steps
      const nx = L.NX[k]! + (L.NX[k + 1]! - L.NX[k]!) * f
      const ny = L.NY[k]! + (L.NY[k + 1]! - L.NY[k]!) * f
      const nl = Math.hypot(nx, ny) || 1
      put(ax + (cx - ax) * f, ay + (cy - ay) * f, nx / nl, ny / nl, L.band[k]!)
    }
  }
}

/** One canvas of the rest drawing, `tileSize` CSS pixels square, its top left at (`x`, `y`) in the field. */
export interface Tile {
  ctx: Ctx
  x: number
  y: number
}

/**
 * Repaints the rectangle from (`x0`, `y0`) to (`x1`, `y1`) on each tile it
 * meets, at `density` device pixels per CSS pixel: only the segments the index
 * lists there, bent around `pointer`, with the fade from `mask` multiplied in.
 */
export function repaint(field: Field, tiles: readonly Tile[], density: number, mask: CanvasImageSource, x0: number, y0: number, x1: number, y1: number, pointer: Bend) {
  const ink = field.still
  ink.clear()
  gather(field, x0 - 2, y0 - 2, x1 + 2, y1 + 2)
  trace(field, ink, pointer)
  const side = Math.round(tileSize * density)
  for (const { ctx, x, y } of tiles) {
    const X0 = Math.max(0, Math.floor((x0 - x) * density))
    const Y0 = Math.max(0, Math.floor((y0 - y) * density))
    const X1 = Math.min(side, Math.ceil((x1 - x) * density))
    const Y1 = Math.min(side, Math.ceil((y1 - y) * density))
    if (X1 <= X0 || Y1 <= Y0) continue
    ctx.save()
    ctx.setTransform(1, 0, 0, 1, 0, 0)
    ctx.clearRect(X0, Y0, X1 - X0, Y1 - Y0)
    ctx.beginPath()
    ctx.rect(X0, Y0, X1 - X0, Y1 - Y0)
    ctx.clip()
    pen(ctx, field, density, x, y)
    ink.stroke(ctx, field.ink, 1)
    ctx.setTransform(1, 0, 0, 1, 0, 0)
    ctx.globalCompositeOperation = 'destination-in'
    const m = maskScale / density
    ctx.drawImage(mask, x * maskScale + X0 * m, y * maskScale + Y0 * m, (X1 - X0) * m, (Y1 - Y0) * m, X0, Y0, X1 - X0, Y1 - Y0)
    ctx.restore()
  }
}

function pen(ctx: Ctx, field: Field, density: number, x = 0, y = 0) {
  ctx.setTransform(density, 0, 0, density, -x * density, -y * density)
  ctx.lineWidth = field.lw
  ctx.lineJoin = 'round'
  // Butt ends, so a run's pieces in two bands meet without overlapping.
  ctx.lineCap = 'butt'
}

/**
 * A motion frame starts on a clear canvas, drawn at the canvas's own density.
 * A stroke wider than a device pixel takes the slow path in software, so a
 * moving line is one device pixel wide and as much brighter as the line it
 * stands for is wider.
 */
function begin(ctx: Ctx, field: Field) {
  ctx.setTransform(1, 0, 0, 1, 0, 0)
  ctx.clearRect(0, 0, ctx.canvas.width, ctx.canvas.height)
  const k = ctx.canvas.width / field.width
  pen(ctx, field, k)
  const device = Math.min(1, field.lw * k)
  ctx.lineWidth = device / k
  field.gain = (field.lw * k) / device
  field.moving.clear()
  for (const ink of field.bright) ink.clear()
}

type Emit = (x: number, y: number, s: number, band: number) => void

/** The index of the point of `L` at or before travel time `time`. */
function indexAt(L: Line, time: number) {
  let k = 0
  let hi = L.n - 1
  while (hi - k > 1) {
    const m = (k + hi) >> 1
    if (L.t[m]! <= time) k = m
    else hi = m
  }
  return k
}

/** Line `L` between travel times `ta` and `tb`, a point at a time through `emit` with its distance along the line; `split(k)` cuts segment `k` into that many steps. */
function span(L: Line, ta: number, tb: number, emit: Emit, split?: (k: number) => number) {
  const { t, n, X, Y, S, band } = L
  if (tb <= t[0]! || ta >= t[n - 1]! || tb <= ta) return
  let k = ta > t[0]! ? indexAt(L, ta) : 0
  const along = (time: number) => clamp((time - t[k]!) / (t[k + 1]! - t[k]! || 1))
  let f = along(ta)
  let px = X[k]! + (X[k + 1]! - X[k]!) * f
  let py = Y[k]! + (Y[k + 1]! - Y[k]!) * f
  let ps = S[k]! + (S[k + 1]! - S[k]!) * f
  emit(px, py, ps, band[k]!)
  for (; k < n - 1; k++) {
    const end = t[k + 1]! >= tb
    f = end ? along(tb) : 1
    const qx = X[k]! + (X[k + 1]! - X[k]!) * f
    const qy = Y[k]! + (Y[k + 1]! - Y[k]!) * f
    const qs = S[k]! + (S[k + 1]! - S[k]!) * f
    const steps = split ? split(k) : 1
    for (let j = 1; j < steps; j++) emit(px + ((qx - px) * j) / steps, py + ((qy - py) * j) / steps, ps + ((qs - ps) * j) / steps, band[k]!)
    emit(qx, qy, qs, band[k]!)
    if (end) return
    px = qx
    py = qy
    ps = qs
  }
}

/** The streak windows of line `L` at `u`, from share `s` of it on, in travel time, handed to `fn(ta, tb)`. */
function windows(L: Line, u: number, cfg: Pick<Streaks, 'gap' | 'g0' | 'g1' | 'period'> & Partial<Streaks>, s: number, fn: (ta: number, tb: number) => void) {
  const length = L.tExit - L.tEntry
  if (length <= 0) return
  const open = 1 - cfg.gap * smooth(cfg.g0, cfg.g1, u)
  const count = Math.max(1, length / cfg.period) / (cfg.stretch ? 1 + cfg.stretch * smooth(cfg.g0, cfg.s1!, u) : 1)
  for (let m = -1; ; m++) {
    let a = s + (m + L.h) / count
    const b = a + open / count
    if (a >= 1) break
    if (b <= s) continue
    if (a < s) a = s
    fn(L.tEntry + a * length, L.tEntry + Math.min(b, 1) * length)
  }
}

/** Draws the lines at the rest drawing's strength, and the bright parts in `heads` of the bright inks lifted toward white. */
function finish(ctx: Ctx, field: Field, swell: number, heads = 0, level = 0, glow = false) {
  field.moving.stroke(ctx, field.ink, field.level * (1 + swell) * field.gain)
  if (!heads) return
  for (let j = 0; j < heads; j++) field.bright[j]!.stroke(ctx, field.lit, level * field.gain * (1 - j / heads) ** 1.6)
  if (!glow) return
  ctx.lineWidth *= 3.2
  field.bright[0]!.stroke(ctx, field.lit, 0.12 * level)
}

/**
 * The enter at `u`: the current is released from upstream, and each line is
 * drawn behind a bright head that races down it, parts around the box and runs
 * on. Returns how far the rest drawing has taken over, 0 to 1.
 */
export function drawEnter(ctx: Ctx, field: Field, u: number): number {
  ctx.save()
  begin(ctx, field)
  if (u < 1) {
    let ink = field.moving
    let group = 0
    const emit: Emit = (x, y, _s, b) => ink.to(x, y, group, b)
    for (const L of field.lines) {
      const e = u - L.d
      if (e <= 0) continue
      const head = L.tEntry + L.k * e
      ink = field.moving
      group = L.weight * 8 + full
      ink.lift()
      span(L, Number.NEGATIVE_INFINITY, head, emit)
      if (head - enter.tail < L.tExit) {
        let near = Number.POSITIVE_INFINITY
        for (let k = indexAt(L, head - enter.tail); k <= Math.min(L.n - 1, indexAt(L, head) + 1); k++) near = Math.min(near, L.D[k]!)
        group = Math.max(1, Math.round(full * (0.3 + 0.7 * smooth(enter.near, enter.far, near))))
        for (let j = 0; j < enter.chunks; j++) {
          ink = field.bright[j]!
          ink.lift()
          span(L, head - (enter.tail * (j + 1)) / enter.chunks, head - (enter.tail * j) / enter.chunks, emit)
        }
      }
    }
    finish(ctx, field, 0, enter.chunks, Math.min(1, field.level * 3.6), true)
  }
  ctx.restore()
  return smooth(1 - enter.blend, 1, u)
}

function streaks(ctx: Ctx, field: Field, cfg: Streaks, u: number) {
  const level = cfg.heads ? smooth(0.12, 0.38, u) : 0
  const [lead, tail] = field.bright as [Ink, Ink]
  let L = field.lines[0]!
  let ink = field.moving
  let group = 0
  const emit: Emit = (x, y, _s, b) => ink.to(x, y, group, b)
  const cut = (ta: number, tb: number) => {
    ink = field.moving
    group = L.weight * 8 + full
    ink.lift()
    span(L, ta, tb, emit)
    if (level > 0.02 && L.weight === 0) {
      const head = Math.min(36, (tb - ta) * cfg.heads)
      group = full
      ink = lead
      ink.lift()
      span(L, tb - head / 2, tb, emit)
      ink = tail
      ink.lift()
      span(L, tb - head, tb - head / 2, emit)
    }
  }
  for (L of field.lines) {
    const s = 1.06 * clamp(((u - cfg.s0) * (0.9 + 0.2 * L.h)) / (cfg.s1 - cfg.s0)) ** 2
    if (s < 1) windows(L, u, cfg, s, cut)
  }
  finish(ctx, field, cfg.swell * smooth(0, 0.25, u), level > 0.02 ? 2 : 0, Math.min(1, field.level * 3.6) * level)
}

function rippled(ctx: Ctx, field: Field, [ox, oy]: [number, number], u: number) {
  const { width: w, height: h } = field
  const far = Math.max(Math.hypot(ox, oy), Math.hypot(w - ox, oy), Math.hypot(ox, h - oy), Math.hypot(w - ox, h - oy)) + 3 * ripple.width
  const out = clamp(u / ripple.out)
  const R = far * (1 - (1 - out) ** 1.4)
  const swell = ripple.swell * (1 - 0.5 * out)
  const glint = field.bright[0]!
  const ink = field.moving
  let L = field.lines[0]!
  let group = 0
  const near = 3 * ripple.width
  const emit: Emit = (x, y, _s, b) => {
    const dx = x - ox
    const dy = y - oy
    const r = Math.sqrt(dx * dx + dy * dy) || 1
    const v = (R - r) / ripple.width
    if (R <= 0 || v > 3 || v < -3) {
      ink.to(x, y, group, b)
      glint.lift()
      return
    }
    // One swell of the hover's push, outward ahead of the ring and back behind it; the crest brightens.
    const e = Math.exp(-v * v)
    const push = (swell * -2.33 * v * e) / r
    ink.to(x + dx * push, y + dy * push, group, b)
    const level = Math.round(full * e)
    if (level) glint.to(x + dx * push, y + dy * push, level, b)
    else glint.lift()
  }
  const split = (k: number) => {
    const ax = L.X[k]! - ox
    const ay = L.Y[k]! - oy
    const bx = L.X[k + 1]! - ox
    const by = L.Y[k + 1]! - oy
    const length = L.S[k + 1]! - L.S[k]!
    const r0 = Math.sqrt(ax * ax + ay * ay)
    const r1 = Math.sqrt(bx * bx + by * by)
    return Math.min(r0, r1) - length < R + near && Math.max(r0, r1) > R - near ? Math.ceil(length / 12) : 1
  }
  const cut = (ta: number, tb: number) => {
    ink.lift()
    glint.lift()
    span(L, ta, tb, emit, split)
  }
  const later = clamp((u - ripple.after) / (1 - ripple.after))
  for (L of field.lines) {
    group = L.weight * 8 + full
    const s = 1.06 * clamp((later * (0.9 + 0.2 * L.h)) / runOut.s1) ** 2
    if (s < 1) windows(L, later, runOut, s, cut)
  }
  finish(ctx, field, 0)
  glint.stroke(ctx, field.lit, field.level * ripple.lift * field.gain)
}

function combed(ctx: Ctx, field: Field, rows: FieldRows, u: number) {
  const f = inOut(clamp((u - comb.c0) / (comb.c1 - comb.c0)))
  const shift = comb.shift * smooth(0, 0.27, u)
  const ink = field.moving
  let L = field.lines[0]!
  let mx = 0
  let ms = 0
  let ry = 0
  let group = 0
  // Each point lies down on its row, as far along it as it was along the line from the streak's middle.
  const emit: Emit = (x, y, s, b) => ink.to(x + (mx + (s - ms) - x) * f, y + (ry - y) * f, group, b)
  const cut = (ta: number, tb: number) => {
    // The streak's middle decides its row.
    const tm = (ta + tb) / 2
    const i = indexAt(L, tm)
    const g = clamp((tm - L.t[i]!) / (L.t[i + 1]! - L.t[i]! || 1))
    mx = L.X[i]! + (L.X[i + 1]! - L.X[i]!) * g
    ms = L.S[i]! + (L.S[i + 1]! - L.S[i]!) * g
    const my = L.Y[i]! + (L.Y[i + 1]! - L.Y[i]!) * g
    const r = Math.round((my - rows.top) / rows.pitch)
    ry = rows.top + r * rows.pitch
    if (r < 0 || ry > field.height - 8) return
    const text = rows.text[r]
    const block = r < rows.count && mx > rows.left - 24 && mx < rows.right + 24
    // A row with text fades as its text lands, the rest of the text block a little later down the terminal, and everything outside the block early.
    const fading = text && mx > text[0] - 30 && mx < text[1] + 30
      ? smooth(text[2] - 0.03, Math.min(text[2] + 0.18, 0.97), u)
      : block ? smooth(0.4 + r * 0.005, 0.69 + r * 0.005, u) : smooth(comb.c0, comb.clear, u)
    const level = Math.round((1 - fading) * full)
    if (!level) return
    group = L.weight * 8 + level
    ink.lift()
    span(L, ta, tb, emit)
  }
  for (L of field.lines) windows(L, Math.min(u, comb.g1), comb, shift, cut)
  finish(ctx, field, comb.swell * smooth(0, 0.21, u))
}

/**
 * A leave at `u`. The current surges: lines break into streaks that stretch
 * and are carried off downstream with bright heads; or a ring leaves a point,
 * bowing the lines as it passes, and the current runs out behind it; or the
 * streaks stop and comb flat into terminal rows.
 */
export function drawLeave(ctx: Ctx, field: Field, leave: Leave, u: number) {
  ctx.save()
  begin(ctx, field)
  if (u < 1) {
    if (leave === 'surge') streaks(ctx, field, surge, u)
    else if ('ripple' in leave) rippled(ctx, field, leave.ripple, u)
    else combed(ctx, field, leave.comb, u)
  }
  ctx.restore()
}

/** Runs every motion and a bend once on `ctx`, a small scratch canvas, so the first real frame does not run cold code. */
export function rehearse(ctx: Ctx, field: Field, mask: CanvasImageSource) {
  drawEnter(ctx, field, 0.5)
  drawLeave(ctx, field, 'surge', 0.4)
  drawLeave(ctx, field, { ripple: [field.cx, field.cy] }, 0.4)
  drawLeave(ctx, field, { comb: { top: 0, pitch: 20, count: 8, left: 0, right: field.width, text: { 1: [0, field.width, 0.5] } } }, 0.4)
  const pointer = { x: field.cx, y: field.cy / 2, a: 1 }
  repaint(field, [{ ctx, x: 0, y: 0 }], ctx.canvas.width / tileSize, mask, pointer.x - bendReach, pointer.y - bendReach, pointer.x + bendReach, pointer.y + bendReach, pointer)
}
