import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { AssistantButton } from '@/components/assistant/button'
import { PanelLeft, Search } from '@/components/icons'
import { OwnerFilter } from '@/components/owner-filter'
import { focusView } from '@/components/shell/center-view'
import { NewSessionButton, ResumeDraftButton } from '@/components/shell/new-run-button'
import { AccountMenu, SidebarFooter, UpdateNotice } from '@/components/shell/sidebar-footer'
import { runRowSelector, SidebarRuns } from '@/components/shell/sidebar-runs'
import { WaitingLaunches } from '@/components/waiting-launch'
import { WorkspaceSwitcher } from '@/components/shell/workspace-switcher'
import { Button } from '@/components/ui/button'
import { CountBadge } from '@/components/ui/count-badge'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { Kbd } from '@/components/ui/kbd'
import { useIsMobile } from '@/lib/breakpoints'
import { prefersReducedMotion, useDrag } from '@/lib/hooks'
import { isPress, shortcutLabel, useKeybindings } from '@/lib/keybindings'
import { splitterTarget } from '@/lib/keys'
import { type Motion, play } from '@/lib/motion'
import { surfaces } from '@/lib/surfaces'
import { cn } from '@/lib/utils'
import { askingByWorkspace, useAttention } from '@/routes/needs-you/attention'
import { useReviewCount } from '@/routes/review/queue'
import { isRunRoute } from '@/routes/run/views'
import { useStore } from '@/store'
import { ownerFilterOf, useCapability } from '@/store/hooks'
import { sidebarGroups, stateContextOf } from '@/store/selectors'
import { maxSidebarWidth, minSidebarWidth } from '@/store/ui'

function moveRowFocus(step: 1 | -1) {
  const rows = [...document.querySelectorAll<HTMLElement>(runRowSelector)]
  if (rows.length === 0) return
  const focused = rows.indexOf(document.activeElement as HTMLElement)
  const index = focused === -1 ? rows.findIndex((row) => row.getAttribute('aria-current') === 'page') : focused
  const next = index === -1 ? (step === 1 ? 0 : rows.length - 1) : Math.min(rows.length - 1, Math.max(0, index + step))
  rows[next]?.focus()
}

function openNextNeedsYou() {
  const s = useStore.getState()
  const ctx = stateContextOf(s, Date.now())
  const waiting = sidebarGroups({ workspace: s.activeWorkspace, owner: ownerFilterOf(s), ctx })
    .find((group) => group.key === 'needs-you')
    ?.runs.flatMap((tree) => [tree, ...tree.children])
    .filter((row) => row.needsYou) ?? []
  if (waiting.length === 0) return
  const current = waiting.findIndex((row) => {
    return isRunRoute(s.route, row.run.id)
  })
  const next = waiting[(current + 1) % waiting.length]!
  s.navigate('run', { runId: next.run.id })
}

export function Sidebar() {
  const mobile = useIsMobile()
  const collapsed = useStore((s) => s.sidebarCollapsed)
  const toggleSidebar = useStore((s) => s.toggleSidebar)
  const drawerOpen = useStore((s) => s.sidebarDrawerOpen)
  const setDrawerOpen = useStore((s) => s.setSidebarDrawerOpen)
  const toggle = useCallback(() => {
    if (mobile) setDrawerOpen(!useStore.getState().sidebarDrawerOpen)
    else toggleSidebar()
  }, [mobile, setDrawerOpen, toggleSidebar])
  // Kept while it glides shut. Once someone hides or shows it, it glides; on load it is simply there.
  const [present, setPresent] = useState(!collapsed)
  if (!collapsed && !present) setPresent(true)
  const [seen, setSeen] = useState(collapsed)
  const [toggled, setToggled] = useState(false)
  if (seen !== collapsed) {
    setSeen(collapsed)
    setToggled(true)
  }

  // Hiding or showing the sidebar removes the control that did it, so its
  // counterpart takes the focus that fell to the body.
  const shown = useRef(collapsed)
  useEffect(() => {
    if (shown.current === collapsed) return
    shown.current = collapsed
    if (document.activeElement && document.activeElement !== document.body && !document.getElementById('sidebar')?.contains(document.activeElement)) return
    const target = collapsed
      ? document.querySelector<HTMLElement>('main [aria-label="Show sidebar"]')
      : document.getElementById('sidebar-hide')
    target?.focus()
  }, [collapsed])

  useKeybindings('global', {
    sidebar: (event) => {
      event.preventDefault()
      toggle()
    },
    'row-next': () => moveRowFocus(1),
    'row-previous': () => moveRowFocus(-1),
    'next-needs-you': openNextNeedsYou,
  })

  useEffect(() => {
    if (!mobile) setDrawerOpen(false)
  }, [mobile, setDrawerOpen])

  // Any navigation lands in the view the drawer covers, so the route closes it.
  const route = useStore((s) => s.route)
  const lastRoute = useRef(route)
  const closedByRoute = useRef(false)
  const opener = useRef<HTMLElement | null>(null)
  useEffect(() => {
    if (lastRoute.current === route) return
    lastRoute.current = route
    if (!useStore.getState().sidebarDrawerOpen) return
    closedByRoute.current = true
    setDrawerOpen(false)
  }, [route, setDrawerOpen])

  if (mobile) {
    return (
      <Dialog open={drawerOpen} onOpenChange={setDrawerOpen}>
        <DialogContent
          id="sidebar-drawer"
          variant="bottom"
          aria-describedby={undefined}
          className="pr-[calc(1rem+env(safe-area-inset-right))] pl-[calc(1rem+env(safe-area-inset-left))]"
          onOpenAutoFocus={() => {
            opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
          }}
          onCloseAutoFocus={(event) => {
            event.preventDefault()
            if (closedByRoute.current) focusView()
            else (opener.current?.isConnected ? opener.current : document.getElementById('sidebar-drawer-trigger'))?.focus()
            closedByRoute.current = false
          }}
          // A dialog stands the global keys down inside itself, so the
          // drawer answers the key that toggles it.
          onKeyDown={(event) => {
            if (!isPress(event.nativeEvent, 'sidebar')) return
            event.preventDefault()
            setDrawerOpen(false)
          }}
        >
          <DialogTitle className="sr-only">More</DialogTitle>
          <MoreContent />
        </DialogContent>
      </Dialog>
    )
  }

  if (!present) return null
  return <DesktopSidebar hidden={collapsed} glide={toggled} onHide={toggle} onHidden={() => setPresent(false)} />
}

const glide: Motion = { duration: '--duration-glide', easing: '--ease-glide' }

function DesktopSidebar({ hidden, glide: glides, onHide, onHidden }: {
  hidden: boolean
  /** Shown or hidden by a person, so its width glides. */
  glide: boolean
  onHide: () => void
  onHidden: () => void
}) {
  const width = useStore((s) => Math.min(maxSidebarWidth, Math.max(minSidebarWidth, s.sidebarWidth)))
  const setSidebarWidth = useStore((s) => s.setSidebarWidth)
  const beginDrag = useDrag()
  const box = useRef<HTMLDivElement>(null)
  const [gliding, setGliding] = useState(false)
  const done = useRef(onHidden)
  done.current = onHidden

  useLayoutEffect(() => {
    const element = box.current
    if (!element || (!hidden && !glides)) return
    if (prefersReducedMotion()) {
      if (hidden) done.current()
      return
    }
    const from = `${element.offsetWidth}px`
    const animation = play(element, [{ width: hidden ? from : '0px' }, { width: hidden ? '0px' : from }], glide, { fill: hidden ? 'forwards' : 'none' })
    setGliding(true)
    animation.finished.then(() => {
      setGliding(false)
      if (hidden) done.current()
    }, () => {})
    return () => animation.cancel()
  }, [hidden, glides])

  const startResize = (event: React.PointerEvent) => {
    event.preventDefault()
    const startX = event.clientX
    const drag = beginDrag()
    const move = (ev: PointerEvent) => setSidebarWidth(width + ev.clientX - startX)
    window.addEventListener('pointermove', move, { signal: drag.signal })
    for (const end of ['pointerup', 'pointercancel']) {
      window.addEventListener(end, () => drag.abort(), { signal: drag.signal })
    }
  }

  const resizeKey = (event: React.KeyboardEvent) => {
    if (event.key === 'Enter') {
      event.preventDefault()
      onHide()
      return
    }
    const next = splitterTarget(event.key, {
      value: width,
      min: minSidebarWidth,
      max: maxSidebarWidth,
      grow: 'ArrowRight',
      shrink: 'ArrowLeft',
    })
    if (next === null) return
    event.preventDefault()
    setSidebarWidth(next)
  }

  return (
    <div
      ref={box}
      id="sidebar"
      style={{ width }}
      inert={hidden}
      // Clipped only while it glides: the Launch again preview slides out past its edge.
      className={cn('relative flex h-full shrink-0 flex-col bg-chrome pl-[env(safe-area-inset-left)]', gliding && 'overflow-hidden')}
    >
      <div style={{ width }} className="flex min-h-0 flex-1 flex-col px-2.5 pb-2">
        <SidebarContent onHide={onHide} />
      </div>
      <div
        role="separator"
        aria-orientation="vertical"
        aria-label="Resize sidebar"
        aria-controls="sidebar"
        aria-valuenow={Math.round(width)}
        aria-valuemin={minSidebarWidth}
        aria-valuemax={maxSidebarWidth}
        tabIndex={0}
        onPointerDown={startResize}
        onKeyDown={resizeKey}
        className={cn(
          // Without `touch-none` the browser claims a touch drag as a pan
          // and cancels the pointer stream this listens to.
          'absolute inset-y-0 -right-1 z-10 w-2.25 cursor-col-resize touch-none outline-none coarse:-right-3 coarse:w-6',
          'after:absolute after:inset-y-0 after:left-1/2 after:w-0.75 after:-translate-x-1/2 after:rounded-full after:transition-colors after:duration-hover',
          'hover:after:bg-accent focus-visible:after:bg-accent active:after:bg-accent motion-reduce:after:transition-none',
          // Forced colours repaint the line's fill, so focus shows as an outline there.
          'forced-colors:focus-visible:outline-1 forced-colors:focus-visible:-outline-offset-1 forced-colors:focus-visible:outline-solid',
        )}
      />
    </div>
  )
}

function SidebarContent({ onHide }: { onHide: () => void }) {
  return (
    <nav aria-label="Cloudfield" className="flex min-h-0 flex-1 flex-col">
      <div className="-mx-0.5 flex h-(--toolbar-height) shrink-0 items-center gap-1">
        <WorkspaceSwitcher />
        <Button
          id="sidebar-hide"
          variant="ghost"
          size="icon"
          label="Hide sidebar"
          hint={`Hide sidebar / ${shortcutLabel('sidebar')}`}
          onClick={onHide}
        >
          <PanelLeft />
        </Button>
      </div>
      <SearchButton />
      <div className="mt-2 mb-2.5 flex shrink-0 items-center gap-1.5 empty:hidden">
        <NewSessionButton />
        <AssistantButton variant="secondary" className="size-(--row-height)" />
      </div>
      <ResumeDraftButton className="-mt-1 mb-2.5" />
      <WaitingLaunches narrow />
      <div className="mt-1.5 flex h-8 shrink-0 items-center justify-between gap-2 pl-1.5">
        <p className="truncate text-eyebrow text-icon-faint">Sessions</p>
        <OwnerFilter className="-mr-0.5 max-w-[60%]" />
      </div>
      <SidebarRuns />
      <UpdateNotice />
      <SidebarFooter />
    </nav>
  )
}

function SearchButton() {
  const togglePalette = useStore((s) => s.togglePalette)
  return (
    <Button
      variant="ghost"
      hint={`Search / ${shortcutLabel('palette')}`}
      onClick={() => togglePalette(true)}
      className="h-(--row-height) w-full shrink-0 justify-start gap-2 bg-canvas pr-1.5 pl-2.25 font-normal text-icon-faint shadow-thumb hover:not-aria-disabled:bg-canvas hover:not-aria-disabled:text-muted forced-colors:outline-1 forced-colors:outline-solid"
    >
      <Search className="text-current" />
      <span className="truncate">Search</span>
      <Kbd aria-hidden className="ml-auto coarse:hidden">{shortcutLabel('palette')}</Kbd>
    </Button>
  )
}

/** On a phone the tab bar carries Needs you, sessions, launch and the assistant; More holds every other page, as tiles. */
function MoreContent() {
  const cap = useCapability()
  const items = useAttention((s) => s.items)
  const needsYou = useMemo(() => askingByWorkspace(items), [items])
  const reviewing = useReviewCount()
  const current = useStore((s) => s.route.name)
  const navigate = useStore((s) => s.navigate)
  const list = surfaces(cap).filter((surface) => surface.place === 'nav' || surface.place === 'admin')
  return (
    <nav aria-label="More" className="flex min-h-0 min-w-0 flex-col gap-3">
      <div className="flex min-w-0 shrink-0 items-center pr-10">
        <WorkspaceSwitcher needsYou={needsYou} />
      </div>
      <SearchButton />
      <ul className="grid min-h-0 grid-cols-2 gap-2 overflow-y-auto">
        {list.map(({ name, label, Icon, tabs }) => {
          const selected = current === name || !!tabs?.includes(current)
          const count = name === 'review' ? reviewing : 0
          return (
            <li key={name} className="min-w-0">
              <Button
                variant="secondary"
                aria-current={selected ? 'page' : undefined}
                aria-label={count > 0 ? `${label}, ${count} to review` : undefined}
                onClick={() => navigate(name)}
                className="h-13 w-full justify-start gap-2.5 px-3 aria-[current=page]:bg-chosen aria-[current=page]:shadow-chosen aria-[current=page]:hover:not-aria-disabled:bg-chosen coarse:h-13 [&>svg]:size-4 [&>svg]:text-muted"
              >
                <Icon />
                <span className="line-clamp-2 text-left whitespace-normal">{label}</span>
                {count > 0 && <span className="ml-auto flex rounded-full bg-soft"><CountBadge tone="done" aria-hidden>{count}</CountBadge></span>}
              </Button>
            </li>
          )
        })}
      </ul>
      <UpdateNotice />
      <div className="flex shrink-0 border-t border-seam pt-1.5">
        <AccountMenu />
      </div>
    </nav>
  )
}
