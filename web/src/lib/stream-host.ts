// The drawing worker's side of the stream field: every field's tiles and motion
// canvas, handed over from the page, drawn here so the page's main thread does
// no field work on any frame. The page measures and passes the pointer on.

import { bendReach, drawEnter, drawLeave, maskScale, paintMask, place, rehearse, repaint, still, tileSize, type Bend, type Ctx, type Field, type Leave, type Tile } from '@/lib/stream-draw'
import { streamlines, type Streamline } from '@/lib/streamlines'

/** Where a field lies, in CSS pixels from its own top left, and how it is drawn. */
export interface FieldLayout {
  width: number
  height: number
  /** The box's centre and size. */
  cx: number
  cy: number
  box: { width: number; height: number }
  colours: string[]
  lift: number
  level: number
  /** Device pixels per CSS pixel, capped at 2. */
  density: number
  /** Tile columns; tiles run row by row. */
  cols: number
}

export type ToHost =
  | { type: 'add'; id: number; motion: OffscreenCanvas }
  | { type: 'tiles'; id: number; tiles: OffscreenCanvas[] }
  /** `count` tiles are in use; `enter` releases the current when the field first shows, over `ms`. */
  | { type: 'layout'; id: number; layout: FieldLayout; count: number; enter: boolean; ms: number }
  | { type: 'point'; id: number; x: number; y: number; on: boolean }
  | { type: 'leave'; id: number; leave: Leave; ms: number }
  | { type: 'remove'; id: number }

/** `start`: the enter's first frame is drawn. `rest`: the rest drawing is whole and showing. `swap`: a leave's first frame is drawn. `gone`: the leave is over. */
export type FromHost = { type: 'start' | 'rest' | 'swap' | 'gone'; id: number }

const frame = (fn: (now: number) => void): number =>
  typeof requestAnimationFrame === 'function' ? requestAnimationFrame(fn) : (setTimeout(() => fn(performance.now()), 16) as unknown as number)
const cancel = (handle: number) => (typeof cancelAnimationFrame === 'function' ? cancelAnimationFrame(handle) : clearTimeout(handle))

interface Host {
  motion: Ctx
  tiles: Tile[]
  mask: OffscreenCanvas
  maskCtx: Ctx
  layout: FieldLayout | null
  field: Field | null
  state: 'waiting' | 'entering' | 'resting' | 'leaving'
  painted: number
  clock: number
  // The bend eases toward the pointer (px, py) and its full depth (aim) or none; `drawn` is what a frame last painted.
  bent: Bend
  drawn: { on: boolean; x: number; y: number }
  px: number
  py: number
  aim: number
  tick: number
  last: number
}

/** The worker's message handler; `post` answers the page. */
export function serve(post: (message: FromHost) => void) {
  const hosts = new Map<number, Host>()
  let lines: Streamline[] | null = null
  let rehearsed = false
  // Every message waits, in order, until the lines are traced.
  const waiting: ToHost[] = []
  void streamlines().then((traced) => {
    lines = traced
    for (const message of waiting.splice(0)) handle(message)
  })

  /** Paints tiles of the rest drawing until `budget` ms have gone; true once every tile in use is painted. */
  const paint = (h: Host, budget: number) => {
    const start = performance.now()
    while (h.painted < h.tiles.length && performance.now() - start <= budget) {
      const { x, y } = h.tiles[h.painted++]!
      repaint(h.field!, h.tiles, h.layout!.density, h.mask, x, y, x + tileSize, y + tileSize, still)
    }
    return h.painted >= h.tiles.length
  }
  /** Calls `draw` once a frame over `ms`, with the share of it gone, ending on 1. */
  const run = (h: Host, ms: number, draw: (u: number) => void) => {
    let start = 0
    const step = (now: number) => {
      start ||= now
      const u = ms ? Math.min(1, (now - start) / ms) : 1
      h.clock = u < 1 ? frame(step) : 0
      draw(u)
    }
    h.clock = frame(step)
  }
  const rested = (h: Host, id: number) => {
    paint(h, Number.POSITIVE_INFINITY)
    h.state = 'resting'
    post({ type: 'rest', id })
    if (rehearsed || typeof OffscreenCanvas === 'undefined') return
    rehearsed = true
    // Every motion's code runs once, so the first real frame does not run cold.
    setTimeout(() => {
      const scratch = new OffscreenCanvas(8, 8).getContext('2d')
      if (scratch && h.field) rehearse(scratch, h.field, h.mask)
    })
  }

  const lay = (h: Host, id: number, message: Extract<ToHost, { type: 'layout' }>) => {
    const { layout } = message
    h.layout = layout
    // The page drops tiles from the end, as this does.
    h.tiles.length = Math.min(h.tiles.length, message.count)
    h.field = place(lines!, { width: layout.width, height: layout.height, cx: layout.cx, cy: layout.cy, box: layout.box, colours: layout.colours, lift: layout.lift, level: layout.level })
    const side = Math.round(tileSize * layout.density)
    h.tiles.forEach((tile, i) => {
      tile.x = (i % layout.cols) * tileSize
      tile.y = Math.floor(i / layout.cols) * tileSize
      const { canvas } = tile.ctx
      if (canvas.width !== side || canvas.height !== side) canvas.width = canvas.height = side
    })
    h.mask.width = Math.ceil(layout.width * maskScale)
    h.mask.height = Math.ceil(layout.height * maskScale)
    paintMask(h.maskCtx, h.field)
    h.motion.canvas.width = Math.round(layout.width * layout.density)
    h.motion.canvas.height = Math.round(layout.height * layout.density)
    cancel(h.tick)
    h.tick = h.bent.a = 0
    h.drawn.on = false
    h.painted = 0
    if (h.state === 'resting') paint(h, Number.POSITIVE_INFINITY)
    if (h.state !== 'waiting' || h.clock) return
    if (message.enter) {
      h.state = 'entering'
      // The rest drawing is painted a few tiles a frame under the enter, and takes over at its end.
      run(h, message.ms, (u) => {
        paint(h, 3)
        if (drawEnter(h.motion, h.field!, u) > 0) paint(h, Number.POSITIVE_INFINITY)
        if (u === 0) post({ type: 'start', id })
        if (u >= 1) rested(h, id)
      })
      return
    }
    const slice = () => {
      h.clock = paint(h, 4) ? 0 : frame(slice)
      if (!h.clock) rested(h, id)
    }
    h.clock = frame(slice)
  }

  const bendFrame = (h: Host, now: number) => {
    h.tick = 0
    if (h.state !== 'resting' || !h.field) return
    const { bent, drawn } = h
    // A frame's time can come before the pointer message that asked for it.
    const dt = Math.max(0, Math.min(50, now - h.last)) / 16.7
    h.last = now
    if (!bent.a && h.aim) {
      bent.x = h.px
      bent.y = h.py
    }
    const follow = 1 - 0.55 ** dt
    bent.x += (h.px - bent.x) * follow
    bent.y += (h.py - bent.y) * follow
    bent.a += (h.aim - bent.a) * (1 - (h.aim > bent.a ? 0.8 : 0.86) ** dt)
    if (Math.abs(h.px - bent.x) < 0.2 && Math.abs(h.py - bent.y) < 0.2) {
      bent.x = h.px
      bent.y = h.py
    }
    if (Math.abs(h.aim - bent.a) < 0.01) bent.a = h.aim
    const r = bendReach
    const lens = (x0: number, y0: number, x1: number, y1: number) => repaint(h.field!, h.tiles, h.layout!.density, h.mask, x0, y0, x1, y1, bent)
    // The area the bend left and the one it reaches, as one rectangle when they overlap.
    if (drawn.on && bent.a && Math.abs(drawn.x - bent.x) < 2 * r && Math.abs(drawn.y - bent.y) < 2 * r) {
      lens(Math.min(drawn.x, bent.x) - r, Math.min(drawn.y, bent.y) - r, Math.max(drawn.x, bent.x) + r, Math.max(drawn.y, bent.y) + r)
    } else {
      if (drawn.on) lens(drawn.x - r, drawn.y - r, drawn.x + r, drawn.y + r)
      if (bent.a) lens(bent.x - r, bent.y - r, bent.x + r, bent.y + r)
    }
    drawn.on = bent.a > 0
    drawn.x = bent.x
    drawn.y = bent.y
    if (bent.a !== h.aim || bent.x !== h.px || bent.y !== h.py) h.tick = frame((t) => bendFrame(h, t))
  }

  const leave = (h: Host, id: number, how: Leave, ms: number) => {
    if (h.state === 'leaving') return
    const shown = h.state === 'resting' || h.state === 'entering'
    h.state = 'leaving'
    cancel(h.clock)
    cancel(h.tick)
    h.clock = h.tick = 0
    if (!shown || !h.field) return post({ type: 'gone', id })
    // The first frame is on the motion canvas before the page shows it in place of the rest drawing.
    drawLeave(h.motion, h.field, how, 0)
    post({ type: 'swap', id })
    run(h, ms, (u) => {
      drawLeave(h.motion, h.field!, how, u)
      if (u >= 1) post({ type: 'gone', id })
    })
  }

  const handle = (message: ToHost) => {
    const { id } = message
    if (message.type === 'add') {
      const mask = new OffscreenCanvas(1, 1)
      hosts.set(id, {
        motion: message.motion.getContext('2d')!, tiles: [], mask, maskCtx: mask.getContext('2d')!, layout: null, field: null,
        state: 'waiting', painted: 0, clock: 0, bent: { x: 0, y: 0, a: 0 }, drawn: { on: false, x: 0, y: 0 }, px: 0, py: 0, aim: 0, tick: 0, last: 0,
      })
      return
    }
    const h = hosts.get(id)
    if (!h) return
    if (message.type === 'tiles') {
      for (const canvas of message.tiles) h.tiles.push({ ctx: canvas.getContext('2d')!, x: 0, y: 0 })
    } else if (message.type === 'layout') {
      lay(h, id, message)
    } else if (message.type === 'point') {
      const box = h.layout && { x0: h.layout.cx - h.layout.box.width / 2, x1: h.layout.cx + h.layout.box.width / 2, y0: h.layout.cy - h.layout.box.height / 2, y1: h.layout.cy + h.layout.box.height / 2 }
      h.px = message.x
      h.py = message.y
      h.aim = message.on && box && !(message.x >= box.x0 && message.x <= box.x1 && message.y >= box.y0 && message.y <= box.y1) ? 1 : 0
      if (h.tick || (!h.aim && !h.bent.a) || h.state !== 'resting') return
      h.last = performance.now()
      h.tick = frame((t) => bendFrame(h, t))
    } else if (message.type === 'leave') {
      leave(h, id, message.leave, message.ms)
    } else {
      cancel(h.clock)
      cancel(h.tick)
      hosts.delete(id)
    }
  }
  return (message: ToHost) => {
    if (lines) handle(message)
    else waiting.push(message)
  }
}
