import { useCallback, useEffect, useState } from 'react'
import { toast } from 'sonner'
import { ConnectionError } from '@/components/connection-error'
import { LaunchSplash } from '@/components/launch-splash'
import { preloadChunks } from '@/components/lazy-chunk'
import { AppShell } from '@/components/shell/app-shell'
import { ThemeEffect } from '@/components/theme'
import { Toaster } from '@/components/ui/toast'
import { UpdateChecks } from '@/components/update-checks'
import { UpdateGate } from '@/components/update-gate'
import { useKeyboardInset } from '@/lib/keyboard-inset'
import { browseInDashboard, listenToPopOuts, navigateDashboard, poppedView, showPopOut } from '@/lib/pop-out'
import { bindRouteToUrl, hrefFor, handedLink, onHandedLink, onHandedLinkForgotten } from '@/lib/url-state'
import { useLeaveWarning } from '@/lib/use-leave-warning'
import { scriptReloadKey } from '@/app/script-load-script'
import { useStore } from '@/store'
import { unsavedFiles } from '@/store/files'
import { connect } from '@/store/sync'
import { gatedBy } from '@/store/updates'
import { openPublish } from '@/routes/diff/publish-dialog'
import { notesSection } from '@/routes/run/note-thread'
import { PopOutWindow } from '@/routes/run/pop-out-window'
import { SignInScreen } from '@/routes/onboarding/sign-in'

// The phone tab bar's height includes the bottom inset; a page's docked bar sets its own height.
const toastOffset = {
  bottom: 'calc(20px + var(--phone-tabs-height, env(safe-area-inset-bottom)) + var(--docked-bar-height, 0px))',
  right: 'calc(20px + env(safe-area-inset-right))',
}
const toastPhoneOffset = {
  bottom: 'calc(8px + var(--phone-tabs-height, env(safe-area-inset-bottom)) + var(--docked-bar-height, 0px))',
  left: 'calc(16px + env(safe-area-inset-left))',
  right: 'calc(16px + env(safe-area-inset-right))',
}

function dashboardHref(name: string, params: Record<string, string>): string {
  const href = new URL(hrefFor(window.location.href, { name, params }))
  href.searchParams.delete('window')
  return href.toString()
}

if (poppedView) {
  const own = poppedView
  const { navigate, requestBrowser } = useStore.getState()
  useStore.setState({
    navigate: (name, params = {}, options) => {
      if (name === 'run' && params.runId === own.runId && params.view === own.view) return navigate(name, params, options)
      navigateDashboard(name, params, dashboardHref(name, params))
    },
    ...(own.view !== 'browser' && {
      requestBrowser: (runID: string, address: string | null) => {
        if (address === null) return requestBrowser(runID, address)
        browseInDashboard(runID, address, dashboardHref('run', { runId: runID, view: 'browser' }))
      },
    }),
  })
}

export function App() {
  const hydrationError = useStore((s) => s.hydrationError)
  const streamDead = useStore((s) => s.streamDead)
  const unreachable = useStore((s) => s.unreachable)
  const retiredText = useStore((s) => s.retiredText)
  const edge = useStore((s) => s.linkStatus?.edge_url)
  const serverID = useStore((s) => s.unreachableAt?.server_id ?? s.linkStatus?.server_id)
  const hydrated = useStore((s) => s.hydrated)
  const fresh = useStore((s) => s.hydrated && s.staleSince === null)
  const gatewayRestarting = useStore((s) => s.gatewayRestarting)
  const epoch = useStore((s) => s.connectionEpoch)
  const resetConnection = useStore((s) => s.resetConnection)
  const dirty = useStore(unsavedFiles)
  const onboardingRoute = useStore((s) => s.route.name === 'onboarding')
  const unlinked = useStore((s) => s.hydrated && s.linkStatus?.server_configured === false)
  // The sign-in screen talks to the local gateway, which a dead token or a stopped gateway cannot reach.
  const linkingAnother = useStore((s) => s.route.name === 'onboarding' && s.route.params.link === 'another' && !s.streamDead && s.unreachable !== 'gateway')
  // The server enforces the floor; this only explains it, and it outranks
  // every other screen because the server refuses everything else.
  const gated = useStore((s) => gatedBy(s, s.update) && !s.updateBehindShell)
  const [handed, setHanded] = useState(handedLink)
  useEffect(() => onHandedLink(setHanded), [])
  useEffect(() => onHandedLinkForgotten(() => setHanded(null)), [])
  useLeaveWarning(dirty)
  const theme = useStore((s) => s.theme)
  // A retry remounts the connection effect; a page reload would lose the
  // in-memory session token.
  const [attempt, setAttempt] = useState(0)
  useKeyboardInset()
  useEffect(() => poppedView ? undefined : listenToPopOuts({
    navigate: (name, params) => useStore.getState().navigate(name, params),
    browser: (runID, address) => {
      if (showPopOut(runID, 'browser', { address })) return
      useStore.getState().navigate('run', { runId: runID, view: 'browser' })
      useStore.getState().requestBrowser(runID, address)
    },
    publish: (runID, key) => {
      useStore.getState().navigate('run', { runId: runID, view: 'session' })
      openPublish(key)
    },
    answer: (runID, fact) => {
      const s = useStore.getState()
      s.setNoteDraft(runID, fact)
      s.setDetailsFolded(notesSection, false)
      s.setDetailsOpen(true)
      s.navigate('run', { runId: runID })
    },
  }), [])
  // Browsers match :focus-visible after any key press followed by a scripted
  // focus move (Enter to send, a shortcut, a closing dialog); focus outlines
  // also need `data-tabbing`, which Tab sets and the next pointer press clears.
  useEffect(() => {
    const root = document.documentElement
    const key = (event: KeyboardEvent) => {
      if (event.key === 'Tab') root.dataset.tabbing = ''
    }
    const pointer = () => {
      delete root.dataset.tabbing
    }
    window.addEventListener('keydown', key)
    window.addEventListener('pointerdown', pointer, true)
    return () => {
      window.removeEventListener('keydown', key)
      window.removeEventListener('pointerdown', pointer, true)
      delete root.dataset.tabbing
    }
  }, [])

  // The script-load script reloads a page once and no more until one starts;
  // its notice may be up for a script the framework then fetched again and got.
  // A page it is already replacing has not started.
  useEffect(() => {
    if ('scriptReload' in document.documentElement.dataset) return
    try {
      sessionStorage.removeItem(scriptReloadKey)
    } catch {
      // A mark the browser will not clear costs only the next automatic reload.
    }
    document.querySelector('[data-script-error]')?.remove()
  }, [])

  useEffect(() => connect(useStore), [attempt, epoch])
  // Edge serves script from a loopback port another app can take over later.
  useEffect(() => {
    if (fresh) void preloadChunks()
  }, [fresh])
  // The desktop app opens a card's notification by changing the address in place.
  useEffect(() => bindRouteToUrl(useStore, (query) => {
    if (!query.has('assistant')) return
    useStore.getState().setAssistantOpen(true)
    useStore.getState().setAssistantCard(query.get('card'))
  }), [])

  // A handed link's sign-in talks only to the local gateway, so a saved
  // server that cannot answer must not hide it. Linking another server is
  // the way out of the error page when no other server is saved.
  const signingIn = unlinked || linkingAnother || (handed !== null && onboardingRoute)
  // An in-app update restarts the gateway on purpose, so it is not a total failure.
  const blocked = !hydrated && hydrationError !== null && !gatewayRestarting && !signingIn

  useEffect(() => {
    if (!hydrationError || blocked || gated) return
    // An unreachable server is the banner's line, with its Retry; only a dead
    // token, whose error says how to recover, has no banner of its own.
    if (streamDead) toast.error(hydrationError)
  }, [hydrationError, streamDead, blocked, gated])

  const retry = useCallback(() => {
    resetConnection()
    setAttempt((n) => n + 1)
  }, [resetConnection])

  const toaster = (
    <Toaster
      position="bottom-right"
      theme={theme}
      expand={false}
      visibleToasts={4}
      // Sonner uses `mobileOffset` under 600px and its own default without one.
      offset={toastOffset}
      mobileOffset={toastPhoneOffset}
    />
  )

  return (
    <>
      <ThemeEffect />
      {!poppedView && <LaunchSplash />}
      {!poppedView && <UpdateChecks />}
      <div data-app className="flex min-w-0 h-full flex-col">
        <div className="min-h-0 min-w-0 flex-1">
          {gated ? (
            <>
              <UpdateGate />
              {toaster}
            </>
          ) : signingIn ? (
            <>
              <SignInScreen />
              {toaster}
            </>
          ) : blocked ? (
            <ConnectionError
              kind={unreachable}
              dead={streamDead}
              error={hydrationError}
              edge={edge}
              serverID={serverID}
              retired={!!retiredText}
              onRetry={retry}
            />
          ) : (
            <>
              {poppedView ? <PopOutWindow own={poppedView} /> : <AppShell />}
              {toaster}
            </>
          )}
        </div>
      </div>
    </>
  )
}
