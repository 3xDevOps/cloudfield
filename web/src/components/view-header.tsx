import type { ReactNode } from 'react'
import { Search } from '@/components/icons'
import { ConnectionLine, connectionLabel, useConnectionProblem } from '@/components/shell/connection'
import { StatusPill } from '@/components/shell/status-pill'
import { WorkspaceSwitcher } from '@/components/shell/workspace-switcher'
import { Button } from '@/components/ui/button'
import { type Crumb, PaneHeader } from '@/components/ui/pane-header'
import { useIsMobile } from '@/lib/breakpoints'
import { useStore } from '@/store'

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
  const ownHead = useStore((s) => phonePageHeads.has(s.route.name))
  const collapsed = useStore((s) => s.sidebarCollapsed)
  const toggleSidebar = useStore((s) => s.toggleSidebar)
  const togglePalette = useStore((s) => s.togglePalette)
  const problem = useConnectionProblem()
  if (mobile && ownHead) {
    return (
      <header className="shrink-0">
        <div className="flex h-13 items-center gap-1 pr-1 pl-2">
          <WorkspaceSwitcher className="mr-auto flex-initial" />
          <StatusPill compact urgent />
          <Button variant="ghost" size="icon" label="Search" onClick={() => togglePalette(true)}>
            <Search />
          </Button>
          {actions}
        </div>
        <div className="flex flex-wrap items-center gap-2 pr-3 pb-2 pl-3.5">
          <h1 tabIndex={-1} className="min-w-0 flex-auto truncate text-page-title text-text outline-none">
            {title}
          </h1>
          {titleAdornment}
        </div>
      </header>
    )
  }
  if (mobile && !titleAdornment && !actions) {
    return (
      <h1 tabIndex={-1} className="sr-only">
        {title}
      </h1>
    )
  }
  const stateLine = !mobile && problem && problem !== connectionLabel.reconnecting
    ? <ConnectionLine />
    : !mobile && (typeof subtitle === 'string' ? <span className="truncate">{subtitle}</span> : subtitle)
  return (
    <PaneHeader
      // On a phone the row holds only the view switch and the actions, whose 44px touch targets need room above and below.
      className={mobile ? 'h-13' : undefined}
      title={mobile ? <span className="sr-only">{title}</span> : title}
      parents={mobile ? undefined : parents}
      stateLine={stateLine || undefined}
      viewSwitch={titleAdornment}
      actions={actions}
      actionsLabel={`${title} actions`}
      status={!mobile && <StatusPill />}
      onOpenSidebar={!mobile && collapsed ? toggleSidebar : undefined}
    />
  )
}
