import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type KeyboardEvent as ReactKeyboardEvent, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import { createPortal, flushSync } from 'react-dom'
import { AppWindow, ArrowDown, ArrowUp, ArrowUpRight, ChevronDown, Columns2, GripVertical, Maximize2, MessageSquare, Minimize2, Move, Rows2, X, type LucideIcon } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Kbd } from '@/components/ui/kbd'
import { Menu, MenuContent, MenuItem, MenuLabel, MenuSeparator, MenuTrigger } from '@/components/ui/menu'
import {
  CHAT,
  even,
  fits,
  geometry,
  measure,
  open,
  place,
  reconcile,
  resize,
  seen,
  swap,
  without,
  zoneAt,
  type BenchLayout,
  type Divider,
  type Geo,
  type Rect,
  type Zone,
} from '@/components/workbench/layout'
import { useReducedMotion } from '@/lib/hooks'
import { keyboardBusy } from '@/lib/keys'
import { play } from '@/lib/motion'
import { cn } from '@/lib/utils'
import { HeadSlotProvider, useAttach, useHeadSlot } from '@/components/ui/head-tools'

export interface BenchPanel {
  id: string
  label: string
  Icon: LucideIcon
  minWidth: number
  /** Follows the chip's label, as Changes' file count does. */
  count?: number
  /** The card's accessible name, where it is not the label. */
  name?: string
  /** The card is a complementary landmark with this id. */
  aside?: string
  /** The panel's view can open in a tile of its own. */
  detach?: 'beside' | 'tab'
  /** Moves the panel's view into a window of its own. */
  popOut?: () => void
  /** The panel's view is in a window of its own: brings that up, or closes it and shows the view here again. */
  window?: { show: () => void; back: () => void }
  /** The panel's view is on screen in another tile, and the words that say where. */
  arrow?: { tile: string; where: string }
  /** The panel's view is the one this tile shows in its chat card: its chip stays pressed and does nothing. */
  own?: boolean
  /** The shortcut that opens and closes it, for its chip's tooltip. */
  keys?: string
  /** Its tool's toolbar fills the header, in place of the name. */
  tools?: boolean
}

export interface BenchConfig {
  /** Every panel the session offers, in the panel bar's order. */
  panels: BenchPanel[]
  /** The ids of the open ones. */
  open: string[]
  /** Kept mounted while closed, invisible, so what they hold survives. */
  kept: string[]
  stored: BenchLayout
  onStore: (layout: BenchLayout) => void
  onOpen: (id: string) => void
  onClose: (id: string) => void
  /** Leaves exactly `ids` open, for a layout from the Layout menu. */
  onApply: (ids: string[]) => void
  onDetach: (id: string, card: Element) => void
  /** A panel dragged onto another tile: the tile drag takes it from there. */
  onHandoff: (id: string, from: DOMRect, x: number, y: number) => void
  /** The frame is the focused tile's, so Escape is for it. */
  focused: boolean
}

type Size = { w: number; h: number }
/** How near the workbench's right or bottom edge a dragged panel leaves it to split the tile there. */
const EDGE = 24
type Drop = { target: string; zone: Zone; ok: boolean }
export type Bench = ReturnType<typeof useWorkbench>

const fullSize = (rect: Rect | undefined) => (rect ? { '--bw': `${Math.round(rect.w)}px`, '--bh': `${Math.round(rect.h)}px` } : {})
const vars = (rect: Rect | undefined, final = rect) =>
  ({ ...(rect && { '--x': `${Math.round(rect.x)}px`, '--y': `${Math.round(rect.y)}px`, '--w': `${Math.round(rect.w)}px`, '--h': `${Math.round(rect.h)}px` }), ...fullSize(final) }) as CSSProperties
const zoneWord = (zone: Zone) => (zone === 'top' ? 'above' : zone === 'bottom' ? 'below' : 'beside')

/** An expanded panel fills the area; the chat peeks over it from the left. */
function arrange(geo: Geo, expanded: string | null, peek: boolean, size: Size): Record<string, Rect> {
  if (!expanded) return geo.rects
  const full = { x: 0, y: 0, w: size.w, h: size.h }
  return { ...geo.rects, [expanded]: full, ...(peek && { [CHAT]: { ...full, w: Math.min(440, Math.round(size.w * 0.42)) } }) }
}

/** The workbench's state: what is open where, what is expanded, and every gesture that changes them. */
export function useWorkbench(config: BenchConfig) {
  const { panels, stored, onStore, onOpen, onClose, onApply, focused } = config
  const reduce = useReducedMotion()
  const mins = Object.fromEntries(panels.map((panel) => [panel.id, panel.minWidth]))
  const named = (id: string) => (id === CHAT ? 'the chat' : (panels.find((panel) => panel.id === id)?.label ?? id))
  const order = panels.map((panel) => panel.id).filter((id) => config.open.includes(id))
  const [size, setSize] = useState<Size | null>(null)
  const [expanded, setExpanded] = useState<string | null>(null)
  const [peek, setPeek] = useState(false)
  const [recent, setRecent] = useState<string[]>([])
  const [glide, setGlide] = useState(0)
  const [drag, setDrag] = useState<{ id: string; adding: boolean } | null>(null)
  const [drop, setDrop] = useState<Drop | null>(null)
  const [flash, setFlash] = useState<string | null>(null)
  const [said, setSaid] = useState('')
  const area = useRef<HTMLDivElement | null>(null)
  const ghost = useRef<HTMLDivElement | null>(null)
  const nodes = useRef(new Map<string, HTMLElement>())
  const refs = useRef(new Map<string, (node: HTMLElement | null) => void>())
  const point = useRef([0, 0])
  const dragged = useRef(false)

  const big = expanded && order.includes(expanded) ? expanded : null
  const layout = reconcile(stored, order, size?.w ?? 1200, mins)
  // Unmeasured, as before the first layout, the cards stack in place until the area has a size.
  const geo = size?.w ? geometry(layout, size.w, size.h, mins, recent) : null
  const rects = geo && size ? arrange(geo, big, peek, size) : {}
  const live = useRef({ layout, big, peek, recent, size, mins })
  live.current = { layout, big, peek, recent, size, mins }

  const reg = (key: string) => {
    let ref = refs.current.get(key)
    if (!ref) {
      ref = (node) => (node ? nodes.current.set(key, node) : nodes.current.delete(key))
      refs.current.set(key, ref)
    }
    return ref
  }
  /** Writes every card's and handle's place straight to its style: no render. */
  const paint = (next: BenchLayout) => {
    const { size: at, big: wide, peek: open, recent: order, mins: least } = live.current
    if (!at) return
    const g = geometry(next, at.w, at.h, least, order)
    const placed = arrange(g, wide, open, at)
    const lines = Object.fromEntries(g.dividers.map((divider) => [`d:${divider.key}`, divider.rect]))
    for (const [key, node] of nodes.current) {
      const rect = placed[key] ?? lines[key]
      if (rect) for (const [name, value] of Object.entries(vars(rect))) node.style.setProperty(name, value)
    }
  }

  useLayoutEffect(() => {
    const node = area.current
    if (!node) return
    const read = (rect: { width: number; height: number }) => ({ w: Math.floor(rect.width), h: Math.floor(rect.height) })
    setSize(read(node.getBoundingClientRect()))
    let timer = 0
    const watch = new ResizeObserver(([entry]) => {
      const next = read(entry.contentRect)
      live.current.size = next
      paint(live.current.layout)
      clearTimeout(timer)
      timer = window.setTimeout(() => setSize(next), 120)
    })
    watch.observe(node)
    return () => {
      watch.disconnect()
      clearTimeout(timer)
    }
  }, [])
  useEffect(() => {
    if (!glide) return
    const timer = setTimeout(() => setGlide(0), 380)
    return () => clearTimeout(timer)
  }, [glide])
  useEffect(() => {
    if (!flash) return
    const timer = setTimeout(() => setFlash(null), 900)
    return () => clearTimeout(timer)
  }, [flash])
  useEffect(() => {
    if (!focused || (!big && !peek)) return
    const key = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented || keyboardBusy(event)) return
      // Handled here, so the same Escape does not also leave the session.
      event.preventDefault()
      if (peek) keep(big!, 'chat', () => setPeek(false))
      else keep(big!, 'expand', restore)
    }
    document.addEventListener('keydown', key)
    return () => document.removeEventListener('keydown', key)
  })

  const changed = (words: string) => {
    setGlide((n) => n + 1)
    setSaid(words)
  }
  const commit = (next: BenchLayout, words: string) => {
    onStore(next)
    changed(words)
  }
  const bump = (id: string) => setRecent((list) => [id, ...list.filter((item) => item !== id)])
  /** Runs `act` at once; a keyboard it left on the page, or in what turned inert, goes to `target` in `id`'s head. */
  const keep = (id: string, target: 'back' | 'chat' | 'expand', act: () => void) => {
    flushSync(act)
    const at = document.activeElement
    if (!at || at === document.body || at.closest('[inert]')) nodes.current.get(id)?.querySelector<HTMLElement>(`[data-bench-head] [data-bench="${target}"]`)?.focus()
  }
  /** A card's head fades where it stood while the rest glide into its room; its body has already gone with the panel. */
  const fadeOut = (id: string) => {
    const node = nodes.current.get(id)
    if (reduce || !node?.parentElement) return
    const shell = node.cloneNode(false) as HTMLElement
    const card = node.firstElementChild?.cloneNode(false) as HTMLElement | undefined
    const head = node.querySelector('[data-bench-head]')?.cloneNode(true)
    if (!card || !head) return
    card.removeAttribute('id')
    card.removeAttribute('aria-label')
    card.append(head)
    shell.append(card)
    shell.inert = true
    shell.ariaHidden = 'true'
    node.parentElement.append(shell)
    play(shell, [{ opacity: 1 }, { opacity: 0 }], { duration: '--duration-200', easing: '--ease-hover' }).finished.finally(() => shell.remove())
  }
  const restore = () => {
    setExpanded(null)
    setPeek(false)
    changed('Layout restored')
  }
  const expand = (id: string) => {
    setExpanded(id)
    setPeek(false)
    bump(id)
    changed(`${named(id)} expanded`)
  }
  const add = (id: string) => {
    commit(open(layout, id, size?.w ?? 1200, mins), `${named(id)} opened`)
    onOpen(id)
    bump(id)
  }
  const close = (id: string) => {
    fadeOut(id)
    commit(without(layout, id), `${named(id)} closed`)
    onClose(id)
    if (big === id) {
      setExpanded(null)
      setPeek(false)
    }
  }
  const toggle = (id: string) => {
    if (dragged.current) return
    const elsewhere = panels.find((panel) => panel.id === id)?.window
    if (elsewhere) return elsewhere.show()
    if (!big) return order.includes(id) ? close(id) : add(id)
    if (big === id) return restore()
    if (!order.includes(id)) add(id)
    expand(id)
  }
  /** What content calls to bring a panel up: it opens, or rings for a moment where it already is; full size while another is. */
  const show = (id: string, opener = () => onOpen(id)) => {
    bump(id)
    if (!order.includes(id)) {
      commit(open(layout, id, size?.w ?? 1200, mins), `${named(id)} opened`)
      opener()
    } else if (!big || big === id) return setFlash(id)
    if (big) expand(id)
  }
  const apply = (next: BenchLayout, ids: string[], name: string) => {
    onApply(ids)
    commit(next, `${name} layout`)
    setExpanded(null)
    setPeek(false)
  }

  const startResize = (divider: Divider) => (event: ReactPointerEvent<HTMLElement>) => {
    if (event.button !== 0 || !geo || !size) return
    event.preventDefault()
    const handle = event.currentTarget
    const root = area.current!
    const axis = divider.kind === 'row' ? 'clientY' : 'clientX'
    const from = event[axis]
    const start = layout
    let next = layout
    const stop = new AbortController()
    const end = (keep: boolean) => {
      stop.abort()
      delete root.dataset.live
      delete handle.dataset.active
      if (keep) onStore(next)
      else paint(start)
    }
    handle.dataset.active = ''
    root.dataset.live = divider.kind === 'row' ? 'y' : 'x'
    const on = { signal: stop.signal }
    window.addEventListener('pointermove', (move) => paint((next = resize(start, geo, divider, move[axis] - from, size.w, mins))), on)
    window.addEventListener('pointerup', () => end(true), on)
    window.addEventListener('pointercancel', () => end(false), on)
    window.addEventListener('keydown', (key) => key.key === 'Escape' && (key.stopPropagation(), end(false)), { ...on, capture: true })
  }
  const nudge = (divider: Divider) => (event: ReactKeyboardEvent) => {
    const step = (divider.kind === 'row' ? ['ArrowUp', 'ArrowDown'] : ['ArrowLeft', 'ArrowRight']).indexOf(event.key)
    const delta = event.key === 'Home' ? -Infinity : event.key === 'End' ? Infinity : step < 0 ? 0 : (step ? 1 : -1) * (event.shiftKey ? 64 : 16)
    if (!delta || !geo || !size) return
    event.preventDefault()
    onStore(resize(layout, geo, divider, delta, size.w, mins))
  }
  const evenOut = (divider: Divider) => geo && commit(even(layout, geo, divider), 'Split evenly')

  const shown = geo ? geo.cols.flat() : []
  const hit = (id: string, adding: boolean, cx: number, cy: number): Drop | null => {
    if (!geo || !size) return null
    const box = area.current!.getBoundingClientRect()
    const x = cx - box.left
    const y = cy - box.top
    const inside = (rect: Rect) => x >= rect.x && x <= rect.x + rect.w && y >= rect.y && y <= rect.y + rect.h
    const others = shown.filter((item) => item !== id)
    if (!others.length) return adding && !order.includes(id) && inside(geo.rects[CHAT]) ? { target: CHAT, zone: 'right', ok: true } : null
    const target = others.find((item) => inside(geo.rects[item]))
    if (!target) return null
    const zone = zoneAt(geo.rects[target], x, y)
    return { target, zone, ok: zone === 'top' || zone === 'bottom' || fits(place(seen(layout, geo), id, target, zone), size.w, mins) }
  }
  const follow = () => {
    const chip = ghost.current
    if (!chip) return
    const [x, y] = point.current
    const wide = x + 14 + chip.offsetWidth > innerWidth - 8
    chip.style.setProperty('--gx', `${wide ? x - 14 - chip.offsetWidth : x + 14}px`)
    chip.style.setProperty('--gy', `${y + 12}px`)
  }
  useLayoutEffect(follow, [drag, drop])
  const startMove = (id: string, adding: boolean) => (event: ReactPointerEvent<HTMLElement>) => {
    if (event.button !== 0 || event.pointerType === 'touch' || big || !geo || (!adding && (event.target as Element).closest('button, a, input, [role=tab], [role=listbox]'))) return
    const [x0, y0] = [event.clientX, event.clientY]
    const pressed = event.currentTarget.getBoundingClientRect()
    const root = area.current!
    const own = root.closest('[data-tile]')
    const detach = panels.find((panel) => panel.id === id)?.detach
    const frame = root.closest('[data-run-frame]') ?? root
    /** Over the tile strip, at the workbench's right or bottom edge, or over another tile, the tile drag takes over. */
    const away = (x: number, y: number) => {
      const box = root.getBoundingClientRect()
      const over = x >= box.left && x <= box.right && y >= box.top && y <= box.bottom
      if (y < frame.getBoundingClientRect().top || (over && (x > box.right - EDGE || y > box.bottom - EDGE))) return true
      return [...document.querySelectorAll('[data-tile]')].some((tile) => {
        const at = tile.getBoundingClientRect()
        return tile !== own && x >= at.left && x < at.right && y >= at.top && y < at.bottom
      })
    }
    let on = false
    let found: Drop | null = null
    const stop = new AbortController()
    const end = (keep: boolean, quiet = false) => {
      stop.abort()
      if (!on) return
      delete root.dataset.live
      setDrag(null)
      setDrop(null)
      // A shaky click that ends on the chip it began on is still that click.
      const [x, y] = point.current
      const back = adding && x >= pressed.left && x <= pressed.right && y >= pressed.top && y <= pressed.bottom
      if (back) dragged.current = false
      else setTimeout(() => (dragged.current = false))
      if (quiet || back) return
      if (!keep || !found?.ok) return setSaid('Move cancelled')
      const from = order.includes(id) ? seen(layout, geo) : layout
      commit(place(from, id, found.target, found.zone), `${named(id)} placed ${zoneWord(found.zone)} ${named(found.target)}`)
      if (!order.includes(id)) onOpen(id)
      bump(id)
    }
    const signal = { signal: stop.signal }
    window.addEventListener('pointermove', (move) => {
      if (!on && Math.hypot(move.clientX - x0, move.clientY - y0) < 5) return
      point.current = [move.clientX, move.clientY]
      follow()
      if (!on) {
        on = true
        dragged.current = true
        root.dataset.live = 'move'
        setDrag({ id, adding })
      }
      if (detach && away(move.clientX, move.clientY)) {
        end(false, true)
        config.onHandoff(id, pressed, move.clientX, move.clientY)
        return
      }
      const next = hit(id, adding, move.clientX, move.clientY)
      if (JSON.stringify(next) !== JSON.stringify(found)) setDrop((found = next))
    }, signal)
    window.addEventListener('pointerup', () => end(true), signal)
    window.addEventListener('pointercancel', () => end(false), signal)
    window.addEventListener('keydown', (key) => key.key === 'Escape' && (key.stopPropagation(), end(false)), { ...signal, capture: true })
  }

  /** The size the layout was drawn for is the area's size now: a resize has been committed. */
  const current = () => {
    const node = area.current
    return Boolean(node && size && Math.floor(node.getBoundingClientRect().width) === size.w)
  }

  return {
    current, config, mins, named, order, layout, geo, rects, size, big, peek, setPeek, recent, bump, glide, drag, drop, flash, said,
    area, ghost, reg, nodes, reduce, toggle, show, close, expand, restore, keep, apply, commit, startResize, nudge, evenOut, startMove,
  }
}

const slot = 'absolute top-(--y) left-(--x) h-(--h) w-(--w) in-data-glide:transition-[left,top,width,height] in-data-glide:duration-glide in-data-glide:ease-glide motion-reduce:transition-none'
// The chat always spans the area's height. Held there by CSS rather than by the observer a frame later, a terminal in it
// fits its final size the first time, even as a banner above the area leaves.
const chatSlot = 'absolute inset-y-0 left-(--x) w-(--w) in-data-glide:transition-[left,width] in-data-glide:duration-glide in-data-glide:ease-glide motion-reduce:transition-none'
const lineX = 'left-[calc(var(--x)-2px)] w-[calc(var(--w)+4px)] cursor-col-resize before:inset-y-2.5 before:left-[calc(50%-1px)] before:w-0.5 after:h-5.5 after:w-1'
const lineY = 'top-[calc(var(--y)-2px)] h-[calc(var(--h)+4px)] cursor-row-resize before:inset-x-2.5 before:top-[calc(50%-1px)] before:h-0.5 after:h-1 after:w-5.5'
const zoneInset: Record<Zone, string> = { top: 'inset-1.5 bottom-1/2', bottom: 'inset-1.5 top-1/2', left: 'inset-1.5 right-1/2', right: 'inset-1.5 left-1/2' }

function MoveMenu({ bench, id }: { bench: Bench; id: string }) {
  const { geo, layout, size, mins, named, commit, config } = bench
  if (!geo || !size) return null
  const panel = config.panels.find((item) => item.id === id)!
  const view = seen(layout, geo)
  const at = view.columns.findIndex((column) => column.includes(id))
  if (at < 0) return null
  const column = view.columns[at]
  const row = column.indexOf(id)
  const next = column[row - 1] ?? column[row + 1]
  const beside = next ? place(view, id, next, 'right') : null
  const room = Boolean(beside && fits(beside, size.w, mins))
  const under = column.length === 1 ? (view.columns[at - 1] ?? view.columns[at + 1])?.at(-1) : undefined
  return (
    <Menu>
      <MenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" label={`Move ${panel.label}`} className="aria-expanded:bg-hover aria-expanded:text-text">
          <Move aria-hidden />
        </Button>
      </MenuTrigger>
      <MenuContent align="end">
        <MenuLabel>Move {panel.label}</MenuLabel>
        <MenuItem icon={<ArrowUp aria-hidden />} disabled={row === 0} onSelect={() => commit(swap(view, id, -1), `${panel.label} moved up`)}>Move up</MenuItem>
        <MenuItem icon={<ArrowDown aria-hidden />} disabled={row === column.length - 1} onSelect={() => commit(swap(view, id, 1), `${panel.label} moved down`)}>Move down</MenuItem>
        <MenuSeparator />
        <MenuItem
          icon={<Columns2 aria-hidden />}
          disabled={!room}
          description={next && !room ? 'No room' : undefined}
          onSelect={() => beside && commit(beside, `${panel.label} placed beside ${named(next)}`)}
        >
          {next ? `Put beside ${named(next)}` : 'Put beside'}
        </MenuItem>
        <MenuItem icon={<Rows2 aria-hidden />} disabled={!under} onSelect={() => under && commit(place(view, id, under, 'bottom'), `${panel.label} placed below ${named(under)}`)}>
          {under ? `Put below ${named(under)}` : 'Put below'}
        </MenuItem>
        {panel.detach && (
          <>
            <MenuSeparator />
            {panel.popOut && <MenuItem icon={<AppWindow aria-hidden />} onSelect={panel.popOut}>Open in its own window</MenuItem>}
            <MenuItem icon={<ArrowUpRight aria-hidden />} onSelect={() => config.onDetach(id, bench.nodes.current.get(id) ?? document.body)}>
              {panel.detach === 'beside' ? 'Open in its own tile' : 'Open in a new tab'}
            </MenuItem>
          </>
        )}
        <p className="px-2.25 pt-1.5 pb-1 text-ui-sm text-muted">Or drag the panel by its header.</p>
      </MenuContent>
    </Menu>
  )
}

function PanelHead({ bench, panel, folded, slot }: { bench: Bench; panel: BenchPanel; folded: boolean; slot: HTMLElement | null }) {
  const big = bench.big === panel.id
  const tools = useAttach(slot)
  return (
    <div
      data-bench-head=""
      onPointerDown={bench.startMove(panel.id, false)}
      onClick={folded ? () => bench.keep(panel.id, 'expand', () => bench.bump(panel.id)) : undefined}
      className={cn(
        'group/head relative flex h-(--panel-head-height) shrink-0 touch-none items-center gap-1.75 pr-1.25 pl-2.5 select-none',
        folded ? 'cursor-pointer hover:bg-hover' : 'border-b border-seam',
        !big && !folded && 'cursor-grab',
      )}
    >
      <span className="grid size-3.5 shrink-0 text-icon-faint *:col-start-1 *:row-start-1 *:size-3.5 *:transition-opacity *:motion-reduce:transition-none">
        <panel.Icon aria-hidden className={cn(!big && 'group-hover/head:opacity-0')} />
        <GripVertical aria-hidden className={cn('opacity-0', !big && 'group-hover/head:opacity-100')} />
      </span>
      {panel.tools && !folded ? <div ref={tools} className="contents" /> : <span className="min-w-0 flex-1 truncate text-ui font-medium">{panel.label}</span>}
      {folded ? (
        <Button variant="ghost" size="header" className="text-ui-sm font-normal" onClick={() => bench.keep(panel.id, 'expand', () => bench.bump(panel.id))}>
          Show
          <ChevronDown aria-hidden className="size-3" />
        </Button>
      ) : big ? (
        <>
          <Button variant="ghost" size="header" data-bench="chat" aria-pressed={bench.peek} onClick={() => bench.setPeek(!bench.peek)}>
            <MessageSquare aria-hidden />
            Chat
          </Button>
          <Button variant="secondary" size="header" data-bench="back" onClick={() => bench.keep(panel.id, 'expand', bench.restore)}>
            <Minimize2 aria-hidden />
            Back to layout
            <Kbd>Esc</Kbd>
          </Button>
        </>
      ) : (
        <>
          <Button variant="ghost" size="icon-sm" label={`Expand ${panel.label}`} data-bench="expand" onClick={() => bench.keep(panel.id, 'back', () => bench.expand(panel.id))}>
            <Maximize2 aria-hidden />
          </Button>
          {panel.popOut && (
            <Button variant="ghost" size="icon-sm" label={`Open ${panel.label} in its own window`} onClick={panel.popOut}>
              <AppWindow aria-hidden />
            </Button>
          )}
          <MoveMenu bench={bench} id={panel.id} />
        </>
      )}
      {!folded && (
        <Button
          variant="ghost"
          size="icon-sm"
          label={`Close ${panel.label}`}
          onClick={(event) => {
            // The button leaves with its panel; the keyboard goes to the panel's chip in the bar, which stays.
            event.currentTarget.closest('[data-run-frame]')?.querySelector<HTMLElement>(`[role=group][aria-label=Panels] [data-panel="${panel.id}"]`)?.focus()
            bench.close(panel.id)
          }}
        >
          <X aria-hidden />
        </Button>
      )}
    </div>
  )
}

/** A panel's header and body; a panel with `tools` lends its header to the toolbar its body draws. */
function PanelContent({ bench, panel, folded, children }: { bench: Bench; panel: BenchPanel; folded: boolean; children: ReactNode }) {
  const slot = useHeadSlot()
  const body = (
    <div data-bench-body="" hidden={folded} className="relative h-[calc(var(--bh,100%)-var(--panel-head-height))] w-[var(--bw,100%)] flex-none">
      {children}
    </div>
  )
  return (
    <>
      <PanelHead bench={bench} panel={panel} folded={folded} slot={panel.tools ? slot : null} />
      {panel.tools && slot ? <HeadSlotProvider value={{ node: slot, grab: bench.startMove(panel.id, false) }}>{body}</HeadSlotProvider> : body}
    </>
  )
}

/**
 * The chat card and the panel cards, the gaps between them that resize them, and a drag's targets. `bare`, on a phone, it
 * is the chat alone, edge to edge, in the same place in the tree, so nothing in it mounts again when the window crosses over.
 */
export function BenchArea({ bench, chat, body, bare = false }: { bench: Bench; chat: ReactNode; body: (id: string) => ReactNode; bare?: boolean }) {
  const { geo, rects, big, peek, drag, drop, flash, config, order, area, reg, glide, reduce, size, mins } = bench
  const before = useRef<string[]>([])
  const shown = geo ? geo.cols.flat() : []
  const entering = glide && !reduce ? shown.filter((id) => !before.current.includes(id)) : []
  const seed = (id: string): Rect => {
    const rect = rects[id]
    return geo!.cols.some((column) => column.length > 1 && column.includes(id)) ? { ...rect, y: rect.y + rect.h, h: 0 } : { ...rect, x: rect.x + rect.w, w: 0 }
  }
  useLayoutEffect(() => {
    before.current = shown
    for (const id of entering) {
      const node = bench.nodes.current.get(id)
      if (!node) continue
      node.getBoundingClientRect()
      for (const [name, value] of Object.entries(vars(rects[id]))) node.style.setProperty(name, value)
    }
  })
  const chatNode = useRef<HTMLElement | null>(null)
  useEffect(() => {
    if (peek && !reduce && chatNode.current) play(chatNode.current, [{ opacity: 0, translate: '-16px 0' }, { opacity: 1, translate: 'none' }], { duration: '--duration-250', easing: '--ease-enter' })
  }, [peek, reduce])
  const mounted = config.panels.filter((panel) => order.includes(panel.id) || config.kept.includes(panel.id))
  const dropWords = (target: Drop) => {
    if (!target.ok) return 'No room beside at this width'
    if (target.target === CHAT) return 'Open beside the chat'
    return `${drag && !order.includes(drag.id) ? 'Open' : 'Put'} ${zoneWord(target.zone)} ${bench.named(target.target)}`
  }
  const lifted = drag && config.panels.find((panel) => panel.id === drag.id)
  return (
    <div
      ref={area}
      data-bench-area=""
      data-glide={glide ? '' : undefined}
      className="relative min-h-0 min-w-0 flex-1 data-live:select-none data-live:after:fixed data-live:after:inset-0 data-live:after:z-50 data-live:after:cursor-grabbing data-[live=x]:after:cursor-col-resize data-[live=y]:after:cursor-row-resize"
    >
      <div
        ref={(node) => {
          chatNode.current = node
          reg(CHAT)(node)
        }}
        style={vars(rects[CHAT])}
        inert={Boolean(big) && !peek}
        className={cn(geo ? chatSlot : 'absolute inset-0', big && peek && 'z-30')}
      >
        <div data-slot="chat-card" className={cn('flex h-full flex-col overflow-hidden', !bare && 'rounded-panel bg-canvas shadow-panel forced-colors:outline-1 forced-colors:outline-solid', big && peek && 'shadow-dialog')}>{chat}</div>
        {big && peek && (
          <Button variant="ghost" size="icon-sm" label="Hide chat" hint="Hide chat / Esc" className="absolute top-1.5 right-1.5" onClick={() => bench.keep(big, 'chat', () => bench.setPeek(false))}>
            <X aria-hidden />
          </Button>
        )}
      </div>
      {mounted.map((panel) => {
        const id = panel.id
        const on = order.includes(id)
        const folded = on && Boolean(geo?.folded.has(id)) && big !== id
        const Card = panel.aside ? 'aside' : 'section'
        return (
          <div
            key={id}
            ref={reg(id)}
            style={on ? vars(entering.includes(id) ? seed(id) : rects[id], rects[id]) : undefined}
            data-lifted={drag?.id === id || undefined}
            className={cn(
              !on ? 'invisible absolute inset-0' : geo ? slot : 'absolute inset-0',
              big === id && 'z-10',
              'data-lifted:scale-lift data-lifted:opacity-muted data-lifted:transition-[opacity,scale] data-lifted:duration-200 data-lifted:ease-enter data-lifted:motion-reduce:transition-none',
            )}
          >
            <Card
              id={panel.aside}
              aria-label={panel.name ?? panel.label}
              inert={!on || (Boolean(big) && big !== id)}
              className={cn(
                'flex h-full flex-col overflow-hidden rounded-panel bg-canvas shadow-panel transition-shadow duration-300 ease-hover forced-colors:outline-1 forced-colors:outline-solid motion-reduce:transition-none',
                (big === id || geo?.overlay) && 'shadow-dialog',
                flash === id && 'ring-[1.5px] ring-accent',
              )}
            >
              <PanelContent bench={bench} panel={panel} folded={folded}>{body(id)}</PanelContent>
            </Card>
          </div>
        )
      })}
      {geo && big && peek && <div aria-hidden className="absolute inset-0 z-20 rounded-panel bg-scrim animate-scrim-in motion-reduce:animate-none" onClick={() => bench.setPeek(false)} />}
      {geo && size && !big && geo.dividers.map((divider) => {
        const [now, low, high] = measure(geo, divider, size.w, mins)
        return (
        <div
          key={divider.key}
          ref={reg(`d:${divider.key}`)}
          role="separator"
          tabIndex={0}
          aria-orientation={divider.kind === 'row' ? 'horizontal' : 'vertical'}
          aria-label={divider.kind === 'row' ? `Resize ${bench.named(divider.a)} and ${bench.named(divider.b)}` : divider.kind === 'side' ? 'Resize chat and panels' : 'Resize columns'}
          aria-valuenow={Math.round(now)}
          aria-valuemin={Math.round(low)}
          aria-valuemax={Math.round(high)}
          style={vars(divider.rect)}
          onPointerDown={bench.startResize(divider)}
          onDoubleClick={() => bench.evenOut(divider)}
          onKeyDown={bench.nudge(divider)}
          className={cn(
            'absolute top-(--y) left-(--x) h-(--h) w-(--w) touch-none outline-none in-data-glide:transition-[left,top,width,height] in-data-glide:duration-glide in-data-glide:ease-glide motion-reduce:transition-none',
            'before:absolute before:rounded-full before:bg-accent before:opacity-0 after:absolute after:top-1/2 after:left-1/2 after:-translate-1/2 after:rounded-full after:bg-text/(--tone-soft)',
            'before:transition-opacity after:transition-colors hover:before:opacity-100 hover:after:bg-accent focus-visible:before:opacity-100 focus-visible:after:bg-accent data-active:before:opacity-100 data-active:after:bg-accent motion-reduce:before:transition-none motion-reduce:after:transition-none',
            divider.kind === 'row' ? lineY : lineX,
          )}
        />
        )
      })}
      {geo && drag && (shown.some((id) => id !== drag.id) ? shown.filter((id) => id !== drag.id) : drag.adding ? [CHAT] : []).map((id) => (
        <div
          key={`t:${id}`}
          style={vars(geo.rects[id])}
          className={cn('pointer-events-none absolute top-(--y) left-(--x) z-30 h-(--h) w-(--w) animate-fade-in rounded-panel motion-reduce:animate-none', drop?.target !== id && 'outline-[1.5px] -outline-offset-5 outline-accent/45 outline-dashed')}
        >
          {drop?.target === id && (
            <div className={cn('absolute rounded-control ring-[1.5px] ring-inset transition-[inset] duration-hover ease-glide motion-reduce:transition-none', zoneInset[drop.zone], drop.ok ? 'bg-accent-soft ring-accent' : 'bg-hover ring-icon-faint')} />
          )}
        </div>
      ))}
      {lifted && createPortal(
        <div
          ref={bench.ghost}
          aria-hidden
          className="pointer-events-none fixed top-0 left-0 z-[51] flex h-7.5 max-w-[min(440px,calc(100vw-16px))] translate-x-[var(--gx,-400px)] translate-y-[var(--gy,-400px)] animate-overlay-in motion-reduce:animate-none items-center gap-1.75 rounded-control bg-raised pr-3 pl-2.5 text-ui font-medium whitespace-nowrap text-text shadow-overlay"
        >
          <lifted.Icon aria-hidden className="size-3.5 shrink-0" />
          {lifted.label}
          {drop && <span className={cn('ml-0.75 min-w-0 truncate border-l border-seam pl-2.5', drop.ok ? 'text-accent' : 'text-muted')}>{dropWords(drop)}</span>}
        </div>,
        document.body,
      )}
      <p role="status" aria-live="polite" className="sr-only">{bench.said}</p>
    </div>
  )
}
