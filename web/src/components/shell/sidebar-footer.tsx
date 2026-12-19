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
import { cn } from '@/lib/utils'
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
    <p role="status" title={notice.title ?? notice.text} className="flex min-w-0 items-baseline gap-1 px-4 py-1 text-ui-sm text-muted">
      {/* The tooltip is hover only: a screen reader reads the whole sentence instead. */}
      <span aria-hidden={notice.title ? true : undefined} className="min-w-0 truncate">{notice.text}</span>
      {notice.title && <span className="sr-only">{notice.title}</span>}
      {notice.action && (
        <span className="shrink-0">
          {'· '}
          <Button variant="link" onClick={() => open(true)}>{notice.label ?? 'Update'}</Button>
        </span>
      )}
    </p>
  )
}

export function SidebarFooter({ client = api }: { client?: Api }) {
  const self = useStore((s) => s.info?.member)
  const color = useStore((s) => (s.info ? s.members[s.info.member.id]?.color : undefined))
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

  return (
    <div className="shrink-0 border-t border-seam p-2">
      <Menu>
        <MenuTrigger asChild>
          <Button
            variant="ghost"
            hint={word}
            aria-label={shown ? `${name}, server ${shown.label}, ${word}` : `${name}, ${word}`}
            className={cn('w-full justify-start', shown && 'h-auto py-1')}
          >
            {self ? (
              <Avatar name={name} color={color} presence={presence} size="header" />
            ) : (
              <span aria-hidden className="grid size-5 shrink-0 place-items-center rounded-full border-[1.5px] border-seam bg-chrome text-muted">
                <User className="size-3" />
              </span>
            )}
            <span className="flex min-w-0 flex-1 flex-col text-left">
              <span className="truncate text-text">{name}</span>
              {shown && <span className="truncate text-ui-sm text-muted">{shown.label}</span>}
            </span>
            {shown && servers.length > 1 && <ChevronsUpDown className="text-muted" />}
          </Button>
        </MenuTrigger>
        <MenuContent side="top" align="start" className={mobile ? undefined : 'w-60'}>
          {self && (
            <MenuItem onSelect={() => openProfile(true)}>
              <User />
              Profile
            </MenuItem>
          )}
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
          <MenuItem onSelect={checkForUpdates}>
            <ArrowUpCircle />
            Check for updates…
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
    </div>
  )
}
