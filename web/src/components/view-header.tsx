import type { ReactNode } from 'react'
import { Search } from '@/components/icons'
import { ConnectionLine, connectionLabel, useConnectionProblem } from '@/components/shell/connection'
import { StatusPill } from '@/components/shell/status-pill'
import { WorkspaceSwitcher } from '@/components/shell/workspace-switcher'
import { Button } from '@/components/ui/button'
import { type Crumb, PaneHeader } from '@/components/ui/pane-header'
import { useIsMobile } from '@/lib/breakpoints'
import { useStore } from '@/store'
import { usePageRoute } from '@/store/hooks'

/** Pages that draw the phone page head themselves: the workspace, Search and the page's actions over the title. */
export const phonePageHeads = new Set(['board', 'sessions'])

/**
 * The header every non-run view draws: a `PaneHeader` that carries the
 * connection problem on desktop and the sidebar opener while it is hidden.
 * On a phone the top bar already shows the title, so the heading is kept
 * for screen readers and focus only, unless the page draws its own head.
 */
export function ViewHeader({
  title,
  parents,
  titleAdornment,
  subtitle,
  actions,
}: {
  title: string
  /** The crumbs before the title, nearest the root first. */
  parents?: Crumb[]
  titleAdornment?: ReactNode
  subtitle?: ReactNode
  actions?: ReactNode
}) {
  const mobile = useIsMobile()
  const ownHead = usePageRoute((route) => phonePageHeads.has(route.name))
  const collapsed = useStore((s) => s.sidebarCollapsed)
  const toggleSidebar = useStore((s) => s.toggleSidebar)
  const togglePalette = useStore((s) => s.togglePalette)
  const problem = useConnectionProblem()
  if (mobile && ownHead) {
    return (
      <header className="shrink-0">
        {/* Under 400px the owner filter keeps its icon or avatar and gives its name's room to the workspace's. */}
        <div className="flex h-13 items-center gap-1 pr-1 pl-2 max-[399px]:[&_[data-slot=owner-name]]:sr-only">
          <WorkspaceSwitcher className="mr-auto flex-initial" />
          <StatusPill compact urgent />
          <Button variant="ghost" size="icon" label="Search" onClick={() => togglePalette(true)}>
            <Search />
          </Button>
          {actions}
        </div>
        <div data-flow className="flex flex-wrap items-center gap-2 pr-3 pb-2 pl-3.5">
          <h1 tabIndex={-1} className="min-w-0 flex-auto truncate text-page-title text-text outline-none">
            {title}
          </h1>
          {titleAdornment}
        </div>
      </header>
    )
  }
  const heading = <h1 tabIndex={-1} className="sr-only">{title}</h1>
  if (mobile && !titleAdornment && !actions) return heading
  if (mobile) {
    // The top bar names the page, so this row holds the view switch and the actions, on the content's side edges;
    // their 44px touch targets need room above and below.
    return (
      <header data-slot="pane-header" className="flex h-13 shrink-0 items-center gap-1.5 bg-canvas px-4 sm:px-6">
        {heading}
        {titleAdornment}
        {actions && (
          <div role="toolbar" aria-label={`${title} actions`} className="ml-auto flex shrink-0 items-center gap-1.5">
            {actions}
          </div>
        )}
      </header>
    )
  }
  const stateLine = problem && problem !== connectionLabel.reconnecting
    ? <ConnectionLine />
    : typeof subtitle === 'string' ? <span className="truncate">{subtitle}</span> : subtitle
  return (
    <PaneHeader
      title={title}
      parents={parents}
      stateLine={stateLine || undefined}
      viewSwitch={titleAdornment}
      actions={actions}
      actionsLabel={`${title} actions`}
      status={<StatusPill />}
      onOpenSidebar={collapsed ? toggleSidebar : undefined}
    />
  )
}
