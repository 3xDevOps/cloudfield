import { ChevronsUpDown } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CountBadge } from '@/components/ui/count-badge'
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuLabel,
  MenuRadioGroup,
  MenuRadioItem,
  MenuSeparator,
  MenuTrigger,
} from '@/components/ui/menu'
import { crumbLook } from '@/components/ui/pane-header'
import { WorkspaceIcon } from '@/components/ui/workspace-icon'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useCapability, useNeedsYouByWorkspace } from '@/store/hooks'

function needsYouLabel(count: number): string {
  return `${count} ${count === 1 ? 'session needs' : 'sessions need'} you`
}

/**
 * `needsYou` replaces the dashboard's own per-workspace counts, as the phone's More sheet does with the server's.
 * As a toolbar crumb it is quiet and leaves the count to the sidebar and the Needs you tab.
 */
export function WorkspaceSwitcher({ needsYou, crumb = false, className }: { needsYou?: Record<string, number>; crumb?: boolean; className?: string } = {}) {
  const workspaces = useStore((s) => s.workspaces)
  const active = useStore((s) => s.activeWorkspace)
  const setActiveWorkspace = useStore((s) => s.setActiveWorkspace)
  const navigate = useStore((s) => s.navigate)
  const caps = useCapability()
  const own = useNeedsYouByWorkspace()
  const counts = needsYou ?? own
  const list = Object.values(workspaces).sort((a, b) => a.name.localeCompare(b.name))
  const current = workspaces[active]
  const total = counts[active] ?? 0

  const name = (
    <>
      <WorkspaceIcon name={current?.name} />
      <span className={cn('min-w-0 truncate text-left', !crumb && 'font-semibold text-text')}>{current?.name ?? 'No workspace'}</span>
    </>
  )
  const badge = !crumb && total > 0 && (
    <CountBadge tone="needs-you" role="img" aria-label={needsYouLabel(total)}>{total}</CountBadge>
  )

  if (list.length <= 1 && !caps.hasMethod('workspace.list')) {
    return (
      <div className={cn('flex h-(--row-height) min-w-0 flex-1 items-center gap-2 px-1.5 text-ui', crumb && 'h-7 max-w-40 flex-initial gap-1.5 text-icon-faint', className)}>
        {name}
        {badge}
      </div>
    )
  }

  return (
    <Menu>
      <MenuTrigger asChild>
        <Button
          variant="ghost"
          size={crumb ? 'sm' : undefined}
          hint={crumb ? current?.name : undefined}
          aria-label={crumb ? undefined : `Workspace: ${current?.name ?? 'none'}${total > 0 ? `, ${needsYouLabel(total)}` : ''}`}
          className={cn(crumb ? cn(crumbLook, 'min-w-0 gap-1.5') : 'h-(--row-height) min-w-0 flex-1 justify-start gap-2 px-1.5 hover:not-aria-disabled:bg-hover-chrome', className)}
        >
          {name}
          {badge}
          <ChevronsUpDown className={cn('size-3', !crumb && 'ml-auto')} />
        </Button>
      </MenuTrigger>
      <MenuContent align="start" className="w-64">
        {list.length > 1 && (
          <>
            <MenuLabel>Workspaces</MenuLabel>
            <MenuRadioGroup value={active} onValueChange={setActiveWorkspace}>
              {list.map((workspace) => {
                const count = counts[workspace.id] ?? 0
                return (
                  <MenuRadioItem
                    key={workspace.id}
                    value={workspace.id}
                    aria-label={count > 0 ? `${workspace.name}, ${needsYouLabel(count)}` : workspace.name}
                  >
                    <WorkspaceIcon name={workspace.name} />
                    <span className="min-w-0 flex-1 truncate">{workspace.name}</span>
                    {count > 0 && <CountBadge tone="needs-you" aria-hidden>{count}</CountBadge>}
                  </MenuRadioItem>
                )
              })}
            </MenuRadioGroup>
            <MenuItem onSelect={() => navigate('overview')}>
              <WorkspaceIcon all />
              All workspaces
            </MenuItem>
            <MenuSeparator />
          </>
        )}
        {caps.hasMethod('workspace.list') && (
          <MenuItem onSelect={() => navigate('workspaces')}>Manage workspaces</MenuItem>
        )}
        {current && (
          <MenuItem onSelect={() => navigate('workspace', { workspaceId: current.id })}>Workspace settings</MenuItem>
        )}
      </MenuContent>
    </Menu>
  )
}
