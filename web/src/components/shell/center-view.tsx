import { useEffect, useRef, useState } from 'react'
import { LaunchHost } from '@/components/launch/launch-page'
import { canLaunch } from '@/lib/commands'
import { pageOf, withheld } from '@/lib/surfaces'
import { redirectRoute } from '@/lib/url-state'
import { cn } from '@/lib/utils'
import { lookupRoute } from '@/routes'
import { useStore } from '@/store'
import { CoveredRoute, useCapability, useSelfRole } from '@/store/hooks'
import type { Route } from '@/store/ui'

export function focusView() {
  const main = document.getElementById('main')
  // New session handing over to its session is inert under or over it until it goes.
  const heading = [...(main?.querySelectorAll<HTMLElement>('h1[tabindex]') ?? [])].find((el) => !el.closest('[inert]'))
  ;(heading ?? main)?.focus({ preventScroll: true })
}

let quietRoute: Route | null = null

/** Replaces the route without moving focus to the new view's heading. */
export function replaceRouteKeepingFocus(route: Route) {
  quietRoute = route
  redirectRoute(useStore, route)
}

export function CenterView() {
  const route = useStore((s) => s.route)
  const identityKey = useStore((s) => s.identityKey)
  const terminalCacheEpoch = useStore((s) => s.terminalCacheEpoch)
  // The Knowledge page follows a switch only live state knows, so a deep link to it waits for that.
  const decided = useStore((s) => s.hydrated && (s.route.name !== 'knowledge' || s.staleSince === null))
  const cap = useCapability()
  const role = useSelfRole()
  // New session is the frame's own page: its form outlives the page while it keeps a draft.
  const launch = route.name === 'launch'
  // The page New session was opened from stays mounted under it, hidden and inert, so Esc finds it as it was left.
  const [page, setPage] = useState<Route | null>(launch ? null : route)
  if (!launch && page !== route) setPage(route)
  const View = page && !(decided && withheld(page.name, cap)) ? lookupRoute(page.name) : undefined
  const unavailable = launch ? decided && !canLaunch({ cap, role }) : !View
  // The tile area outlives a change of session, and of width: it keys each session itself.
  const viewKey = page?.name === 'run' ? JSON.stringify([page.name, identityKey, terminalCacheEpoch]) : page && pageOf(page.name)

  // A view that took focus for itself keeps it; otherwise the heading takes
  // it so a screen reader announces where the navigation landed.
  const shown = useRef(JSON.stringify(route))
  useEffect(() => {
    const key = JSON.stringify(route)
    if (shown.current === key) return
    shown.current = key
    if (route === quietRoute) return
    if (document.getElementById('main')?.contains(document.activeElement)) return
    focusView()
  }, [route])

  useEffect(() => {
    if (unavailable) redirectRoute(useStore, { name: 'board', params: {} })
  }, [unavailable, route])

  return (
    <div className="relative isolate h-full">
      {/* First, so the heading `focusView` finds while New session shows is its own; it paints over the page it covers, whose
          terminal history and desktop preview set their own `visibility: visible`. */}
      <LaunchHost />
      <div className={cn('absolute inset-0', launch && 'invisible')} inert={launch}>
        <CoveredRoute.Provider value={launch ? page : null}>
          {page && View && <View key={viewKey} params={page.params} />}
        </CoveredRoute.Provider>
      </div>
    </div>
  )
}
