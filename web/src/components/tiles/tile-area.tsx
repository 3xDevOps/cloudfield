import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { focusView } from '@/components/shell/center-view'
import { changeTiles, focusHeading, narrowBelow, takeDetachedFrom, TileAreaContext, tileNode, viewsElsewhere, type TileAreaValue } from '@/components/tiles/area'
import { TileDragLayer } from '@/components/tiles/drag'
import { fits, tileRects, type Rect } from '@/components/tiles/geometry'
import { Tile } from '@/components/tiles/tile'
import { Moved } from '@/components/ui/empty-state'
import { Splitter } from '@/components/ui/splitter'
import { useIsMobile } from '@/lib/breakpoints'
import { prefersReducedMotion, useElementSize } from '@/lib/hooks'
import { useKeybindings } from '@/lib/keybindings'
import { landingFade, play, playEntrance, time } from '@/lib/motion'
import { runLabel } from '@/lib/status'
import { redirectRoute } from '@/lib/url-state'
import type { FrameTile, RunFrame } from '@/routes/run'
import { RunSession } from '@/routes/run/session-host'
import { runViews, type RunView } from '@/routes/run/views'
import { useShallow } from 'zustand/react/shallow'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'
import {
  activeTab,
  closeTab,
  controlsTile,
  focusTile,
  maximizeTile,
  resolveView,
  routeTiles,
  setRatio,
  showsRoute,
  splitTile,
  tileList,
  tilesAfter,
  visibleTiles,
  type Tile as TileNode,
  type TileSide,
  type TileLayout,
  type TileTab,
} from '@/store/tiles'

const full: Rect = { left: 0, top: 0, width: 100, height: 100 }
const sides = ['left', 'top', 'width', 'height'] as const
const glides = new WeakMap<HTMLElement, Animation>()
const glideMotion = { duration: '--duration-glide', easing: '--ease-glide' } as const
const percent = (rect: Rect) => Object.fromEntries(sides.map((side) => [side, `${rect[side]}%`]))
/** A gliding tile draws its own edge: its moving side has no seam, and would cut the tile under it mid-word. */
const lifted = { zIndex: 1, boxShadow: '0 0 0 1px var(--control-border)' }

/**
 * Plays a tile from the rectangle it had, in percent of the area, to the one
 * it has now. Its body takes the final width at once and the tile clips it, so
 * nothing rewraps on the way, and so does a strip that grows, which then picks
 * its controls once; a tile that grows in, or a terminal or Browser on show,
 * takes the final height too, so a view is sized once, not on every frame. The
 * end keyframe is spelled out so that a glide cut short by the next one reads where the tile
 * is drawn, not a value already moving to the new rectangle.
 */
function glideTile(tile: HTMLElement, from: Rect, to: Rect, grows: boolean): Animation {
  const strip = tile.firstElementChild as HTMLElement
  const body = tile.lastElementChild as HTMLElement
  const running = glides.get(tile)
  const start = running ? Object.fromEntries(sides.map((side) => [side, getComputedStyle(tile)[side]])) : percent(from)
  running?.cancel()
  body.style.width = body.style.height = body.style.flex = ''
  const { width, height } = body.getBoundingClientRect()
  body.style.width = strip.style.minWidth = `${width}px`
  if (grows || [...body.querySelectorAll('.xterm, canvas')].some((surface) => !surface.closest('[inert]'))) {
    body.style.height = `${height}px`
    body.style.flex = 'none'
  }
  tile.style.overflow = 'clip'
  const animation = play(tile, [{ ...start, ...lifted }, { ...percent(to), ...lifted }], glideMotion)
  glides.set(tile, animation)
  // Held at its start for the frame that paints what the change mounted: the clock would count that work as time passed, and the glide would begin part of the way in.
  animation.pause()
  requestAnimationFrame(() => requestAnimationFrame(() => {
    if (glides.get(tile) === animation) animation.play()
  }))
  const settle = () => {
    if (glides.get(tile) !== animation) return
    glides.delete(tile)
    tile.style.overflow = strip.style.minWidth = body.style.width = body.style.height = body.style.flex = ''
  }
  animation.finished.then(settle, settle)
  return animation
}

/** What a glide follows: the tree and the maximized tile. A seam drag moves a ratio and changes no shape. */
const shapeOf = (layout: TileLayout) => JSON.stringify([layout.maximized && layout.focused, layout.root], (key, value: unknown) =>
  key === 'ratio' || key === 'tabs' || key === 'active' ? undefined : value,
)

function columnPlaces(): Map<string, number> {
  return new Map([...document.querySelectorAll<HTMLElement>('[data-tile]')].flatMap((tile) => {
    const column = tile.querySelector('[data-slot=panel-column]:not([inert])')
    return column ? [[tile.dataset.tile!, leftIn(column, tile)]] : []
  }))
}

const leftIn = (el: Element, tile: Element) => el.getBoundingClientRect().left - tile.getBoundingClientRect().left

/**
 * Glides a tile's panel column from where it sat in the tile, on the tile's
 * glide, so a column that docked beside the view and now lies over it, or the
 * reverse, travels instead of leaping. It takes its final width at once. Its
 * new place is known once the session frame has measured the tile's new
 * width, in a resize observer before the next paint; this observer is made
 * later, so it is notified after that one. `beside` starts the tile that grows
 * in from this tile's right edge at the column's right edge, so the two share
 * one moving edge and no canvas opens between them.
 */
function rideColumn(tile: HTMLElement, glide: Animation, from: number, beside: () => ((edge: number) => void) | undefined) {
  const watch = new ResizeObserver(() => {
    watch.disconnect()
    const column = tile.querySelector<HTMLElement>('[data-slot=panel-column]:not([inert])')
    if (!column || glides.get(tile) !== glide) return
    const shift = from - leftIn(column, tile)
    if (Math.abs(shift) < 1) return
    // The row's clip is for the column's slide-in; the gliding tile clips this.
    const row = column.parentElement!
    row.style.overflowX = 'visible'
    // `right`, not a translate: on the main thread, sampled in the same frames as the tile glides, which a compositor translate runs ahead of under load.
    const ride = play(column, [{ right: `${-shift}px` }, { right: '0px' }], glideMotion)
    ride.pause()
    beside()?.(column.getBoundingClientRect().right)
    // Started in the frame the glide's held start ends, so both run on one clock.
    requestAnimationFrame(() => {
      if (glides.get(tile) === glide) ride.play()
    })
    glide.finished.catch(() => ride.cancel())
    const settle = () => {
      row.style.overflowX = ''
    }
    ride.finished.then(settle, settle)
  })
  watch.observe(tile)
}

/** No tile is growing in. `onScreen` is the tabs whose view was on screen before one did, as a tab or as a panel. */
const settled = { tiles: [] as string[], onScreen: [] as string[] }

/** The tile of `before` that gave up its room for `to`, a tile that was not on screen. */
const hostOf = (before: Record<string, Rect>, to: Rect) => Object.keys(before).find((id) => {
  const rect = before[id]
  return rect.left <= to.left && rect.top <= to.top && rect.left + rect.width >= to.left + to.width && rect.top + rect.height >= to.top + to.height
})

/** Where a tile that was not on screen grows from: the far edge of the room `host` gave up for it. */
function grownFrom(host: Rect, to: Rect): Rect | undefined {
  if (to.left > host.left) return { ...to, left: to.left + to.width, width: 0 }
  if (to.top > host.top) return { ...to, top: to.top + to.height, height: 0 }
  if (to.width < host.width) return { ...to, width: 0 }
  if (to.height < host.height) return { ...to, height: 0 }
  return undefined
}

interface FrameProps {
  tab: TileTab
  view: RunView
  slot: HTMLElement | null
  /** The view was on screen before its tile grew in, and mounts there only because it moved. */
  moved: boolean
  tile: FrameTile
}

interface SessionProps {
  Frame: typeof RunFrame
  phone: boolean
  run: RunRecord
  route: Record<string, string>
  frames: FrameProps[]
}

const sameFrame = (before: FrameProps, now: FrameProps) =>
  before.tab === now.tab && before.view === now.view && before.slot === now.slot && before.moved === now.moved && JSON.stringify(before.tile) === JSON.stringify(now.tile)

/** One session view inside its tile. The focused tile's frame reads the route, and its tab's repo where the route names none; the others only their tab. */
const TileFrame = memo(function TileFrame({ Frame, phone, run, route, tab, view, slot, moved, tile }: Omit<SessionProps, 'frames'> & FrameProps & { slot: HTMLElement }) {
  const params = useMemo(
    () => ({ ...(tab.repo && { repo: tab.repo }), ...(tile.focused && route), runId: run.id, view }),
    [tile.focused, route, run.id, view, tab.repo],
  )
  // The frame mounts a render after the route changed, when focus has already fallen to `main` for want of a heading.
  useEffect(() => {
    if (tile.focused && document.activeElement?.id === 'main') focusView()
  }, [])
  return createPortal(<Moved value={moved}><Frame run={run} params={params} tile={phone ? undefined : tile} /></Moved>, slot, tab.id)
}, (before, now) => before.Frame === now.Frame && before.phone === now.phone && before.run === now.run && (!now.tile.focused || before.route === now.route) && sameFrame(before, now))

/**
 * A session and its frames. It renders again only when what its tiles show
 * changed, so an event from one session stops at the area for every other.
 */
const SessionFrames = memo(function SessionFrames({ Frame, phone, run, route, frames }: SessionProps) {
  return (
    <RunSession run={run} views={frames.flatMap((frame) => [frame.view, ...frame.tile.panels])}>
      {frames.map(({ slot, ...frame }) => slot && <TileFrame key={frame.tab.id} Frame={Frame} phone={phone} run={run} route={route} slot={slot} {...frame} />)}
    </RunSession>
  )
}, (before, now) =>
  before.Frame === now.Frame && before.phone === now.phone && before.run === now.run && (before.route === now.route || !now.frames.some((frame) => frame.tile.focused))
  && before.frames.length === now.frames.length && now.frames.every((frame, index) => sameFrame(before.frames[index], frame)))

/**
 * The session page: the tile layout, drawn flat so that a tile keeps
 * its place in the tree of elements, and with it its terminal and scroll
 * position, whatever splits and closes around it. A phone draws the tile that
 * shows the route's session alone and bare, from this same tree, so a window
 * resized across the phone width keeps its session and what was open in it.
 * `Frame` is the session frame, passed in because its module is the one that
 * renders this area.
 */
export function TileArea({ params, Frame }: { params: Record<string, string>; Frame: typeof RunFrame }) {
  const stored = useStore((s) => s.tiles)
  const tiles = tileList(stored.root)
  // Only the sessions the tabs name: an event from any other session renders nothing here.
  const runs = useStore(useShallow((s) => Object.fromEntries(tiles.flatMap((tile) => tile.tabs.map((tab) => [tab.runId, s.runs[tab.runId]])))))
  const memory = useStore((s) => s.runViewMemory)
  const identityKey = useStore((s) => s.identityKey)
  const epoch = useStore((s) => s.terminalCacheEpoch)
  const navigate = useStore((s) => s.navigate)
  const cap = useCapability()
  const phone = useIsMobile()
  const ctx = useMemo(() => ({ runs, cap, memory, phone }), [runs, cap, memory, phone])
  const [areaRef, area] = useElementSize<HTMLDivElement>()
  const [slots, setSlots] = useState<Record<string, HTMLElement | null>>({})
  const onSlot = useCallback((tileId: string, slot: HTMLElement | null) => setSlots((before) => ({ ...before, [tileId]: slot })), [])
  const [linked, link] = useState<string | null>(null)
  const [covering, setCovering] = useState<Record<string, boolean>>({})
  const [said, say] = useState('')
  const [picking, setPicking] = useState<string | null>(null)
  const [noRoom, setNoRoom] = useState<TileSide | null>(null)
  const [resting, setResting] = useState<TileAreaValue['resting']>(null)
  const pick = useCallback((tileId: string | null) => {
    setPicking(tileId)
    setNoRoom(null)
  }, [])

  const measured = area.width > 0
  const cramped = tiles.length > 1 && (phone || (measured && !fits(stored.root, area)))
  // A phone has no strip to leave an empty tile by, so it draws the tile that shows the route's session.
  const focusedTab = activeTab(tiles.find((tile) => tile.id === stored.focused)!)
  const routed = phone && !focusedTab ? tiles.find((tile) => activeTab(tile)?.runId === params.runId)?.id : undefined
  const layout = useMemo(() => (cramped ? { ...stored, maximized: true, focused: routed ?? stored.focused } : stored), [cramped, stored, routed])
  useEffect(() => {
    useStore.setState({ tilesCramped: cramped })
  }, [cramped])
  const visible = visibleTiles(layout)
  // The tiles a maximized one parks stay mounted and hidden where they were, so restoring them reloads nothing.
  // A layout that does not fit has nowhere to keep them.
  const mounted = stored.maximized && !cramped ? tiles : visible
  const rects = tileRects(layout.root, area)
  const drawn = Object.fromEntries(mounted.map((tile) => [tile.id, layout.maximized && tile.id === layout.focused ? full : rects.tiles[tile.id]]))
  const narrow = (tileId: string) => measured && (drawn[tileId].width / 100) * area.width < narrowBelow

  const shown = mounted.flatMap((tile) => {
    const tab = activeTab(tile)
    const run = tab && runs[tab.runId]
    return run ? [{ tile, tab, run, view: resolveView(tab, run, cap, memory) }] : []
  })

  // A seam drag and a window resize change no shape, so they never glide.
  const shape = shapeOf(layout)
  const last = useRef({ shape, cramped, drawn, onScreen: [] as string[] })
  const ghosts = useRef<HTMLElement[]>([])
  const columns = useRef(new Map<string, number>())
  // A tile that grows in is an empty pane until it lands, and a session that was not on screen mounts then: its strip
  // would be cut by the edge it grows from, and the mount would cost the glide its frames.
  const [opening, setOpening] = useState(settled)
  useLayoutEffect(() => {
    const before = last.current
    last.current = { shape, cramped, drawn, onScreen: shown.flatMap(({ tab }) => [tab.id, ...(tab.panels ?? []).map((panel) => `${tab.runId} ${panel}`)]) }
    const closed = ghosts.current.splice(0)
    const placed = columns.current
    columns.current = new Map()
    const glided: Animation[] = []
    const grew: HTMLElement[] = []
    const detached = takeDetachedFrom()
    const box = detached && document.querySelector('[data-tile]')?.parentElement?.getBoundingClientRect()
    // A detached panel's tile grows from where the panel sat, raised by its strip and its header, two rows of the strip's
    // height: its main view tab's row lands on the panel's title row, so its view never leaves the screen and never moves
    // the wrong way.
    const panel = (rise: number): Rect | undefined => detached && box ? {
      left: ((detached.left - box.left) / box.width) * 100,
      top: ((detached.top - rise - box.top) / box.height) * 100,
      width: (detached.width / box.width) * 100,
      height: ((detached.height + rise) / box.height) * 100,
    } : undefined
    if (before.shape !== shape && before.cramped === cramped && !prefersReducedMotion()) {
      // Keyed by the tile whose right edge they grow from.
      const growing = new Map<string, (edge: number) => void>()
      for (const tile of document.querySelectorAll<HTMLElement>('[data-tile]')) {
        const id = tile.dataset.tile!
        const from = before.drawn[id]
        const to = drawn[id]
        const host = from ? undefined : hostOf(before.drawn, to)
        const grown = from ?? panel(2 * tile.firstElementChild!.getBoundingClientRect().height) ?? (host ? grownFrom(before.drawn[host], to) : undefined)
        if (!grown) playEntrance(tile.lastElementChild!, landingFade)
        else if (sides.some((side) => grown[side] !== to[side])) {
          const glide = glideTile(tile, grown, to, !from)
          glided.push(glide)
          if (!from) grew.push(tile)
          else if (placed.has(id)) rideColumn(tile, glide, placed.get(id)!, () => growing.get(id))
          if (host && to.left > before.drawn[host].left) growing.set(host, (edge) => {
            const room = tile.parentElement!.getBoundingClientRect()
            const left = ((edge - room.left) / room.width) * 100
            ;(glide.effect as KeyframeEffect).setKeyframes([{ ...percent({ ...to, left, width: to.left + to.width - left }), ...lifted }, { ...percent(to), ...lifted }])
          })
        }
      }
    }
    if (grew.length && time('--duration-glide')) {
      // A panel detached or dragged into a tile of its own stays on show while that tile grows, as a moved tab does.
      const onScreen = shown.filter(({ tab, view }) => before.onScreen.includes(tab.id) || before.onScreen.includes(`${tab.runId} ${view}`)).map(({ tab }) => tab.id)
      setOpening({ tiles: grew.map((tile) => tile.dataset.tile!), onScreen })
      void Promise.allSettled(glided.map((glide) => glide.finished)).then(() => {
        setOpening(settled)
        for (const tile of grew) {
          const kept = onScreen.includes(tiles.find((each) => each.id === tile.dataset.tile)?.active ?? '')
          for (const part of [...tile.firstElementChild!.children, ...(kept ? [] : [tile.lastElementChild!])]) playEntrance(part, landingFade)
        }
      })
    }
    if (closed.length) void Promise.allSettled(glided.map((glide) => glide.finished)).then(() => closed.forEach((ghost) => ghost.remove()))
  })

  // A closed tile's picture stays under the glides of the tiles that take its room, so the moving edge covers a tile and not a hole.
  // Panel columns are placed before the change too, for their ride.
  useEffect(() => useStore.subscribe((s, before) => {
    if (s.tiles === before.tiles || !time('--duration-glide') || prefersReducedMotion()) return
    if (shapeOf(s.tiles) !== shapeOf(before.tiles)) columns.current = columnPlaces()
    const kept = new Set(tileList(s.tiles.root).map((tile) => tile.id))
    for (const closed of tileList(before.tiles.root)) {
      const node = kept.has(closed.id) ? null : tileNode(closed.id)
      if (!node || node.inert) continue
      const ghost = node.cloneNode(true) as HTMLElement
      for (const named of [ghost, ...ghost.querySelectorAll('[id], [data-tile], [data-tab]')]) for (const name of ['id', 'data-tile', 'data-tab']) named.removeAttribute(name)
      ghost.classList.replace('after:border-accent', 'after:border-transparent')
      ghost.firstElementChild!.querySelector('[data-slot=sliding-indicator]')?.remove()
      ghost.inert = true
      ghost.ariaHidden = 'true'
      node.parentElement!.prepend(ghost)
      ghosts.current.push(ghost)
    }
  }), [])

  // No session mounts until the layout has followed the route.
  const held = tiles.some((tile) => tile.tabs.some((tab) => tab.runId === params.runId))
  const synced = focusedTab ? showsRoute(stored, params, ctx) : tiles.some((tile) => activeTab(tile)?.runId === params.runId)
  const landed = useRef<Record<string, string> | null>(null)
  const arrived = synced || landed.current === params || (landed.current !== null && focusedTab?.runId === params.runId)
  useLayoutEffect(() => {
    const fresh = landed.current !== params
    landed.current = params
    // A deleted session takes its tab with it. An empty layout shows it again, as not found; otherwise the route follows the focus.
    if (fresh ? !synced : !held && tiles.every((tile) => !tile.tabs.length)) useStore.setState((s) => tilesAfter(s, (before, context) => routeTiles(before, params, context)))
    else if (!held) changeTiles((before) => before)
  }, [params, held])

  // The stored focus joins the tile a phone draws, or its view tabs and a link's view would land on a tile it cannot see.
  useLayoutEffect(() => {
    if (routed) useStore.setState((s) => tilesAfter(s, (before, context) => routeTiles(focusTile(before, routed), params, context)))
  }, [routed])

  // After the route is followed: a view that stopped being offered, on a session that finished for instance, would leave two tabs showing one thing.
  useLayoutEffect(() => changeTiles((before) => before), [ctx])

  // Only a press or the Tab key focuses a tile: after a jump to another tile, a closing popover or the pressed
  // control takes DOM focus back, and that focus is sent on to the focused tile, once.
  // Native and on capture: a frame is portaled into its tile, and a terminal stops the events it handles.
  const byHand = useRef(stored.focused)
  const stray = useRef(false)
  const restingStrip = useRef<Element | null>(null)
  // A strip is held as drawn only while its tile keeps its room.
  useLayoutEffect(() => {
    restingStrip.current = null
    setResting(null)
  }, [shape, area.width, area.height])
  useLayoutEffect(() => {
    if (byHand.current === stored.focused) return
    byHand.current = stored.focused
    stray.current = true
    restingStrip.current = null
    setResting(null)
    const from = document.activeElement?.closest<HTMLElement>('[data-tile]')
    if (from && from.dataset.tile !== stored.focused) focusHeading(stored.focused)
  }, [stored.focused])
  useEffect(() => {
    let tabbed = false
    const letGo = () => {
      restingStrip.current = null
      setResting(null)
    }
    const hold = (tileId: string, controls: boolean) => {
      const strip = tileNode(tileId)!.firstElementChild!
      restingStrip.current = strip
      const { active } = tileList(useStore.getState().tiles.root).find((tile) => tile.id === tileId)!
      const widths = Object.fromEntries([...strip.querySelectorAll<HTMLElement>('[data-tab]')].map((tab) => [tab.dataset.tab!, tab.getBoundingClientRect().width]))
      const tight = !!strip.querySelector('[data-tight]')
      setResting((before) => {
        if (before?.tileId !== tileId) return { tileId, controls, active, tight, widths }
        return active in before.widths ? before : { ...before, active, tight, widths }
      })
    }
    const enter = (event: Event) => {
      const target = event.target as Element
      const tileId = target.closest<HTMLElement>('[data-tile]')?.dataset.tile
      const focused = useStore.getState().tiles.focused
      if (!tileId) return
      if (tileId === focused) {
        if (event.type === 'pointerdown' && target.closest('[data-tab]')) hold(tileId, true)
        return
      }
      if (event.type === 'focusin' && !tabbed) {
        if (stray.current) focusHeading(focused)
        stray.current = false
        return
      }
      byHand.current = tileId
      if (event.type === 'pointerdown') hold(tileId, false)
      else letGo()
      changeTiles((before) => focusTile(before, tileId))
    }
    // aria-expanded marks a popover or menu the strip opened; a lifted finger, or a pointer that left the window, counts as off the strip.
    const settle = (event: PointerEvent) => {
      const strip = restingStrip.current
      if (!strip || event.buttons || strip.querySelector('[aria-expanded=true]')) return
      const box = strip.getBoundingClientRect()
      const gone = event.pointerType === 'touch' || (event.type === 'pointerout' && !event.relatedTarget)
      if (!gone && event.clientX >= box.left && event.clientX < box.right && event.clientY >= box.top && event.clientY < box.bottom) return
      letGo()
    }
    // After the click that follows the release.
    const release = (event: PointerEvent) => setTimeout(() => settle(event))
    const press = (event: Event) => {
      tabbed = event instanceof KeyboardEvent && event.key === 'Tab'
      if (tabbed) letGo()
      stray.current = false
      if (event.type === 'pointerdown') enter(event)
    }
    window.addEventListener('pointerdown', press, true)
    window.addEventListener('pointerup', release, true)
    window.addEventListener('pointercancel', release, true)
    window.addEventListener('pointermove', settle, true)
    window.addEventListener('pointerout', settle, true)
    window.addEventListener('keydown', press, true)
    window.addEventListener('focusin', enter, true)
    return () => {
      window.removeEventListener('pointerdown', press, true)
      window.removeEventListener('pointerup', release, true)
      window.removeEventListener('pointercancel', release, true)
      window.removeEventListener('pointermove', settle, true)
      window.removeEventListener('pointerout', settle, true)
      window.removeEventListener('keydown', press, true)
      window.removeEventListener('focusin', enter, true)
    }
  }, [])

  const value = useMemo(() => ({
    layout,
    cramped,
    ctx,
    say,
    link,
    picking,
    noRoom,
    pick,
    resting,
    split: (tileId: string, side: 'right' | 'down') => {
      if (measured && !fits(splitTile(stored, tileId, side).root, area)) {
        pick(tileId)
        setNoRoom(side)
        say('No room to split: adds a tab')
        return
      }
      changeTiles((before) => splitTile(before, tileId, side))
      say(`Split ${side}`)
    },
  }), [layout, cramped, ctx, picking, noRoom, pick, resting, stored, measured, area])

  const several = tiles.length > 1
  const focus = (tile: TileNode) => {
    const run = runs[activeTab(tile)?.runId ?? '']
    changeTiles((before) => focusTile(before, tile.id))
    say(`${run ? runLabel(run) : 'New tile'} ${layout.maximized ? 'maximized' : 'focused'}`)
  }
  useKeybindings('run', phone ? {} : {
    'leave-run': () => {
      const { agent, ...rest } = params
      if (agent) redirectRoute(useStore, { name: 'run', params: rest })
      else if (stored.maximized) {
        changeTiles((before) => maximizeTile(before, null))
        say('Tiles restored')
      } else navigate('board')
    },
    ...(focusedTab && {
      'tile-picker': () => pick(stored.focused),
      ...(!layout.maximized && {
        'tile-split-right': (event: KeyboardEvent) => {
          event.preventDefault()
          value.split(stored.focused, 'right')
        },
        'tile-split-down': (event: KeyboardEvent) => {
          event.preventDefault()
          value.split(stored.focused, 'down')
        },
      }),
      ...(tiles.flatMap((tile) => tile.tabs).length > 1 && {
        'tile-close-tab': () => {
          changeTiles((before) => closeTab(before, focusedTab.id))
          say('Tab closed')
          requestAnimationFrame(() => focusHeading(useStore.getState().tiles.focused))
        },
      }),
    }),
    ...(several && {
      ...Object.fromEntries(tiles.slice(0, 9).map((tile, index) => [`tile-focus-${index + 1}`, (event: KeyboardEvent) => {
        event.preventDefault()
        focus(tile)
      }])),
      'tile-next': () => focus(tiles[(tiles.findIndex((tile) => tile.id === stored.focused) + 1) % tiles.length]),
    }),
    ...(several && !cramped && {
      'tile-maximize': () => {
        changeTiles((before) => maximizeTile(before, before.maximized ? null : before.focused))
        say(stored.maximized ? 'Tiles restored' : 'Tile maximized')
      },
    }),
  })

  return (
    <TileAreaContext value={value}>
      <div
        ref={areaRef}
        className="relative h-full min-h-0 overflow-hidden"
      >
        {mounted.map((tile) => (
          <Tile
            key={tile.id}
            tile={tile}
            phone={phone}
            rect={drawn[tile.id]}
            parked={!visible.includes(tile)}
            opening={opening.tiles.includes(tile.id)}
            narrow={narrow(tile.id)}
            room={{
              right: !measured || fits(splitTile(stored, tile.id, 'right').root, area),
              down: !measured || fits(splitTile(stored, tile.id, 'down').root, area),
            }}
            linked={linked === tile.id}
            onSlot={onSlot}
          />
        ))}
        {measured && !layout.maximized && rects.seams.map((seam) => {
          const row = seam.dir === 'row'
          const extent = ((row ? seam.within.width : seam.within.height) / 100) * (row ? area.width : area.height)
          const resize = (ratio: number) => useStore.setState((s) => tilesAfter(s, (before) => setRatio(before, seam.id, ratio)))
          return (
            <Splitter
              key={seam.id}
              orientation={row ? 'vertical' : 'horizontal'}
              label="Resize the tiles"
              value={seam.share * extent}
              min={seam.min * extent}
              max={seam.max * extent}
              onResize={(size) => resize(size / extent)}
              onEven={() => resize(0.5)}
              style={{ left: `${seam.rect.left}%`, top: `${seam.rect.top}%`, ...(row ? { height: `${seam.rect.height}%` } : { width: `${seam.rect.width}%` }) }}
            />
          )
        })}
        {arrived && [...new Set(shown.map((frame) => frame.run))].map((run) => {
          const runId = run.id
          const frames = shown.filter((frame) => frame.run === run)
          const terminalHost = (frames.find((frame) => frame.view === 'terminal') ?? frames.find((frame) => frame.tab.panels?.includes('terminal')) ?? frames[0]).tile.id
          return (
            <SessionFrames
              key={JSON.stringify([identityKey, epoch, run.id, run.created_at])}
              Frame={Frame}
              phone={phone}
              run={run}
              route={params}
              frames={frames.map(({ tile, tab, view }) => {
                // A parked tile is told what it was told before it was parked.
                const on = visible.includes(tile) ? layout : { ...layout, maximized: false }
                const opens = opening.tiles.includes(tile.id)
                return {
                  tab,
                  view,
                  slot: opens && !opening.onScreen.includes(tab.id) ? null : slots[tile.id] ?? null,
                  moved: opens,
                  tile: {
                    panels: phone ? [] : runViews.filter((item) => tab.panels?.includes(item)),
                    focused: tile.id === layout.focused,
                    controls: tile.id === controlsTile(on, runId)?.id,
                    alone: visible.length === 1 && visible.includes(tile),
                    terminalHost: tile.id === terminalHost,
                    chatOnScreen: frames.some((frame) => frame.view === 'session' && frame.tile !== tile && visibleTiles(on).includes(frame.tile) && !covering[frame.tab.id]),
                    onCovered: (covered) => setCovering((before) => (Boolean(before[tab.id]) === covered ? before : { ...before, [tab.id]: covered })),
                    elsewhere: tiles.flatMap((other) => other.tabs).filter((other) => other.runId === runId && other.id !== tab.id).flatMap((other) => [resolveView(other, run, cap, memory), ...(other.panels ?? [])]),
                    arrows: viewsElsewhere(on, tile.id, runId, ctx),
                    onArrow: link,
                    roomBeside: !measured || fits(splitTile(stored, tile.id, 'right').root, area),
                    right: Math.round(((100 - drawn[tile.id].left - drawn[tile.id].width) / 100) * area.width),
                  },
                }
              })}
            />
          )
        })}
        <span role="status" aria-live="polite" className="sr-only">{said}</span>
        <TileDragLayer />
      </div>
    </TileAreaContext>
  )
}
