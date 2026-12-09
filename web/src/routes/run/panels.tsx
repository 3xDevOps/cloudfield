import { type ReactNode, type RefObject, useCallback, useLayoutEffect, useRef } from 'react'
import { ArrowUpRight, PanelsRightBottom, X } from '@/components/icons'
import { useTileDrag } from '@/components/tiles/drag'
import { Button } from '@/components/ui/button'
import { Menu, MenuCheckboxItem, MenuContent, MenuTrigger } from '@/components/ui/menu'
import { Splitter } from '@/components/ui/splitter'
import { prefersReducedMotion, useElementSize } from '@/lib/hooks'
import { landingFade, play, playEntrance } from '@/lib/motion'
import { cn } from '@/lib/utils'
import type { FrameTile } from '@/routes/run'
import { runViewIcon } from '@/routes/run/view-icons'
import { runViewLabel, type RunView } from '@/routes/run/views'
import { useStore } from '@/store'

/** Top to bottom in the column, and left to right in the header: the Terminal last, as in an editor. */
export const panelOrder: RunView[] = ['changes', 'files', 'browser', 'terminal']

const minPanelHeight = 120
/** Until resized, the panels share the column in these proportions, any other at 1: Changes holds a git card over its diff,
 * and a Terminal's prompt needs fewer rows than a diff, a tree or a page. */
const startShares: Partial<Record<RunView, number>> = { changes: 1.5, terminal: 0.5 }

/** Outlines the tile `arrow` points at while the pointer or the keyboard is on the control that carries it. */
export const arrowHandlers = (arrow: FrameTile['arrows'][RunView], onArrow: FrameTile['onArrow']) => arrow && {
  onPointerEnter: () => onArrow(arrow.tile),
  onPointerLeave: () => onArrow(null),
  onFocus: () => onArrow(arrow.tile),
  onBlur: () => onArrow(null),
}

/**
 * The header's switches for the views that open beside the session's main
 * view. Each is pressed while its view is on screen in this tile; a view open
 * in another tile carries an arrow to it. Dragging one out opens its view in a
 * tile of its own. `folded`, they are one Panels menu of the same views.
 */
export function PanelToggles({ runId, views, main, shown, arrows, onArrow, onToggle, folded }: {
  runId: string
  /** The panel views this session offers, in `panelOrder`. */
  views: RunView[]
  /** The tile's main view: its switch stays pressed, and does nothing. */
  main: RunView
  /** The views on screen in this tile. */
  shown: RunView[]
  arrows: FrameTile['arrows']
  onArrow: FrameTile['onArrow']
  onToggle: (view: RunView) => void
  folded: boolean
}) {
  const dragFrom = useTileDrag()
  const lifted = useStore((s) => (s.tileDrag?.runId === runId && !s.tileDrag.tabId ? s.tileDrag.view : undefined))
  if (!views.length) return null
  if (folded) {
    return (
      <Menu onOpenChange={(open) => !open && onArrow(null)}>
        <MenuTrigger asChild>
          <Button variant="ghost" size="icon" label="Panels" hint="Panels" data-panel="" className="aria-expanded:bg-hover-chrome aria-expanded:text-text">
            <PanelsRightBottom aria-hidden />
          </Button>
        </MenuTrigger>
        <MenuContent align="end">
          {views.map((item) => {
            const Icon = runViewIcon[item]
            const arrow = arrows[item]
            const own = item === main
            return (
              <MenuCheckboxItem key={item} data-panel={item} checked={shown.includes(item)} disabled={own} title={arrow?.where} onCheckedChange={() => onToggle(item)} {...arrowHandlers(arrow, onArrow)}>
                <Icon aria-hidden />
                {runViewLabel[item]}
                {own && <span className="ml-auto text-ui-sm text-muted">Main view</span>}
                {arrow && <ArrowUpRight aria-label={arrow.where} className="ml-auto size-3 text-muted" />}
              </MenuCheckboxItem>
            )
          })}
        </MenuContent>
      </Menu>
    )
  }
  return (
    <div role="group" aria-label="Panels" className="flex shrink-0 items-center gap-0.5">
      {views.map((item) => {
        const Icon = runViewIcon[item]
        const arrow = arrows[item]
        const pressed = shown.includes(item)
        const own = item === main
        return (
          <Button
            key={item}
            variant={pressed ? 'secondary' : 'ghost'}
            size="icon"
            label={runViewLabel[item]}
            hint={own ? `${runViewLabel[item]} is this tile's main view` : arrow && `${runViewLabel[item]}\n${arrow.where}`}
            aria-pressed={pressed}
            aria-disabled={own || undefined}
            data-panel={item}
            className={cn('relative', lifted === item && 'outline-1 -outline-offset-1 outline-control outline-dashed')}
            onPointerDown={own ? undefined : dragFrom({ runId, view: item })}
            onClick={own ? undefined : () => onToggle(item)}
            {...arrowHandlers(arrow, onArrow)}
          >
            <Icon aria-hidden />
            {arrow && <ArrowUpRight aria-hidden className="absolute top-0.5 right-0.5 size-2.5 text-muted" />}
          </Button>
        )
      })}
    </div>
  )
}

/**
 * The column of panels on the right of a session's main view, stacked in
 * `panelOrder`. Its width is shared by every session, and so is how its
 * height divides between the panels open in it. Where the main view would
 * fall under its readable width, the column lies over it instead.
 */
export function PanelColumn({ runId, panels, kept, areaWidth, minWidth, maxWidth, overlay, covers, tabWidth, inset, beside, asked, onClose, onDetach, children }: {
  runId: string
  panels: RunView[]
  /** Closed panels that stay mounted, laid out but invisible and inert, so what they hold survives until they open again. */
  kept: RunView[]
  /** The width the main view and the column share, left of the floating assistant. */
  areaWidth: number
  /** Equal to `maxWidth`, the column has that width and no splitter. */
  minWidth: number
  maxWidth: number
  overlay: boolean
  /** The column covers all of the main view, under the main view tab over that view's top-left corner. */
  covers: boolean
  /** The main view tab's width: a covering column's first title row starts right of it. */
  tabWidth: number
  /** How far the floating assistant reaches into the tile from its right edge: the column ends where the assistant begins. */
  inset: number
  /** The tile area has room to split this tile, so `onDetach` opens a tile beside it rather than a tab of it. */
  beside: boolean
  /** The view the viewer just asked this tile for. Opening it as the first panel slides the column in; joining others fades it in. */
  asked: RefObject<RunView | null>
  onClose: (view: RunView) => void
  /** `panel` is the view's section, measured before it leaves. */
  onDetach: (view: RunView, panel: Element) => void
  children: (view: RunView) => ReactNode
}) {
  const preferred = useStore((s) => s.runPanelWidth)
  const setWidth = useStore((s) => s.setRunPanelWidth)
  const shares = useStore((s) => s.runPanelShares)
  const setShares = useStore((s) => s.setRunPanelShares)
  const dragFrom = useTileDrag()
  const [measureRef, column] = useElementSize<HTMLDivElement>()
  const root = useRef<HTMLDivElement | null>(null)
  const columnRef = useCallback((node: HTMLDivElement | null) => {
    root.current = node
    measureRef(node)
  }, [measureRef])
  const painted = useRef<RunView[]>([])
  useLayoutEffect(() => {
    const before = painted.current
    painted.current = panels
    const view = asked.current
    if (!view || before.includes(view) || !panels.includes(view)) return
    asked.current = null
    if (prefersReducedMotion()) return
    const el = root.current!
    // A translate leaves the column's size alone, so a Terminal or Browser in it is sized once; the area it shares with the main view clips it.
    const animations = before.length
      ? playEntrance(el.querySelector(`:scope > section[aria-label="${runViewLabel[view]}"]`)!, landingFade)
      : [play(el, [{ translate: '100%' }, { translate: 'none' }], { duration: '--duration-220', easing: '--ease-sheet' })]
    // Held at the start for the frame that paints what the change mounted, as a tile glide is.
    for (const animation of animations) animation.pause()
    requestAnimationFrame(() => requestAnimationFrame(() => animations.forEach((animation) => animation.play())))
  })
  // The assistant sliding in carries the column's right edge on its left edge, on its clock; it has no slide under reduced motion.
  const placed = useRef(inset)
  useLayoutEffect(() => {
    const from = placed.current
    placed.current = inset
    if (inset <= from || !panels.length || !document.getElementById('assistant')?.getAnimations().length) return
    const follow = play(root.current!, [{ translate: `${inset - from}px` }, { translate: 'none' }], { duration: '--duration-220', easing: '--ease-sheet' })
    return () => follow.cancel()
  }, [inset])
  const width = Math.max(Math.min(preferred, maxWidth), minWidth)
  const share = (view: RunView) => shares[view] ?? startShares[view] ?? 1
  const total = panels.reduce((sum, view) => sum + share(view), 0)
  const height = (view: RunView) => (column.height * share(view)) / total
  return (
    <div
      ref={columnRef}
      data-slot="panel-column"
      inert={!panels.length}
      style={{ width, marginRight: inset }}
      className={cn(
        'relative flex shrink-0 flex-col border-l',
        // Over the main view the column is a raised surface with a control edge, which a dark canvas shows where its shadow cannot.
        overlay ? 'absolute inset-y-0 right-0 z-20 border-control bg-raised shadow-overlay' : 'border-seam bg-canvas',
        !panels.length && 'invisible absolute inset-y-0 right-0',
      )}
    >
      {maxWidth > minWidth && (
        <Splitter
          orientation="vertical"
          label="Resize panels"
          value={areaWidth - width}
          min={areaWidth - maxWidth}
          max={areaWidth - minWidth}
          onResize={(left) => setWidth(areaWidth - left)}
          onEven={() => setWidth(areaWidth / 2)}
          className="inset-y-0 left-0 z-30"
        />
      )}
      {panelOrder.filter((view) => panels.includes(view) || kept.includes(view)).map((view) => {
        const Icon = runViewIcon[view]
        const index = panels.indexOf(view)
        const next = index < 0 ? undefined : panels[index + 1]
        const top = panels.slice(0, index + 1).reduce((sum, above) => sum + height(above), 0)
        return (
          <section
            key={view}
            aria-label={runViewLabel[view]}
            inert={index < 0}
            style={index < 0 ? undefined : { flex: `${share(view) / total} 1 0` }}
            className={cn(
              'flex min-h-0 flex-col',
              index > 0 && 'border-t border-seam',
              index < 0 && 'invisible absolute inset-0',
              // Raised too over the main view, so the column reads as a sheet; a terminal keeps the canvas it painted its grid with.
              overlay && view !== 'terminal' && '[--canvas:var(--raised)]',
            )}
          >
            <div
              className={cn('flex h-8 shrink-0 items-center gap-1 pr-1 pl-2', covers && index === 0 && 'coarse:h-11')}
              style={covers && index === 0 ? { paddingLeft: tabWidth + 8 } : undefined}
            >
              <span
                onPointerDown={dragFrom({ runId, view })}
                title="Drag to a tile to open it there"
                className="flex min-w-0 flex-1 cursor-grab items-center gap-1.5 text-ui-sm font-medium"
              >
                <Icon aria-hidden className="size-3.5 text-muted" />
                <span className="truncate">{runViewLabel[view]}</span>
              </span>
              <Button
                variant="ghost"
                size="icon-sm"
                label={`Open ${runViewLabel[view]} ${beside ? 'in its own tile' : 'in a new tab'}`}
                hint={beside ? 'Open in its own tile' : 'Open in a new tab'}
                onClick={(event) => onDetach(view, event.currentTarget.closest('section')!)}
              >
                <ArrowUpRight aria-hidden />
              </Button>
              <Button
                variant="ghost"
                size="icon-sm"
                label={`Close ${runViewLabel[view]}`}
                hint="Close"
                onClick={(event) => {
                  // The button leaves with its panel; the keyboard goes to the header's switch, or the Panels menu it folded into, which stays.
                  event.currentTarget.closest('[data-tile]')?.querySelector<HTMLElement>(`[role=group][aria-label=Panels] [aria-label="${runViewLabel[view]}"], button[aria-label=Panels]`)?.focus()
                  onClose(view)
                }}
              >
                <X aria-hidden />
              </Button>
            </div>
            <div className="relative min-h-0 flex-1">{children(view)}</div>
            {next && column.height > 0 && (
              <Splitter
                orientation="horizontal"
                label={`Resize ${runViewLabel[view]} and ${runViewLabel[next]}`}
                value={height(view)}
                min={minPanelHeight}
                max={height(view) + height(next) - minPanelHeight}
                onResize={(size) => {
                  const pair = share(view) + share(next)
                  const fraction = size / (height(view) + height(next))
                  setShares({ [view]: pair * fraction, [next]: pair * (1 - fraction) })
                }}
                onEven={() => setShares({ [view]: (share(view) + share(next)) / 2, [next]: (share(view) + share(next)) / 2 })}
                style={{ top }}
                className="inset-x-0"
              />
            )}
          </section>
        )
      })}
    </div>
  )
}
