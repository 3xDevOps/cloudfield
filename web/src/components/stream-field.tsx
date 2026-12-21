import { useEffect, useRef, type CSSProperties } from 'react'
import { prefersReducedMotion } from '@/lib/hooks'
import { play, time, type Motion } from '@/lib/motion'
import { boxWidth, reach, streamlines, type Streamline } from '@/lib/streamlines'

export type FieldStrength = 'full' | 'calm'

/** The current arrives from upstream and drains downstream; under reduced motion it only fades. */
const arrival: { frames: Keyframe[]; still: Keyframe[]; motion: Motion } = {
  frames: [{ opacity: 0, transform: 'translateY(-56px)' }, { opacity: 1, transform: 'none' }],
  still: [{ opacity: 0 }, { opacity: 1 }],
  motion: { duration: '--duration-field-arrive', easing: '--ease-glide' },
}
const drain: { frames: Keyframe[]; still: Keyframe[]; motion: Motion } = {
  frames: [{ opacity: 0, transform: 'translateY(28px)' }],
  still: [{ opacity: 0 }],
  motion: { duration: '--duration-360', easing: '--ease-standard' },
}

/** The splash's run, mauve at the top left through lavender, blue and sky to teal at the bottom right. */
const inks = ['--series-7', '--agent-pi', '--series-1', '--accent-mark', '--series-3']
/** Lines within this many pixels of the pointer bow away from it, by at most `bend`. */
const lens = 100
const bend = 6
/** Narrower than this share of the box the field is drawn for, every other line is left out, so the spacing holds. */
const thin = 0.75
const cell = 64

interface Piece {
  xy: Float32Array
  alpha: number
  box: [number, number, number, number]
}

interface Layer {
  pieces: Piece[]
  grid: Map<number, number[]>
  /** The pass that last took each piece, so a pointer move collects them without allocating. */
  seen: Uint32Array
}

interface Placed {
  width: number
  height: number
  cx: number
  cy: number
  scale: number
  layers: Layer[]
}

type Rect = [number, number, number, number]

/** The lines around a box centred at (`cx`, `cy`) and `scale` times as wide as the field is drawn for, in pixels from the field's corner, cut by phase and indexed by cell. */
function place(lines: Streamline[], width: number, height: number, cx: number, cy: number, scale: number): Placed {
  const narrow = scale < thin
  const layers: Layer[] = [0, 1, 2].map(() => ({ pieces: [], grid: new Map(), seen: new Uint32Array() }))
  for (const line of lines) {
    if (narrow && line.odd) continue
    const { points, phases } = line
    let start = 0
    for (let n = 1; n < phases.length; n++) {
      if (n < phases.length - 1 && phases[n] === phases[start]) continue
      const xy = new Float32Array((n - start + 1) * 2)
      let [x0, y0, x1, y1] = [Infinity, Infinity, -Infinity, -Infinity]
      for (let k = start; k <= n; k++) {
        const x = cx + points[k * 2]! * scale
        const y = cy + points[k * 2 + 1]!
        xy[(k - start) * 2] = x
        xy[(k - start) * 2 + 1] = y
        x0 = Math.min(x0, x)
        y0 = Math.min(y0, y)
        x1 = Math.max(x1, x)
        y1 = Math.max(y1, y)
      }
      if (x1 >= 0 && y1 >= 0 && x0 <= width && y0 <= height) {
        const layer = layers[phases[start]!]!
        const id = layer.pieces.push({ xy, alpha: line.alpha, box: [x0, y0, x1, y1] }) - 1
        for (let gy = Math.floor(y0 / cell); gy <= Math.floor(y1 / cell); gy++) {
          for (let gx = Math.floor(x0 / cell); gx <= Math.floor(x1 / cell); gx++) {
            const key = gy * 4096 + gx
            const list = layer.grid.get(key)
            if (list) list.push(id)
            else layer.grid.set(key, [id])
          }
        }
      }
      start = n
    }
  }
  for (const layer of layers) layer.seen = new Uint32Array(layer.pieces.length)
  return { width, height, cx, cy, scale, layers }
}

/** The pieces of `layer` that may cross `rect`. */
let pass = 0

function within(layer: Layer, [x, y, w, h]: Rect): Piece[] {
  const out: Piece[] = []
  pass++
  for (let gy = Math.floor(y / cell); gy <= Math.floor((y + h) / cell); gy++) {
    for (let gx = Math.floor(x / cell); gx <= Math.floor((x + w) / cell); gx++) {
      for (const id of layer.grid.get(gy * 4096 + gx) ?? []) {
        if (layer.seen[id] === pass) continue
        layer.seen[id] = pass
        out.push(layer.pieces[id]!)
      }
    }
  }
  return out
}

/** A move or a line to (x, y) pushed away from the pointer, most at its centre and not at all at the lens's edge. */
function bentTo(ctx: CanvasRenderingContext2D, move: boolean, x: number, y: number, px: number, py: number, depth: number) {
  const dx = x - px
  const dy = y - py
  const d = Math.hypot(dx, dy)
  const push = d >= lens || d === 0 ? 0 : (depth * (1 - d / lens) ** 2) / d
  if (move) ctx.moveTo(x + dx * push, y + dy * push)
  else ctx.lineTo(x + dx * push, y + dy * push)
}

function trace(ctx: CanvasRenderingContext2D, piece: Piece, pointer: [number, number, number] | null) {
  const { xy } = piece
  const near = pointer && piece.box[0] < pointer[0] + lens && piece.box[2] > pointer[0] - lens && piece.box[1] < pointer[1] + lens && piece.box[3] > pointer[1] - lens
  if (!near) {
    ctx.moveTo(xy[0]!, xy[1]!)
    for (let k = 2; k < xy.length; k += 2) ctx.lineTo(xy[k]!, xy[k + 1]!)
    return
  }
  const [px, py, depth] = pointer
  bentTo(ctx, true, xy[0]!, xy[1]!, px, py, depth)
  for (let k = 2; k < xy.length; k += 2) {
    const ax = xy[k - 2]!
    const ay = xy[k - 1]!
    const bx = xy[k]!
    const by = xy[k + 1]!
    // A long straight run bends in the middle, so it is cut into short steps.
    const steps = Math.max(1, Math.ceil(Math.hypot(bx - ax, by - ay) / 8))
    for (let s = 1; s <= steps; s++) bentTo(ctx, false, ax + ((bx - ax) * s) / steps, ay + ((by - ay) * s) / steps, px, py, depth)
  }
}

/** Repaints `rect` of one phase: its lines in the splash's colours, then the fade that keeps the field calm at the box and gone at its edge. */
function paint(canvas: HTMLCanvasElement, layer: Layer, placed: Placed, colours: string[], rect: Rect, pointer: [number, number, number] | null) {
  const ctx = canvas.getContext('2d')
  if (!ctx) return
  const dpr = canvas.width / placed.width
  const { cx, cy, scale } = placed
  ctx.save()
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
  ctx.beginPath()
  ctx.rect(...rect)
  ctx.clip()
  ctx.clearRect(...rect)
  const ink = ctx.createLinearGradient(cx - 700 * scale, cy - 460, cx + 700 * scale, cy + 460)
  colours.forEach((colour, n) => ink.addColorStop(n / (colours.length - 1), colour))
  ctx.strokeStyle = ink
  ctx.lineWidth = 1
  // Butt ends: a phase's piece meets the next one's without overlapping it, so the joins never brighten.
  ctx.lineCap = 'butt'
  ctx.lineJoin = 'round'
  const pieces = rect[2] >= placed.width && rect[3] >= placed.height ? layer.pieces : within(layer, rect)
  for (const alpha of [1, 0.72, 0.46]) {
    ctx.globalAlpha = alpha
    ctx.beginPath()
    for (const piece of pieces) if (piece.alpha === alpha) trace(ctx, piece, pointer)
    ctx.stroke()
  }
  // Dimmer where the lines crowd the box's ends, strongest a little way out, and nothing at the field's edge.
  ctx.globalAlpha = 1
  ctx.globalCompositeOperation = 'destination-in'
  ctx.setTransform(dpr * reach.x * scale, 0, 0, dpr * reach.y, dpr * cx, dpr * cy)
  const fade = ctx.createRadialGradient(0, 0, 0, 0, 0, 1)
  // Only the stops' alpha counts under destination-in.
  for (const [at, alpha] of [[0, 0.6], [0.3, 0.65], [0.45, 1], [0.8, 0.55], [1, 0]]) fade.addColorStop(at!, `rgb(0 0 0 / ${alpha})`)
  ctx.fillStyle = fade
  ctx.fillRect((rect[0] - cx) / (reach.x * scale), (rect[1] - cy) / reach.y, rect[2] / (reach.x * scale), rect[3] / reach.y)
  ctx.restore()
}

const union = (a: Rect | null, b: Rect | null): Rect | null => {
  if (!a || !b) return a ?? b
  const x = Math.min(a[0], b[0])
  const y = Math.min(a[1], b[1])
  return [x, y, Math.max(a[0] + a[2], b[0] + b[2]) - x, Math.max(a[1] + a[3], b[1] + b[3]) - y]
}
const lensRect = (pointer: [number, number, number] | null): Rect | null => {
  const r = lens + bend + 2
  return pointer && [pointer[0] - r, pointer[1] - r, r * 2, r * 2]
}

/**
 * Thin lines of a current that flow down the positioned parent and part
 * around `around` like water around a stone, with a soft light pooled under
 * it. Drawn behind everything else in the parent, which must isolate; it takes
 * no pointer events and never changes layout. The lines bow away from a mouse
 * pointer moving over the parent.
 */
export function StreamField({ around, strength, enter = false, draining = false, onGone }: {
  /** The element the current parts around: its centre is the field's, and its width sets the field's. */
  around: () => HTMLElement | null
  /** `full` where the field is the page's picture; `calm`, a little quieter, behind work. */
  strength: FieldStrength
  /** Arrive from upstream, then run a light down the lines a few times; otherwise show at rest. */
  enter?: boolean
  /** Carry the field off downstream, then call `onGone`. */
  draining?: boolean
  onGone?: () => void
}) {
  const root = useRef<HTMLDivElement>(null)
  const body = useRef<HTMLDivElement>(null)
  const canvases = useRef<(HTMLCanvasElement | null)[]>([])
  const latest = useRef({ around, onGone, enter })
  latest.current = { around, onGone, enter }
  const state = useRef({ painted: false, arriving: null as Animation | null, stop: () => {} })

  useEffect(() => {
    const node = root.current!
    const host = node.parentElement!
    let lines: Streamline[] | null = null
    let placed: Placed | null = null
    let colours: string[] = []
    let watched: HTMLElement | null = null
    let frame = 0
    let pointer: { x: number; y: number } | null = null
    let depth = 0
    let target = 0
    let drawn: [number, number, number] | null = null
    let tick = 0
    let last = 0
    let first = 0

    const repaint = (rect: Rect, lensAt: [number, number, number] | null) => {
      canvases.current.forEach((canvas, phase) => canvas && placed && paint(canvas, placed.layers[phase]!, placed, colours, rect, lensAt))
    }
    const reveal = () => {
      state.current.painted = true
      const el = body.current!
      el.dataset.ready = ''
      if (!latest.current.enter) return
      const still = prefersReducedMotion()
      state.current.arriving = play(el, still ? arrival.still : arrival.frames, still ? { duration: '--duration-200', easing: '--ease-enter' } : arrival.motion)
      el.dataset.chase = ''
    }
    // The first paint, while the field is hidden, takes a frame per phase, so no frame holds the whole field's work.
    const paintFirst = (phase: number) => {
      const canvas = canvases.current[phase]
      if (canvas && placed) paint(canvas, placed.layers[phase]!, placed, colours, [0, 0, placed.width, placed.height], null)
      if (phase < 2) first = requestAnimationFrame(() => paintFirst(phase + 1))
      else reveal()
    }
    const lay = () => {
      frame = 0
      const box = latest.current.around()
      if (box !== watched) {
        if (watched) observer.unobserve(watched)
        if (box) observer.observe(box)
        watched = box
      }
      const width = node.clientWidth
      const height = node.clientHeight
      const stone = box?.getBoundingClientRect()
      if (!lines || !stone?.width || !width || !height) return
      const own = node.getBoundingClientRect()
      const style = getComputedStyle(node)
      colours = inks.map((name) => style.getPropertyValue(name).trim())
      placed = place(lines, width, height, stone.left - own.left + stone.width / 2, stone.top - own.top + stone.height / 2, stone.width / boxWidth)
      const dpr = Math.min(2, window.devicePixelRatio || 1)
      for (const canvas of canvases.current) {
        if (!canvas) continue
        canvas.width = Math.round(width * dpr)
        canvas.height = Math.round(height * dpr)
      }
      node.style.setProperty('--field-x', `${placed.cx}px`)
      node.style.setProperty('--field-y', `${placed.cy}px`)
      node.style.setProperty('--field-w', `${stone.width}px`)
      drawn = null
      cancelAnimationFrame(first)
      if (state.current.painted) repaint([0, 0, width, height], null)
      else paintFirst(0)
    }
    const relayout = () => {
      if (!frame) frame = requestAnimationFrame(lay)
    }
    const observer = new ResizeObserver(relayout)
    observer.observe(node)
    // The theme swaps the tokens the lines are drawn in.
    const theme = new MutationObserver(relayout)
    theme.observe(document.documentElement, { attributeFilter: ['class'] })

    const bendFrame = (now: number) => {
      const step = (bend * (now - (last || now))) / (time('--duration-200') || 1)
      last = now
      depth = target > depth ? Math.min(target, depth + step) : Math.max(target, depth - step)
      tick = 0
      const canvas = canvases.current[0]
      if (!placed || !canvas) return
      const at = canvas.getBoundingClientRect()
      const next: [number, number, number] | null = pointer && depth > 0 ? [pointer.x - at.left, pointer.y - at.top, depth] : null
      const dirty = union(lensRect(drawn), lensRect(next))
      if (dirty) repaint(dirty, next)
      drawn = next
      if (depth !== target) tick = requestAnimationFrame(bendFrame)
      else last = 0
    }
    const bendTo = (value: number) => {
      target = value
      if (!tick) tick = requestAnimationFrame(bendFrame)
    }
    const move = (event: PointerEvent) => {
      if (event.pointerType !== 'mouse' || !state.current.painted || prefersReducedMotion()) return
      pointer = { x: event.clientX, y: event.clientY }
      bendTo(bend)
    }
    const leave = () => bendTo(0)
    host.addEventListener('pointermove', move, { passive: true })
    host.addEventListener('pointerleave', leave)

    let live = true
    void streamlines().then((traced) => {
      lines = traced
      if (live) relayout()
    })
    state.current.stop = () => {
      live = false
      host.removeEventListener('pointermove', move)
      host.removeEventListener('pointerleave', leave)
      cancelAnimationFrame(tick)
      cancelAnimationFrame(frame)
      cancelAnimationFrame(first)
      observer.disconnect()
      theme.disconnect()
    }
    return () => state.current.stop()
  }, [])

  useEffect(() => {
    if (!draining) return
    const { current } = state
    current.stop()
    const el = body.current
    if (!current.painted || !el) return latest.current.onGone?.()
    if (current.arriving?.playState === 'running') {
      current.arriving.commitStyles()
      current.arriving.cancel()
    }
    const still = prefersReducedMotion()
    const leaving = play(el, still ? drain.still : drain.frames, still ? { duration: '--duration-200', easing: '--ease-standard' } : drain.motion, { fill: 'forwards' })
    leaving.finished.then(() => latest.current.onGone?.(), () => {})
    return () => leaving.cancel()
  }, [draining])

  return (
    <div ref={root} aria-hidden data-slot="stream-field" data-strength={strength} className="stream-field">
      <div ref={body} className="stream-field-body">
        <div className="stream-field-light" />
        <div className="stream-field-lines">
          {[0, 1, 2].map((phase) => (
            <canvas
              key={phase}
              ref={(canvas) => {
                canvases.current[phase] = canvas
              }}
              style={{ '--phase': phase } as CSSProperties}
            />
          ))}
        </div>
      </div>
    </div>
  )
}
