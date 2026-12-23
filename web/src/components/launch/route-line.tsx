import { useEffect, useId, useLayoutEffect, useRef, type CSSProperties } from 'react'
import { inks } from '@/components/stream-field'
import { prefersReducedMotion } from '@/lib/hooks'
import { play } from '@/lib/motion'
import { bend } from '@/lib/stream-draw'

/** The station whose value changed last; each new `count` pops its stop again. */
export type RouteChange = { index: number; count: number }

/** A pointer at (`x`, `y`) in the drawing, pulling at share `a` of the bend's depth. */
type Bow = { x: number; y: number; a: number }

/** A cubic's handles, as a share of its radius, for a quarter circle. */
const quarter = 0.5523
/** Near the pointer the line runs through points this many px apart. */
const step = 4
const round = (n: number) => Math.round(n * 10) / 10
/** A gap between mouse moves, in ms, after which the drawing's place is read again: the options can move under a still pointer. */
const pause = 150

/** How far the pointer at `bow` is from the line through a `width` by `height` drawing, across the line. */
const reachOf = (width: number, height: number, bow: Bow) => (width > height ? bow.y - height / 2 : bow.x - width / 2)

/**
 * The line through the middle of a `width` by `height` drawing, along its longer side: across, from the leading edge
 * to a quarter turn up to the top at the trailing edge; stacked, straight down. A `bow` pulls it toward the pointer
 * by the stream field's own bend, which pushes its lines away. A bow and its flat twin (`a` 0) share every command,
 * so one can glide into the other.
 */
function routePath(width: number, height: number, bow?: Bow): string {
  const across = width > height
  const mid = (across ? height : width) / 2
  const end = across ? width - 0.5 - mid : height
  const along = bow ? (across ? bow.x : bow.y) : 0
  const reach = bow ? reachOf(width, height, bow) : 0
  const pull = (s: number) => {
    const r2 = (s - along) ** 2 + reach ** 2
    if (!bow || r2 >= bend.lens ** 2) return 0
    return ((bow.a * bend.depth * Math.sqrt(Math.E)) / bend.sigma) * reach * Math.exp(-r2 / (2 * bend.sigma ** 2)) * (1 - r2 / bend.lens ** 2) ** 2
  }
  const at = (s: number) => (across ? `${round(s)} ${round(mid + pull(s))}` : `${round(mid + pull(s))} ${round(s)}`)
  let path = `M${at(0)}`
  if (bow) for (let s = Math.max(step, Math.ceil((along - bend.lens) / step) * step); s < Math.min(end, along + bend.lens); s += step) path += `L${at(s)}`
  path += `L${at(end)}`
  return across ? `${path}C${round(end + quarter * mid)} ${round(mid)} ${round(end + mid)} ${round(quarter * mid)} ${round(end + mid)} 0` : path
}

const draw = (svg: SVGSVGElement, path: string) => {
  for (const line of svg.querySelectorAll('path')) line.setAttribute('d', path)
}

/**
 * New session's route: a line in the stream field's colours with a ring, a stop, at the start of each station. It is
 * the first child of a `route-stations` block (route-line.css), whose tracks it spans. Decoration only: it takes no
 * pointer events, listens only for the mouse moving over `over` and for scrolling while it bows, and runs a light once
 * when an ancestor gets `data-leaving`.
 */
export function RouteLine({ stops, changed, enter = false, over }: {
  stops: number
  changed?: RouteChange
  /** Drawn in from the start, each stop showing as the line reaches it: pass the page's own entrance. */
  enter?: boolean
  /** The stations block, read once on mount: the mouse moving over it bows the line toward the pointer. */
  over: () => HTMLElement | null
}) {
  const svg = useRef<SVGSVGElement>(null)
  const ink = useId()
  /** The drawing's place in the window, read again on the first bow after the mouse comes in or pauses, a resize or a scroll. */
  const place = useRef<DOMRect | null>(null)

  useLayoutEffect(() => {
    const node = svg.current!
    const observer = new ResizeObserver(([entry]) => {
      place.current = null
      draw(node, routePath(entry!.contentRect.width, entry!.contentRect.height))
    })
    observer.observe(node)
    return () => observer.disconnect()
  }, [])

  useEffect(() => {
    const node = svg.current!
    const host = over()
    if (!host) return
    let frame = 0
    let last = 0
    let pointer = { x: 0, y: 0 }
    let bowed: { box: DOMRect; bow: Bow } | null = null
    let settling: Animation[] = []
    const moved = () => {
      place.current = null
      window.removeEventListener('scroll', moved, { capture: true })
    }
    const bow = () => {
      frame = 0
      for (const glide of settling) glide.cancel()
      settling = []
      if (!place.current) {
        place.current = node.getBoundingClientRect()
        window.addEventListener('scroll', moved, { capture: true, passive: true })
      }
      const box = place.current
      const at = { x: pointer.x - box.left, y: pointer.y - box.top, a: 1 }
      const near = Math.abs(reachOf(box.width, box.height, at)) < bend.lens
      if (!near && !bowed) return
      bowed = near ? { box, bow: at } : null
      draw(node, routePath(box.width, box.height, bowed?.bow))
    }
    const move = (event: PointerEvent) => {
      if (event.pointerType !== 'mouse' || prefersReducedMotion()) return
      if (event.timeStamp - last > pause) moved()
      last = event.timeStamp
      pointer = { x: event.clientX, y: event.clientY }
      frame ||= requestAnimationFrame(bow)
    }
    const leave = () => {
      cancelAnimationFrame(frame)
      frame = 0
      moved()
      if (!bowed) return
      const { box, bow: at } = bowed
      bowed = null
      const from = `path("${routePath(box.width, box.height, at)}")`
      const to = `path("${routePath(box.width, box.height, { ...at, a: 0 })}")`
      draw(node, routePath(box.width, box.height))
      settling = [...node.querySelectorAll('path')].map((line) => play(line, [{ d: from }, { d: to }], { duration: '--duration-glide', easing: '--ease-glide' }))
    }
    host.addEventListener('pointermove', move, { passive: true })
    host.addEventListener('pointerleave', leave)
    return () => {
      host.removeEventListener('pointermove', move)
      host.removeEventListener('pointerleave', leave)
      moved()
      cancelAnimationFrame(frame)
      for (const glide of settling) glide.cancel()
    }
  }, [])

  return (
    <div aria-hidden className="route-line" data-enter={enter || undefined} style={{ '--route-stops': stops } as CSSProperties}>
      <div className="route-drawing">
        <svg ref={svg} fill="none" stroke={`url(#${ink})`} className="size-full">
          <defs>
            {/* Corner to corner in the drawing's own pixels, so the run follows its longer side either way. */}
            <linearGradient id={ink} gradientUnits="userSpaceOnUse" x2="100%" y2="100%">
              {inks.map((name, i) => <stop key={name} offset={i / (inks.length - 1)} style={{ stopColor: `var(${name})` }} />)}
            </linearGradient>
          </defs>
          <path className="route-trace" pathLength={1} />
          <path className="route-arrive" pathLength={1} />
          <path className="route-light" pathLength={1} />
        </svg>
      </div>
      {Array.from({ length: stops }, (_, i) => (
        <span key={i} className="route-stop" style={{ '--route-at': i / stops } as CSSProperties}>
          <span key={changed?.index === i ? changed.count : -1} data-changed={changed?.index === i || undefined} />
        </span>
      ))}
    </div>
  )
}
