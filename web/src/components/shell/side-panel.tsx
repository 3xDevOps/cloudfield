import { useContext, useLayoutEffect, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { PanelRight } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { minReadableWidth, useIsMobile } from '@/lib/breakpoints'
import { useDrag } from '@/lib/hooks'
import { splitterTarget } from '@/lib/keys'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { CoveredRoute, useMainWidth } from '@/store/hooks'
import { maxSidePanelWidth, minSidePanelWidth } from '@/store/ui'

const slotID = 'side-panel-slot'
const panelID = 'side-panel'

/** Where a page's side panel docks: beside the main panel, inside the frame's gutter. */
export function SidePanelSlot() {
  return <div id={slotID} className="contents" />
}

/** How wide the side panel may be beside the main panel; under its narrowest, a page shows what it holds as a dialog or sheet. */
function useRoom(): number {
  const room = useMainWidth() - minReadableWidth
  return useIsMobile() || room < minSidePanelWidth ? 0 : room
}

/** Whether the page's side panel docks: never on a phone, nor where the main panel would be left narrower than it reads. */
export function useSidePanelDocks(): boolean {
  return useRoom() > 0
}

/** The toolbar's last button, which shows and hides the page's side panel. */
export function SidePanelToggle() {
  const open = useStore((s) => s.sidePanelOpen)
  const setOpen = useStore((s) => s.setSidePanelOpen)
  if (!useSidePanelDocks()) return null
  return (
    <Button variant="ghost" size="icon" label={open ? 'Hide side panel' : 'Show side panel'} aria-controls={panelID} aria-expanded={open} onClick={() => setOpen(!open)}>
      <PanelRight />
    </Button>
  )
}

/**
 * A page's side panel: an inset panel at the frame's right with a 44px strip
 * holding its tab, over its view. A person drags its left edge between 280
 * and 640px, never so far that the main panel narrows past what it reads;
 * it slides shut and keeps its content mounted. A phone has none.
 */
export function SidePanel({ label, tab, actions, onEscape, children }: {
  label: string
  /** The strip's tab: an icon and the view's name. */
  tab: ReactNode
  actions?: ReactNode
  /** Esc anywhere in the panel that nothing above it took, such as closing the open item. */
  onEscape?: () => void
  children: ReactNode
}) {
  const room = useRoom()
  // Docked outside the main panel, it hides itself while New session covers its page.
  const covered = useContext(CoveredRoute) !== null
  const open = useStore((s) => s.sidePanelOpen) && !covered
  const width = useStore((s) => Math.min(s.sidePanelWidth, room))
  const max = Math.min(maxSidePanelWidth, room)
  const setWidth = useStore((s) => s.setSidePanelWidth)
  const beginDrag = useDrag()
  const [dragging, setDragging] = useState(false)
  // Looked up once mounted; outside the app frame, as in a test, the panel stays where the page renders it.
  const [slot, setSlot] = useState<HTMLElement | null | undefined>(undefined)
  useLayoutEffect(() => setSlot(document.getElementById(slotID)), [])
  if (!room || slot === undefined) return null

  const startResize = (event: React.PointerEvent) => {
    event.preventDefault()
    const startX = event.clientX
    const drag = beginDrag()
    setDragging(true)
    window.addEventListener('pointermove', (ev) => setWidth(width - (ev.clientX - startX)), { signal: drag.signal })
    for (const end of ['pointerup', 'pointercancel']) {
      window.addEventListener(end, () => {
        drag.abort()
        setDragging(false)
      }, { signal: drag.signal })
    }
  }

  const resizeKey = (event: React.KeyboardEvent) => {
    const next = splitterTarget(event.key, { value: width, min: minSidePanelWidth, max, grow: 'ArrowLeft', shrink: 'ArrowRight' })
    if (next === null) return
    event.preventDefault()
    setWidth(next)
  }

  const panel = (
    <aside
      id={panelID}
      aria-label={label}
      inert={!open}
      style={{ width: open ? width : 0 }}
      onKeyDown={(event) => {
        if (!onEscape || event.key !== 'Escape' || event.defaultPrevented || event.nativeEvent.isComposing) return
        event.preventDefault()
        onEscape()
      }}
      className={cn(
        'relative h-full shrink-0 rounded-panel bg-canvas forced-colors:outline-1 forced-colors:outline-solid',
        open ? 'ml-(--panel-gap) shadow-panel' : 'invisible ml-0',
        !dragging && 'transition-[width,margin,visibility] duration-glide ease-glide motion-reduce:transition-none',
      )}
    >
      <div className="h-full overflow-hidden rounded-panel">
        <div style={{ width }} className="flex h-full flex-col">
          <div className="flex h-(--toolbar-height) shrink-0 items-center gap-1 border-b border-seam pr-2 pl-2.5">
            <h2 className="flex h-6.5 min-w-0 items-center gap-1.5 rounded-control bg-canvas px-2.25 text-ui font-medium text-text shadow-thumb [&_svg]:size-3.5 [&_svg]:shrink-0 [&_svg]:text-icon-faint">
              {tab}
            </h2>
            {actions && <div className="ml-auto flex shrink-0 items-center gap-0.5">{actions}</div>}
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto [scrollbar-width:thin]">{children}</div>
        </div>
      </div>
      <div
        role="separator"
        aria-orientation="vertical"
        aria-label="Resize side panel"
        aria-controls={panelID}
        aria-valuenow={width}
        aria-valuemin={minSidePanelWidth}
        aria-valuemax={max}
        tabIndex={0}
        onPointerDown={startResize}
        onKeyDown={resizeKey}
        className={cn(
          // Without `touch-none` the browser claims a touch drag as a pan.
          'absolute inset-y-0 -left-1.5 z-10 w-2.25 cursor-col-resize touch-none outline-none',
          'after:absolute after:inset-y-0 after:left-1/2 after:w-0.75 after:-translate-x-1/2 after:rounded-full after:transition-colors after:duration-hover',
          'hover:after:bg-accent focus-visible:after:bg-accent active:after:bg-accent motion-reduce:after:transition-none',
          'forced-colors:focus-visible:outline-1 forced-colors:focus-visible:-outline-offset-1 forced-colors:focus-visible:outline-solid',
        )}
      />
    </aside>
  )
  return slot ? createPortal(panel, slot) : panel
}
