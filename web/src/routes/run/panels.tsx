import type * as React from 'react'
import { ArrowUpRight, Columns2, X } from '@/components/icons'
import { useTileDrag } from '@/components/tiles/drag'
import { Button } from '@/components/ui/button'
import { Splitter } from '@/components/ui/splitter'
import { Tooltip } from '@/components/ui/tooltip'
import { useElementSize } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import type { FrameTile } from '@/routes/run'
import { runViewIcon } from '@/routes/run/view-icons'
import { runViewLabel, type RunView } from '@/routes/run/views'
import { useStore } from '@/store'
import { minRunPanelWidth } from '@/store/ui'

/** Top to bottom in the column, and left to right in the header: the Terminal last, as in an editor. */
export const panelOrder: RunView[] = ['changes', 'files', 'browser', 'terminal']

const minPanelHeight = 120
/** Until resized, a Terminal takes half the height of each other panel: its prompt needs fewer rows than a diff, a tree or a page. */
const startShare = (view: RunView) => (view === 'terminal' ? 0.5 : 1)

/**
 * The header's switches for the views that open beside the session's main
 * view. Each is pressed while its view is on screen in this tile; a view open
 * in another tile carries an arrow to it. Dragging one out opens its view in a
 * tile of its own.
 */
export function PanelToggles({ runId, views, shown, arrows, onArrow, onToggle }: {
  runId: string
  /** The panel views this session offers, in `panelOrder`. */
  views: RunView[]
  /** The views on screen in this tile. */
  shown: RunView[]
  arrows: FrameTile['arrows']
  onArrow: FrameTile['onArrow']
  onToggle: (view: RunView) => void
}) {
  const dragFrom = useTileDrag()
  const lifted = useStore((s) => (s.tileDrag?.runId === runId && !s.tileDrag.tabId ? s.tileDrag.view : undefined))
  if (!views.length) return null
  return (
    <div role="group" aria-label="Panels" className="flex shrink-0 items-center gap-0.5">
      {views.map((item) => {
        const Icon = runViewIcon[item]
        const arrow = arrows[item]
        const pressed = shown.includes(item)
        return (
          <Tooltip key={item} content={[runViewLabel[item], arrow?.where].filter(Boolean).join('\n')} side="bottom">
            <Button
              variant="ghost"
              size="icon"
              label={runViewLabel[item]}
              aria-pressed={pressed}
              className={cn('relative', pressed && 'bg-hover-chrome text-text', lifted === item && 'outline-1 -outline-offset-1 outline-control outline-dashed')}
              onPointerDown={dragFrom({ runId, view: item })}
              onClick={() => onToggle(item)}
              {...(arrow && {
                onPointerEnter: () => onArrow(arrow.tile),
                onPointerLeave: () => onArrow(null),
                onFocus: () => onArrow(arrow.tile),
                onBlur: () => onArrow(null),
              })}
            >
              <Icon aria-hidden />
              {arrow && <ArrowUpRight aria-hidden className="absolute top-0.5 right-0.5 size-2.5 text-muted" />}
            </Button>
          </Tooltip>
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
export function PanelColumn({ runId, panels, areaWidth, maxWidth, overlay, onClose, onDetach, children }: {
  runId: string
  panels: RunView[]
  /** The width the main view and the column share. */
  areaWidth: number
  maxWidth: number
  overlay: boolean
  onClose: (view: RunView) => void
  onDetach: (view: RunView) => void
  children: (view: RunView) => React.ReactNode
}) {
  const preferred = useStore((s) => s.runPanelWidth)
  const setWidth = useStore((s) => s.setRunPanelWidth)
  const shares = useStore((s) => s.runPanelShares)
  const setShares = useStore((s) => s.setRunPanelShares)
  const dragFrom = useTileDrag()
  const [columnRef, column] = useElementSize<HTMLDivElement>()
  const width = Math.max(Math.min(preferred, maxWidth), Math.min(minRunPanelWidth, maxWidth))
  const share = (view: RunView) => shares[view] ?? startShare(view)
  const total = panels.reduce((sum, view) => sum + share(view), 0)
  const height = (view: RunView) => (column.height * share(view)) / total
  return (
    <div
      ref={columnRef}
      style={{ width }}
      className={cn('relative flex shrink-0 flex-col border-l border-seam bg-canvas', overlay && 'absolute inset-y-0 right-0 z-20 shadow-overlay')}
    >
      <Splitter
        orientation="vertical"
        label="Resize panels"
        value={areaWidth - width}
        min={areaWidth - maxWidth}
        max={areaWidth - Math.min(minRunPanelWidth, maxWidth)}
        onResize={(left) => setWidth(areaWidth - left)}
        onEven={() => setWidth(areaWidth / 2)}
        className="inset-y-0 left-0"
      />
      {panels.map((view, index) => {
        const Icon = runViewIcon[view]
        const next = panels[index + 1]
        const top = panels.slice(0, index + 1).reduce((sum, above) => sum + height(above), 0)
        return (
          <section key={view} aria-label={runViewLabel[view]} style={{ flex: `${share(view)} 1 0` }} className={cn('flex min-h-0 flex-col', index > 0 && 'border-t border-seam')}>
            <div className="flex h-8 shrink-0 items-center gap-1 pr-1 pl-2">
              <span
                onPointerDown={dragFrom({ runId, view })}
                title="Drag to a tile to open it there"
                className="flex min-w-0 flex-1 cursor-grab items-center gap-1.5 text-ui-sm font-medium"
              >
                <Icon aria-hidden className="size-3.5 text-muted" />
                <span className="truncate">{runViewLabel[view]}</span>
              </span>
              <Button variant="ghost" size="icon-sm" label={`Open ${runViewLabel[view]} in its own tile`} hint="Open in its own tile" onClick={() => onDetach(view)}>
                <Columns2 aria-hidden />
              </Button>
              <Button variant="ghost" size="icon-sm" label={`Close ${runViewLabel[view]}`} hint="Close" onClick={() => onClose(view)}>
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
