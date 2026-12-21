import { useEffect, useRef } from 'react'
import { LaunchHost } from '@/components/launch/launch-page'
import { canLaunch } from '@/lib/commands'
import { pageOf, withheld } from '@/lib/surfaces'
import { redirectRoute } from '@/lib/url-state'
import { lookupRoute } from '@/routes'
import { useStore } from '@/store'
import { useCapability, useSelfRole } from '@/store/hooks'
import type { Route } from '@/store/ui'

export function focusView() {
  const main = document.getElementById('main')
  ;(main?.querySelector<HTMLElement>('h1[tabindex]') ?? main)?.focus({ preventScroll: true })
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
  const View = launch ? undefined : lookupRoute(route.name)
  const unavailable = launch ? decided && !canLaunch({ cap, role }) : !View || (decided && withheld(route.name, cap))
  // The tile area outlives a change of session, and of width: it keys each session itself.
  const viewKey = route.name === 'run' ? JSON.stringify([route.name, identityKey, terminalCacheEpoch]) : pageOf(route.name)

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
    <div className="relative h-full">
      {View && !unavailable && <View key={viewKey} params={route.params} />}
      <LaunchHost />
    </div>
  )
}
