import { useEffect, useRef } from 'react'
import { prefersReducedMotion } from '@/lib/hooks'
import { play, time, type DurationToken } from '@/lib/motion'
import { fadeMask, tileSize, type FieldRows, type Leave } from '@/lib/stream-draw'
import type { FromHost, ToHost } from '@/lib/stream-host'
import { boxWidth } from '@/lib/streamlines'

export type FieldStrength = 'full' | 'calm'
export type { FieldRows } from '@/lib/stream-draw'
/**
 * How the field leaves. `surge`: the current is carried off downstream.
 * `ripple`: a ring leaves the point it returns and the current runs out behind
 * it. `comb`: the lines lie flat on the terminal rows it returns. Each function
 * is called once, as the leave starts, with the field's own rectangle, and
 * answers in pixels from the field's top left.
 */
export type FieldLeave = 'surge' | { ripple: (own: DOMRect) => [x: number, y: number] } | { comb: (own: DOMRect) => FieldRows }

/** The splash's run, mauve at the top left through lavender, blue and sky to teal at the bottom right. */
export const inks = ['--series-7', '--agent-pi', '--series-1', '--accent-mark', '--series-3']
const lengths: Record<'ripple' | 'surge' | 'comb', DurationToken> = {
  ripple: '--duration-field-run-out',
  surge: '--duration-field-surge',
  comb: '--duration-field-comb',
}
/** A surge carries the whole field this far downstream as it goes. */
const carried = '0 140px'
/** The rest drawing fades in under the enter's last fifth, as its heads run out. */
const handOver = 0.8

/** How far the scrollers between `el` and `host` have scrolled, which moves `el` and never the field. */
function scrolled(el: HTMLElement, host: HTMLElement): number {
  let far = 0
  for (let at = el.parentElement; at && at !== host; at = at.parentElement) far += at.scrollTop
  return far
}

/** Whether this browser draws the field: it needs a worker that can draw on a handed-over canvas. */
export const fieldDraws = () => typeof Worker !== 'undefined' && 'transferControlToOffscreen' in HTMLCanvasElement.prototype

/** One drawing worker serves every field on the page, and stops when the last one goes. */
let worker: Worker | null = null
let nextID = 0
const answers = new Map<number, (message: FromHost) => void>()

function connect(id: number, answer: (message: FromHost) => void): Worker {
  if (!worker) {
    worker = new Worker(new URL('../lib/stream-worker.ts', import.meta.url), { type: 'module' })
    worker.onmessage = (event: MessageEvent<FromHost>) => answers.get(event.data.id)?.(event.data)
  }
  answers.set(id, answer)
  return worker
}

function disconnect(id: number) {
  answers.delete(id)
  if (answers.size) return
  worker?.terminate()
  worker = null
}

/**
 * Thin lines of a current that flow down the positioned parent and part
 * around `around` like water around a stone, with a soft light pooled under
 * it. Drawn behind everything else in the parent, which must isolate; it takes
 * no pointer events and never changes layout. The lines bow away from a mouse
 * pointer moving over the parent. A worker draws every frame; the page only
 * measures on a layout or theme change and passes the pointer on.
 */
export function StreamField({ around, strength, enter = false, leave, onGone }: {
  /** The element the current parts around: its centre is the field's, and its width sets the field's. */
  around: () => HTMLElement | null
  /** `full` where the field is the page's picture; `calm`, a little quieter, behind work. */
  strength: FieldStrength
  /** Released from upstream when it first shows, each line drawn behind a bright head; otherwise it shows at rest. */
  enter?: boolean
  /** Leave this way, then call `onGone`. */
  leave?: FieldLeave
  onGone?: () => void
}) {
  const root = useRef<HTMLDivElement>(null)
  const light = useRef<HTMLDivElement>(null)
  const restLayer = useRef<HTMLDivElement>(null)
  const latest = useRef({ around, onGone, enter })
  latest.current = { around, onGone, enter }
  const leaving = useRef<(how: FieldLeave) => void>(() => {})

  useEffect(() => {
    const node = root.current!
    const host = node.parentElement!
    const layer = restLayer.current!
    const glow = light.current!
    // Made here, not rendered: a canvas is handed to the worker once, and a remount needs a fresh one.
    const moving = document.createElement('canvas')
    moving.className = 'stream-field-motion'
    const gone = () => latest.current.onGone?.()
    // An old browser, or tests, leave the field unseen.
    if (!fieldDraws()) {
      leaving.current = gone
      return
    }
    node.append(moving)
    const id = ++nextID
    const tiles: HTMLCanvasElement[] = []
    let key = ''
    let watched: HTMLElement | null = null
    let shown = false
    let left = false
    let layoutFrame = 0
    let own = node.getBoundingClientRect()
    let fades: Animation[] = []

    const show = (which: 'rest' | 'motion') => {
      for (const fade of fades) fade.cancel()
      fades = []
      layer.style.visibility = which === 'rest' ? '' : 'hidden'
      moving.style.visibility = which === 'motion' ? 'visible' : ''
    }
    const answer = (message: FromHost) => {
      if (message.type === 'start') {
        node.dataset.ready = ''
        shown = true
        layer.style.visibility = moving.style.visibility = 'visible'
        // The compositor plays the hand-over; the page does nothing on the enter's frames.
        const motion = { duration: '--duration-field-enter', easing: '--ease-linear' } as const
        fades = [play(layer, [{ opacity: 0 }, { opacity: 0, offset: handOver }], motion, { fill: 'forwards' }), play(moving, [{ opacity: 1, offset: handOver }, { opacity: 0 }], motion, { fill: 'forwards' })]
        play(glow, [{ opacity: 0, transform: 'scale(0.9)', offset: 0 }], { duration: '--duration-field-enter', easing: '--ease-enter' })
      } else if (message.type === 'rest') {
        const fresh = !shown
        node.dataset.ready = ''
        shown = true
        show('rest')
        if (fresh) play(node, [{ opacity: 0 }, { opacity: 1 }], { duration: '--duration-200', easing: '--ease-enter' })
      } else if (message.type === 'swap') show('motion')
      else gone()
    }
    const drawer = connect(id, answer)
    const post = (message: ToHost, transfer: Transferable[] = []) => drawer.postMessage(message, transfer)
    const handed = moving.transferControlToOffscreen()
    post({ type: 'add', id, motion: handed }, [handed])

    const lay = () => {
      layoutFrame = 0
      const box = latest.current.around()
      if (box !== watched) {
        if (watched) observer.unobserve(watched)
        if (box) observer.observe(box)
        watched = box
      }
      // Every rectangle and style is read before anything is written, so the page lays out once.
      const width = node.clientWidth
      const height = node.clientHeight
      const stone = box?.getBoundingClientRect()
      if (!stone?.width || !width || !height) return
      own = node.getBoundingClientRect()
      const style = getComputedStyle(node)
      const colours = inks.map((name) => style.getPropertyValue(name).trim())
      const level = Number.parseFloat(style.getPropertyValue('--field-level')) * Number.parseFloat(style.getPropertyValue('--field-strength'))
      const dark = document.documentElement.classList.contains('dark')
      const cx = stone.left - own.left + stone.width / 2
      const cy = stone.top - own.top + scrolled(box!, host) + stone.height / 2
      const density = Math.min(2, window.devicePixelRatio || 1)
      const next = [width, height, cx, cy, stone.width, stone.height, density, level, ...colours].join()
      if (next === key) return
      key = next
      const cols = Math.ceil(width / tileSize)
      const count = cols * Math.ceil(height / tileSize)
      while (tiles.length > count) tiles.pop()!.remove()
      const added: OffscreenCanvas[] = []
      while (tiles.length < count) {
        const canvas = document.createElement('canvas')
        canvas.style.width = canvas.style.height = `${tileSize}px`
        layer.append(canvas)
        tiles.push(canvas)
        added.push(canvas.transferControlToOffscreen())
      }
      tiles.forEach((canvas, i) => (canvas.style.translate = `${(i % cols) * tileSize}px ${Math.floor(i / cols) * tileSize}px`))
      if (added.length) post({ type: 'tiles', id, tiles: added }, added)
      moving.style.maskImage = fadeMask({ cx, cy, scale: stone.width / boxWidth })
      node.style.setProperty('--field-x', `${cx}px`)
      node.style.setProperty('--field-y', `${cy}px`)
      node.style.setProperty('--field-w', `${stone.width}px`)
      post({
        type: 'layout', id, count, enter: latest.current.enter && !prefersReducedMotion(), ms: time('--duration-field-enter'),
        layout: { width, height, cx, cy, box: { width: stone.width, height: stone.height }, colours, lift: dark ? 0.35 : 0, level, density, cols },
      })
    }
    const relayout = () => {
      layoutFrame ||= requestAnimationFrame(lay)
    }
    const observer = new ResizeObserver(relayout)
    observer.observe(node)
    // The theme swaps the tokens the lines are drawn in.
    const theme = new MutationObserver(relayout)
    theme.observe(document.documentElement, { attributeFilter: ['class'] })

    // The field's place is read when the pointer comes in and on every layout, not on each move.
    const arrive = () => {
      own = node.getBoundingClientRect()
    }
    const point = (event: PointerEvent, on: boolean) => post({ type: 'point', id, x: event.clientX - own.left, y: event.clientY - own.top, on })
    const move = (event: PointerEvent) => {
      if (event.pointerType === 'mouse' && shown && !prefersReducedMotion()) point(event, true)
    }
    const out = (event: PointerEvent) => point(event, false)
    host.addEventListener('pointerenter', arrive)
    host.addEventListener('pointermove', move, { passive: true })
    host.addEventListener('pointerleave', out)

    const detach = () => {
      host.removeEventListener('pointerenter', arrive)
      host.removeEventListener('pointermove', move)
      host.removeEventListener('pointerleave', out)
      cancelAnimationFrame(layoutFrame)
      observer.disconnect()
      theme.disconnect()
    }
    leaving.current = (how) => {
      if (left) return
      left = true
      // The rectangles a leave needs are read before anything is written.
      const rect = node.getBoundingClientRect()
      const drawing: Leave = how === 'surge' ? how : 'ripple' in how ? { ripple: how.ripple(rect) } : { comb: how.comb(rect) }
      detach()
      if (!shown) return gone()
      if (prefersReducedMotion()) {
        play(node, [{ opacity: 0 }], { duration: '--duration-200', easing: '--ease-standard' }, { fill: 'forwards' }).finished.then(gone, () => {})
        return
      }
      const length = lengths[how === 'surge' ? how : 'ripple' in how ? 'ripple' : 'comb']
      play(glow, [{ opacity: 0 }], { duration: '--duration-360', easing: '--ease-standard' }, { fill: 'forwards' })
      if (how === 'surge') play(node, [{ translate: '0 0' }, { translate: carried }], { duration: length, easing: '--ease-in-out' }, { fill: 'forwards' })
      post({ type: 'leave', id, leave: drawing, ms: time(length) })
    }
    return () => {
      detach()
      post({ type: 'remove', id })
      disconnect(id)
      moving.remove()
      for (const canvas of tiles) canvas.remove()
    }
  }, [])

  useEffect(() => {
    if (leave) leaving.current(leave)
  }, [leave])

  return (
    <div ref={root} aria-hidden data-slot="stream-field" data-strength={strength} className="stream-field">
      <div ref={light} className="stream-field-light" />
      <div ref={restLayer} className="stream-field-rest" />
    </div>
  )
}
