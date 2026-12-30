import { mobileScreen } from '@/lib/breakpoints'
import { isRunView, runRoute } from '@/routes/run/views'
import type { NavigateOptions, Route } from '@/store/ui'

const renamedViews: Record<string, string> = { diff: 'changes' }

const pageIDs: Record<string, string> = {
  workspace: 'workspaceId',
  insights: 'tab',
  memory: 'tab',
  settings: 'section',
  templates: 'template',
  'needs-you': 'question',
  review: 'runId',
  sessions: 'view',
}

const keys = ['run', 'view', 'main', 'agent', 'repo', 'page', 'id', 'watch', 'entry', 'tab', 'request', 'assistant', 'card', 'message', 'kind']

const boardRoute: Route = { name: 'board', params: {} }

export function routeQuery(route: Route): URLSearchParams {
  const query = new URLSearchParams()
  const { runId, view, main, agent, repo, message, kind } = route.params
  if (route.name === 'run' && runId) {
    query.set('run', runId)
    if (view) query.set('view', view)
    if (view && main) query.set('main', main)
    if (agent) query.set('agent', agent)
    if (repo && (view === 'changes' || (view && main === 'changes'))) query.set('repo', repo)
    if (message) query.set('message', message)
    if (message && kind) query.set('kind', kind)
    return query
  }
  // A phone's empty address opens Needs you, so its board needs a name.
  if (route.name === 'board' && !window.matchMedia?.(mobileScreen).matches) return query
  query.set('page', route.name)
  const id = route.params[pageIDs[route.name] ?? '']
  if (id) query.set('id', id)
  if (route.name === 'review' && repo) query.set('repo', repo)
  if (route.name === 'settings' && route.params.watch) query.set('watch', route.params.watch)
  if (route.name === 'settings' && route.params.entry) query.set('entry', route.params.entry)
  if (route.name === 'needs-you' && route.params.tab) query.set('tab', route.params.tab)
  if (route.name === 'needs-you' && route.params.request) query.set('request', route.params.request)
  return query
}

export function routeFromQuery(query: URLSearchParams): Route {
  const run = query.get('run')
  if (run) {
    const message = query.get('message')
    const kind = message ? query.get('kind') : null
    // A message to the agent is only in Chat.
    const chat = kind === 'steer_request'
    const asked = chat ? 'session' : query.get('view') ?? ''
    const view = renamedViews[asked] ?? asked
    const route = runRoute(run, isRunView(view) ? view : undefined)
    const agent = query.get('agent')
    const main = route.params.view && !chat ? query.get('main') ?? undefined : undefined
    const repo = route.params.view === 'changes' || main === 'changes' ? query.get('repo') : null
    return { ...route, params: { ...route.params, ...(isRunView(main) && { main }), ...(agent && { agent }), ...(repo && { repo }), ...(message && { message }), ...(kind && { kind }) } }
  }
  const page = query.get('page')
  if (!page) return boardRoute
  const id = query.get('id')
  const param = pageIDs[page]
  const watch = page === 'settings' ? query.get('watch') : null
  const entry = page === 'settings' ? query.get('entry') : null
  const tab = page === 'needs-you' ? query.get('tab') : null
  const request = page === 'needs-you' ? query.get('request') : null
  const repo = page === 'review' ? query.get('repo') : null
  return { name: page, params: { ...(param && id ? { [param]: id } : {}), ...(watch ? { watch } : {}), ...(entry ? { entry } : {}), ...(tab ? { tab } : {}), ...(request ? { request } : {}), ...(repo ? { view: 'changes', repo } : {}) } }
}

export function hrefFor(href: string, route: Route): string {
  const url = new URL(href)
  for (const key of keys) url.searchParams.delete(key)
  for (const [key, value] of routeQuery(route)) url.searchParams.set(key, value)
  return url.toString()
}

/** The route an address names here: a phone's empty address is Needs you, whether it loads or Back returns to it; the board stays one link away. */
function addressedRoute(query: URLSearchParams): Route {
  const route = routeFromQuery(query)
  return route === boardRoute && window.matchMedia?.(mobileScreen).matches ? { name: 'needs-you', params: {} } : route
}

export function initialRoute(): Route {
  if (typeof window === 'undefined') return boardRoute
  keepSharedPrompt()
  if (handedLink()) return { name: 'onboarding', params: {} }
  const route = addressedRoute(new URLSearchParams(window.location.search))
  const hash = window.location.hash.slice(1)
  if (route.name !== 'settings' || route.params.section || !hash) return route
  window.history.replaceState(window.history.state, '', window.location.pathname + window.location.search)
  return { name: 'settings', params: { section: hash } }
}

let shared: string | null = null

/**
 * Share to Cloudfield opens `?new=1&prompt=<text>`. Both leave the address before
 * any route is written, so neither Back nor a reload brings the text back;
 * the text waits in memory for takeSharedPrompt. A `prompt` without `new=1`
 * is dropped.
 */
function keepSharedPrompt() {
  const url = new URL(window.location.href)
  if (!url.searchParams.has('new') && !url.searchParams.has('prompt')) return
  if (url.searchParams.get('new') === '1') shared = url.searchParams.get('prompt') ?? ''
  url.searchParams.delete('new')
  url.searchParams.delete('prompt')
  window.history.replaceState(window.history.state, '', url.toString())
}

/** The text shared at load, once. */
export function takeSharedPrompt(): string | null {
  const text = shared
  shared = null
  return text
}

export type HandedLink = { kind: 'join' | 'claim'; link: string }

let handed: HandedLink | null = null

/**
 * The join or claim link a shell handed over in the fragment as #join= or
 * #claim=, which the browser never sends to the server. Reading takes it
 * off the address, so the secret in it stays in neither the address bar
 * nor history; it is kept in memory until forgetHandedLink.
 */
export function handedLink(): HandedLink | null {
  const fragment = new URLSearchParams(window.location.hash.slice(1))
  for (const kind of ['join', 'claim'] as const) {
    const link = fragment.get(kind)
    if (link) handed = { kind, link }
  }
  clearHandedFragment()
  return handed
}

const handedListeners = new Set<(link: HandedLink) => void>()

function handedOnHashChange() {
  const fragment = new URLSearchParams(window.location.hash.slice(1))
  if (!fragment.get('join') && !fragment.get('claim')) return
  const link = handedLink()
  if (link) for (const listener of handedListeners) listener(link)
}

/** Calls listener with each join or claim link handed over after load. */
export function onHandedLink(listener: (link: HandedLink) => void): () => void {
  if (handedListeners.size === 0) window.addEventListener('hashchange', handedOnHashChange)
  handedListeners.add(listener)
  return () => {
    handedListeners.delete(listener)
    if (handedListeners.size === 0) window.removeEventListener('hashchange', handedOnHashChange)
  }
}

const forgottenListeners = new Set<() => void>()

/** Calls listener each time the handed link is forgotten. */
export function onHandedLinkForgotten(listener: () => void): () => void {
  forgottenListeners.add(listener)
  return () => forgottenListeners.delete(listener)
}

export function forgetHandedLink() {
  handed = null
  clearHandedFragment()
  for (const listener of forgottenListeners) listener()
}

function clearHandedFragment() {
  const fragment = new URLSearchParams(window.location.hash.slice(1))
  if (!fragment.has('join') && !fragment.has('claim')) return
  const url = new URL(window.location.href)
  url.hash = ''
  window.history.replaceState(window.history.state, '', url.toString())
}

/**
 * Swaps the route without a history entry, for redirects the member did not
 * ask for: back must not return to the address that was redirected away from.
 */
export function redirectRoute(store: { setState: (state: { route: Route }) => void }, route: Route) {
  // With Next's own mark in the state its router ignores the call, and writes back an address it is still rendering.
  window.history.replaceState({ ...window.history.state, __NA: undefined }, '', hrefFor(window.location.href, route))
  store.setState({ route })
}

interface EntryState {
  /** How many entries the dashboard pushed in this tab below this one. */
  depth?: number
  /** The depth of the entry that opened the session this entry shows; later entries of the same session carry it on. */
  entered?: number
}

const entryState = (): EntryState => (window.history.state as EntryState | null) ?? {}

/** How many entries the dashboard pushed in this tab below the current one, so back stays in the app while it is above 0. */
export function historyDepth(): number {
  const { depth } = entryState()
  return typeof depth === 'number' ? depth : 0
}

/** The depth at which the session on screen was opened, absent when a link or reload opened it with nothing of the app below. */
export function sessionEntry(): number | undefined {
  const { entered } = entryState()
  return typeof entered === 'number' && entered > 0 ? entered : undefined
}

/** The state for an entry pushed above the current one, showing `route` after `previous`. */
export function pushedEntry(route: Route, previous: Route): EntryState {
  const depth = historyDepth() + 1
  if (route.name !== 'run') return { depth }
  const same = previous.name === 'run' && previous.params.runId === route.params.runId
  return { depth, entered: same ? sessionEntry() ?? depth : depth }
}

function withoutMain(href: string): string {
  const url = new URL(href)
  url.searchParams.delete('main')
  url.searchParams.sort()
  return url.toString()
}

interface RouteStore {
  getState: () => { route: Route; navigate: (name: string, params?: Record<string, string>, options?: NavigateOptions) => void }
  subscribe: (listener: (state: { route: Route }, previous: { route: Route }) => void) => () => void
}

/**
 * Keeps the address bar and the store's route in step: a navigation pushes a
 * history entry, and back or forward navigates to the entry's route.
 */
/** onAddress sees each address the browser moves to, before the route rewrites it. */
export function bindRouteToUrl(store: RouteStore, onAddress?: (query: URLSearchParams) => void): () => void {
  const sync = (route: Route, previous?: Route) => {
    const next = hrefFor(window.location.href, route)
    if (next === window.location.href) return
    // An address that differs only in the main view is the same entry learning it, as when Back lands on one that lacks it.
    if (previous && withoutMain(next) !== withoutMain(window.location.href)) window.history.pushState(pushedEntry(route, previous), '', next)
    else window.history.replaceState(window.history.state, '', next)
  }
  sync(store.getState().route)
  const stop = store.subscribe((state, previous) => {
    if (state.route !== previous.route) sync(state.route, previous.route)
  })
  const pop = () => {
    const query = new URLSearchParams(window.location.search)
    onAddress?.(query)
    // A card is opened once: the entry keeps only its route, so the route
    // is not pushed again on top of it and Back to it reopens nothing.
    if (query.has('assistant') || query.has('card')) {
      const clean = new URL(window.location.href)
      clean.searchParams.delete('assistant')
      clean.searchParams.delete('card')
      window.history.replaceState(window.history.state, '', clean.toString())
    }
    const route = addressedRoute(query)
    store.getState().navigate(route.name, route.params, { remember: false, restore: true })
  }
  window.addEventListener('popstate', pop)
  const stopHanded = onHandedLink(() => store.getState().navigate('onboarding'))
  return () => {
    stop()
    stopHanded()
    window.removeEventListener('popstate', pop)
  }
}
