import { type ReactNode, useEffect, useMemo, useRef } from 'react'
import { Bell, Search } from '@/components/icons'
import { AssistantButton } from '@/components/assistant/button'
import { ConnectionLine } from '@/components/shell/connection'
import { NewSessionButton } from '@/components/shell/new-run-button'
import { AccountMenu } from '@/components/shell/sidebar-footer'
import { StatusPill } from '@/components/shell/status-pill'
import { desktopBridge, WindowControls } from '@/components/shell/window-bar'
import { Button } from '@/components/ui/button'
import { CountBadge } from '@/components/ui/count-badge'
import { FadeStrip } from '@/components/ui/fade-strip'
import { SlidingIndicator } from '@/components/ui/sliding-indicator'
import { phonePageHeads } from '@/components/view-header'
import { useIsMobile } from '@/lib/breakpoints'
import { surfaces } from '@/lib/surfaces'
import { cn, focusRingInset } from '@/lib/utils'
import { releaseOf } from '@/lib/version'
import { useAttentionSupported, useWaitingCards } from '@/routes/needs-you/attention'
import { useReviewCount } from '@/routes/review/queue'
import { useStore } from '@/store'
import { useCapability, useSidebarGroups } from '@/store/hooks'

const titles: Record<string, string> = {
  overview: 'All workspaces',
  'needs-you': 'Needs you',
  launch: 'New session',
}

/** Without `navigation` it is the bar of the screens outside the app: `leading` and `trailing` hold their own controls. */
export function TopBar({ navigation = true, leading, trailing }: { navigation?: boolean; leading?: ReactNode; trailing?: ReactNode }) {
  const desktop = desktopBridge()
  const mobile = useIsMobile()
  const tabs = navigation && !mobile
  const collapsed = useStore((s) => s.sidebarCollapsed)
  const version = useStore((s) => s.info?.server_version)
  const pageHead = useStore((s) => phonePageHeads.has(s.route.name))

  return (
    <header className={cn('shrink-0 bg-chrome pt-[var(--safe-top)] pr-[env(safe-area-inset-right)] pl-[env(safe-area-inset-left)]', navigation && mobile && !pageHead && 'border-b border-seam')}>
      {(!navigation || !mobile || desktop) && (
        <div
          onContextMenu={desktop?.controls?.showMenu && ((event) => {
            if ((event.target as HTMLElement).closest('button, a')) return
            event.preventDefault()
            desktop.controls?.showMenu?.(event.clientX, event.clientY)
          })}
          className={cn(
            'flex h-(--top-bar-height) items-center gap-2 pr-2.5 pl-1.5',
            desktop && 'select-none [-webkit-app-region:drag] [&_button]:[-webkit-app-region:no-drag]',
            desktop?.platform === 'darwin' && 'pl-20',
          )}
        >
          {tabs ? <PageTabs /> : <>{leading}<span className="flex-1" />{trailing}</>}
          {tabs && collapsed && (
            <div className="flex shrink-0 items-center gap-1.5">
              <NewSessionButton compact />
              <AssistantButton variant="secondary" />
            </div>
          )}
          <div className="flex shrink-0 items-center gap-1.75">
            <img src="/cloudfield-mark.svg" alt="Cloudfield" width={18} height={18} className="hidden dark:block" />
            <img src="/cloudfield-mark-for-light-backgrounds.svg" alt="Cloudfield" width={18} height={18} className="dark:hidden" />
            {version && <span title={version} className="max-w-28 truncate text-ui-xs text-icon-faint tabular-nums [-webkit-app-region:no-drag]">{releaseOf(version) ?? 'dev'}</span>}
          </div>
          {tabs && collapsed && <AccountMenu compact />}
          <WindowControls />
        </div>
      )}
      {navigation && mobile && <PhoneToolbar />}
    </header>
  )
}

/** The count Needs you carries: the sidebar's Needs you group, so the two never disagree, and the cards, which are not sessions. */
function useNeedsYouCount(): number {
  const sessions = useSidebarGroups().find((group) => group.key === 'needs-you')?.count ?? 0
  return sessions + useWaitingCards()
}

function PageTabs() {
  const cap = useCapability()
  const attention = useAttentionSupported()
  const waiting = useNeedsYouCount()
  const reviewing = useReviewCount()
  const current = useStore((s) => s.route.name)
  const navigate = useStore((s) => s.navigate)
  const list = useMemo(() => {
    const [home, ...rest] = surfaces(cap).filter((surface) => surface.place === 'nav')
    return attention ? [home!, { name: 'needs-you', label: 'Needs you', Icon: Bell, tabs: undefined }, ...rest] : [home!, ...rest]
  }, [cap, attention])
  const active = list.find(({ name, tabs }) => current === name || tabs?.includes(current))?.name
  const nav = useRef<HTMLElement>(null)
  // Tabs and the top bar's buttons arrive after the first paint, so the current tab comes back into view on each resize.
  useEffect(() => {
    const el = nav.current
    if (!el?.parentElement) return
    const observer = new ResizeObserver(() => el.querySelector(`[data-indicator-key="${active}"]`)?.scrollIntoView({ block: 'nearest', inline: 'nearest' }))
    observer.observe(el)
    observer.observe(el.parentElement)
    return () => observer.disconnect()
  }, [active])

  return (
    <FadeStrip className="h-full">
      <nav ref={nav} aria-label="Main navigation" className="relative flex h-full w-max items-center">
        <SlidingIndicator activeKey={active} className="rounded-control bg-chosen shadow-chosen" />
        <ul className="flex items-center gap-0.5">
          {list.map(({ name, label, Icon }) => {
            const selected = name === active
            const count = name === 'needs-you' ? waiting : name === 'review' ? reviewing : 0
            return (
              <li key={name} data-indicator-key={name} className="relative">
                <Button
                  variant="ghost"
                  size="sm"
                  aria-current={selected ? 'page' : undefined}
                  aria-label={count > 0 ? `${label}, ${count} ${name === 'review' ? 'to review' : 'waiting'}` : undefined}
                  // Needs you keeps the view it is on, such as Past questions.
                  onClick={() => !(name === 'needs-you' && current === name) && navigate(name)}
                  className={cn(
                    focusRingInset,
                    'gap-1.75 px-2.5 font-normal [&>svg]:size-3.5',
                    selected ? 'text-text hover:not-aria-disabled:bg-transparent' : 'hover:not-aria-disabled:bg-hover-chrome',
                  )}
                >
                  <Icon className={selected ? 'text-text' : undefined} />
                  {label}
                  {count > 0 && (
                    // A tone's tint is measured over chrome; on the chosen fill it needs that base under it.
                    <span className={cn('-mr-1 flex rounded-full', selected && 'bg-chrome')}>
                      <CountBadge tone={name === 'review' ? 'done' : 'needs-you'} aria-hidden>{count}</CountBadge>
                    </span>
                  )}
                </Button>
              </li>
            )
          })}
        </ul>
      </nav>
    </FadeStrip>
  )
}

// Pages that span every workspace name none.
const serverWide = new Set(['members', 'workspaces', 'settings'])

function PhoneToolbar() {
  const cap = useCapability()
  const route = useStore((s) => s.route)
  const workspace = useStore((s) => (s.route.name === 'workspace' ? s.workspaces[s.route.params.workspaceId ?? ''] : undefined))
  const togglePalette = useStore((s) => s.togglePalette)
  const activeWorkspace = useStore((s) => (Object.keys(s.workspaces).length > 1 ? s.workspaces[s.activeWorkspace]?.name : undefined))
  const title = workspace?.name ?? titles[route.name] ?? surfaces({ ...cap, linearConnected: true }).find((surface) => surface.name === route.name)?.label ?? 'Cloudfield'

  if (phonePageHeads.has(route.name)) return <ConnectionLine className="px-3 py-1.5" />
  return (
    <>
      <div className="flex h-(--top-bar-height) items-center gap-1 pr-1 pl-3">
        <p className="flex min-w-0 flex-1 items-baseline gap-2 text-ui">
          <span className="truncate font-medium text-text">{title}</span>
          {activeWorkspace && activeWorkspace !== title && !serverWide.has(route.name) && <span className="truncate text-ui-sm text-muted">{activeWorkspace}</span>}
        </p>
        <StatusPill compact />
        <Button variant="ghost" size="icon" label="Search" onClick={() => togglePalette(true)}>
          <Search />
        </Button>
      </div>
      <ConnectionLine className="px-3 pb-1.5" />
    </>
  )
}
