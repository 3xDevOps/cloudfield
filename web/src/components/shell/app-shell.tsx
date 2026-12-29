import { useEffect, useMemo } from 'react'
import { SignInDialog } from '@/components/agents/sign-in-dialog'
import { AssistantPanel } from '@/components/assistant/panel'
import { useSharedPrompt } from '@/components/launch/shared-prompt'
import { CommandPalette } from '@/components/palette'
import { PaletteDialogs } from '@/components/palette/dialogs'
import { CenterView, focusView } from '@/components/shell/center-view'
import { ConnectionAnnouncer, ReconnectPill } from '@/components/shell/connection'
import { useNavShortcuts } from '@/components/shell/nav-shortcuts'
import { PhoneTabBar } from '@/components/shell/phone-tab-bar'
import { SidePanelSlot } from '@/components/shell/side-panel'
import { Sidebar } from '@/components/shell/sidebar'
import { SignedOutAlert } from '@/components/shell/signed-out-alert'
import { StaleBanner } from '@/components/shell/stale-banner'
import { StatusWatch } from '@/components/shell/status-pill'
import { TopBar } from '@/components/shell/top-bar'
import { desktopBridge } from '@/components/shell/window-bar'
import { ServerTooOld } from '@/components/server-too-old-banner'
import { ShortcutsDialog } from '@/components/shortcuts'
import { UpdateCenter } from '@/components/update-banner'
import { UpdateCallout } from '@/components/update-callout'
import { AppBadge, useBadging } from '@/lib/app-badge'
import { useIsMobile } from '@/lib/breakpoints'
import { cn } from '@/lib/utils'
import { useAttentionFeed } from '@/routes/needs-you/attention'
import { ProfileDialog } from '@/routes/members/personal'
import { useTeamRefresh } from '@/routes/team'
import { api } from '@/lib/api'
import { refreshAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { useMachinesPoll } from '@/store/machines'
import { useHeldRuns } from '@/store/run-history'

export function AppShell() {
  useNavShortcuts()
  useTeamRefresh()
  useMachinesPoll(useStore, api)
  const moves = useStore((s) => s.machineMoves)
  useEffect(() => {
    if (moves) void refreshAttention()
  }, [moves])
  useSharedPrompt()
  const profileOpen = useStore((s) => s.profileOpen)
  const setProfileOpen = useStore((s) => s.setProfileOpen)
  const mobile = useIsMobile()
  const badge = useBadging()
  const stacked = useStore((s) => mobile && s.route.name === 'run')
  // A session's workbench draws its own cards on the frame.
  const bench = useStore((s) => !mobile && s.route.name === 'run')
  const collapsed = useStore((s) => s.sidebarCollapsed)
  return (
    // On a desktop the page is a panel inset on the frame; a phone has no room for the gutter.
    <div className={cn('flex h-full min-h-0 flex-col text-ui text-text', mobile ? 'bg-canvas' : 'bg-chrome', stacked && 'pt-[var(--safe-top)]')}>
      <a
        href="#main"
        onClick={(event) => {
          event.preventDefault()
          focusView()
        }}
        className="sr-only z-50 rounded-control bg-raised px-3 py-1.5 text-ui text-text focus:not-sr-only focus:fixed focus:top-2 focus:left-2"
      >
        Skip to content
      </a>
      {(!stacked || desktopBridge()) && <TopBar navigation={!stacked} />}
      <StaleBanner />
      <SignedOutAlert />
      <ServerTooOld />
      <UpdateCallout />
      <div className={cn('relative flex min-h-0 flex-1 overflow-clip', !mobile && 'pr-[calc(var(--panel-gap)+env(safe-area-inset-right))] pb-[calc(var(--panel-gap)+env(safe-area-inset-bottom))]', !mobile && collapsed && 'pl-(--panel-gap)')}>
        <Sidebar />
        <main
          id="main"
          tabIndex={-1}
          className={cn(
            'min-h-0 min-w-0 flex-1 overflow-clip outline-none',
            mobile ? 'bg-canvas pr-[env(safe-area-inset-right)]' : !bench && 'rounded-panel bg-canvas shadow-panel forced-colors:outline-1 forced-colors:outline-solid',
            stacked && 'pb-[env(safe-area-inset-bottom)] pl-[env(safe-area-inset-left)]',
          )}
        >
          <CenterView />
        </main>
        <SidePanelSlot />
        <AssistantPanel />
        <ReconnectPill />
      </div>
      <AttentionFeed />
      {mobile && <PhoneTabBar />}
      <CommandPalette />
      <PaletteDialogs />
      <SignInDialog />
      <ShortcutsDialog />
      <ProfileDialog open={profileOpen} onOpenChange={setProfileOpen} />
      <UpdateCenter />
      <ConnectionAnnouncer />
      <StatusWatch />
      {badge && <AppBadge />}
    </div>
  )
}

/** Keep questions, ignored notifications and badges current without re-rendering the shell. */
function AttentionFeed() {
  useAttentionFeed()
  // A question or a refused start can belong to a session outside the first page.
  const asks = useStore((s) => s.askItems)
  const blocked = useStore((s) => s.blockedItems)
  useHeldRuns(useMemo(() => [...Object.keys(asks ?? {}), ...Object.keys(blocked ?? {}).filter((id) => !asks?.[id])], [asks, blocked]))
  return null
}
