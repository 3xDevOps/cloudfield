import { toast } from 'sonner'
import { ArrowUpCircle, ChevronsUpDown, Keyboard, Plus, Server, User } from '@/components/icons'
import { useConnectionPresence, useConnectionWord } from '@/components/shell/connection'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuLabel,
  MenuRadioGroup,
  MenuRadioItem,
  MenuSeparator,
  MenuSub,
  MenuSubContent,
  MenuSubTrigger,
  MenuTrigger,
} from '@/components/ui/menu'
import { useCheckForUpdates, useUpdateNotice } from '@/components/update-banner'
import { api, type Api } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { surfaces } from '@/lib/surfaces'
import { cn } from '@/lib/utils'
import { releaseOf } from '@/lib/version'
import { message } from '@/lib/format'
import { savedServers, switchServer } from '@/lib/saved-servers'
import { TeamSummary } from '@/routes/team/budget'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import type { Theme } from '@/store/ui'

const themes: { value: Theme; label: string }[] = [
  { value: 'dark', label: 'Dark' },
  { value: 'light', label: 'Light' },
  { value: 'system', label: 'System' },
]

export function UpdateNotice() {
  const notice = useUpdateNotice()
  const open = useStore((s) => s.setUpdatesOpen)
  if (!notice) return null
  return (
    <p role="status" title={notice.title ?? notice.text} className="flex min-w-0 items-baseline gap-1 px-1.5 pt-1.5 text-ui-sm text-muted">
      {/* The tooltip is hover only: a screen reader reads the whole sentence instead. */}
      <span aria-hidden={notice.title ? true : undefined} className="min-w-0 truncate">{notice.text}</span>
      {notice.title && <span className="sr-only">{notice.title}</span>}
      {notice.action && (
        <span className="shrink-0">
          {'/ '}
          <Button variant="link" onClick={() => open(true)}>{notice.label ?? 'Update'}</Button>
        </span>
      )}
    </p>
  )
}

export function SidebarFooter({ client = api }: { client?: Api }) {
  const cap = useCapability()
  const current = useStore((s) => s.route.name)
  const navigate = useStore((s) => s.navigate)
  const pages = surfaces(cap).filter((surface) => surface.name === 'members' || surface.name === 'settings')
  return (
    <div className="mt-1.5 flex h-10 shrink-0 items-center gap-0.5 border-t border-seam pt-1.5">
      <AccountMenu client={client} />
      {pages.map(({ name, label, Icon }) => (
        <Button
          key={name}
          variant="ghost"
          size="icon"
          label={label}
          aria-current={current === name ? 'page' : undefined}
          onClick={() => navigate(name)}
        >
          <Icon />
        </Button>
      ))}
    </div>
  )
}

/**
 * Your account and its menu. `compact` is the top bar's avatar while the sidebar is hidden, whose menu carries
 * Members and Settings in place of the sidebar's buttons.
 */
export function AccountMenu({ compact = false, client = api }: { compact?: boolean; client?: Api }) {
  const self = useStore((s) => s.info?.member)
  const color = useStore((s) => (s.info ? s.members[s.info.member.id]?.color : undefined))
  const version = useStore((s) => s.info?.server_version)
  const theme = useStore((s) => s.theme)
  const setTheme = useStore((s) => s.setTheme)
  const openShortcuts = useStore((s) => s.setShortcutsOpen)
  const checkForUpdates = useCheckForUpdates()
  const mobile = useIsMobile()
  const openProfile = useStore((s) => s.setProfileOpen)
  const name = self?.display_name ?? 'Not connected'
  const word = useConnectionWord()
  const presence = useConnectionPresence()
  const caps = useCapability()
  const navigate = useStore((s) => s.navigate)
  const servers = savedServers(useStore((s) => s.linkStatus))
  const active = servers.find((server) => server.active)
  const shown = caps.hasLocal('link.switch') ? active : undefined
  const pages = compact ? surfaces(caps).filter((surface) => surface.name === 'members' || surface.name === 'settings') : []

  const switchTo = (name: string) => {
    const target = servers.find((server) => server.name === name)
    if (!target || target.active) return
    toast.promise(switchServer(client, name), { loading: `Switching to ${target.label}…`, error: message })
  }

  const themeItems = (
    <MenuRadioGroup value={theme} onValueChange={(value) => setTheme(value as Theme)}>
      {themes.map(({ value, label }) => (
        <MenuRadioItem key={value} value={value}>{label}</MenuRadioItem>
      ))}
    </MenuRadioGroup>
  )

  const face = (size: string) => self ? (
    <Avatar name={name} color={color} presence={presence} size="header" className={size} />
  ) : (
    <span aria-hidden className={cn('grid shrink-0 place-items-center rounded-full border-[1.5px] border-seam text-muted', size)}>
      <User className="size-3" />
    </span>
  )
  const label = shown ? `${name}, server ${shown.label}, ${word}` : `${name}, ${word}`

  return (
    <Menu>
      <MenuTrigger asChild>
        {compact ? (
          <Button variant="ghost" size="icon" label={label} hint={word}>
            {face('size-5.5')}
          </Button>
        ) : (
          <Button
            variant="ghost"
            hint={word}
            aria-label={label}
            className="h-8.5 min-w-0 flex-1 justify-start gap-2.25 px-1.5 text-text"
          >
            {face('size-5.5')}
            <span className="min-w-0 truncate">{name}</span>
            {shown && <span className="min-w-0 shrink-[4] truncate text-ui-sm text-muted">{shown.label}</span>}
            <ChevronsUpDown className="ml-auto size-3 shrink-0 text-icon-faint" />
          </Button>
        )}
      </MenuTrigger>
      <MenuContent side={compact ? 'bottom' : 'top'} align={compact ? 'end' : 'start'} className={mobile ? undefined : 'w-66'}>
        <div className="flex min-w-0 items-center gap-2.5 px-2.25 py-2">
          {face('size-7.5')}
          <span className="flex min-w-0 flex-col">
            <span className="truncate font-medium text-text">{name}</span>
            <span className="truncate text-ui-sm text-muted">{shown ? `${shown.label} / ${word}` : word}</span>
          </span>
        </div>
        <MenuSeparator />
        {self && (
          <MenuItem onSelect={() => openProfile(true)}>
            <User />
            Profile
          </MenuItem>
        )}
        {pages.map(({ name, label, Icon }) => (
          <MenuItem key={name} onSelect={() => navigate(name)}>
            <Icon />
            {label}
          </MenuItem>
        ))}
        <MenuItem onSelect={() => openShortcuts(true)}>
          <Keyboard />
          Keyboard shortcuts
        </MenuItem>
        {mobile ? (
          <>
            <MenuLabel>Theme</MenuLabel>
            {themeItems}
          </>
        ) : (
          <MenuSub>
            <MenuSubTrigger>Theme</MenuSubTrigger>
            <MenuSubContent>{themeItems}</MenuSubContent>
          </MenuSub>
        )}
        <MenuItem className="whitespace-nowrap" onSelect={checkForUpdates}>
          <ArrowUpCircle />
          Check for updates…
          {version && <span aria-hidden className="ml-auto max-w-28 truncate text-ui-sm text-icon-faint tabular-nums">{releaseOf(version) ?? 'dev'}</span>}
        </MenuItem>
        {caps.hasLocal('link.switch') && servers.length > 0 && (
          <>
            <MenuSeparator />
            <MenuLabel>Server</MenuLabel>
            <MenuRadioGroup value={active?.name} onValueChange={switchTo}>
              {servers.map((server) => (
                <MenuRadioItem key={server.name} value={server.name} description={server.addr || undefined} icon={<Server />}>{server.label}</MenuRadioItem>
              ))}
            </MenuRadioGroup>
            {caps.hasLocal('edge.link') && (
              <MenuItem onSelect={() => navigate('onboarding', { link: 'another' })}>
                <Plus />
                Link another server
              </MenuItem>
            )}
          </>
        )}
        <TeamSummary heading={<><MenuSeparator /><MenuLabel>Team</MenuLabel></>} />
      </MenuContent>
    </Menu>
  )
}
