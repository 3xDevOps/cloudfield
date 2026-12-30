import { toast } from 'sonner'
import { create } from 'zustand'
import { desktopBridge } from '@/components/shell/window-bar'
import { isRunView, type RunView } from '@/routes/run/views'

/** The views worth a window of their own: a tool to work in beside the session, not the conversation it belongs to. */
export const popOutViews: readonly RunView[] = ['changes', 'files', 'terminal', 'browser']

export interface PoppedView {
  runId: string
  view: RunView
}

type Params = Record<string, string>

/** Unsent work a view holds in its window's memory, which moves with the view. `take` leaves none of it behind. */
export interface Carrier<T = unknown> {
  take: (runId: string) => T | undefined
  put: (runId: string, carried: T) => void
}

const carriers: Partial<Record<RunView, Carrier>> = {}

export function registerCarrier<T>(view: RunView, carrier: Carrier<T>) {
  carriers[view] = carrier as Carrier
}

/** Said of a send that was still out when the window that made it went. */
export const interruptedSend = 'The window closed while this was being sent. Check the chat before sending it again.'

/** What a popped-out window tells the one it came from. */
type FromWindow =
  /** It is open: also said again and again, so a reloaded dashboard learns of it. */
  | ({ type: 'here' } & PoppedView)
  | ({ type: 'back' } & PoppedView)
  /** It is closing or reloading, and hands over what it held unsent. */
  | ({ type: 'left'; carried: unknown } & PoppedView)
  | { type: 'navigate'; name: string; params: Params }
  | { type: 'browser'; runId: string; address: string }
/** What the dashboard tells a popped-out window. */
type ToWindow = { type: 'show'; params?: Params; address?: string } | { type: 'back' } | { type: 'carry'; carried: unknown }

const channel = 'cloudfield:window'
const sayHereEvery = 2000
const watchEvery = 400

const keyOf = (runId: string, view: RunView) => `${runId} ${view}`

/** The windows this dashboard's views are in, by session and view. */
export const usePopOuts = create<Record<string, Window>>(() => ({}))

export const isPoppedOut = (windows: Record<string, Window>, runId: string, view: RunView) => keyOf(runId, view) in windows

/** The one view this window shows, when it is a popped-out one. */
export const poppedView: PoppedView | null = (() => {
  if (typeof window === 'undefined') return null
  const query = new URLSearchParams(window.location.search)
  const runId = query.get('run')
  const view = query.get('view') ?? undefined
  return query.get('window') === '1' && runId && isRunView(view) && popOutViews.includes(view) ? { runId, view } : null
})()

let watching: ReturnType<typeof setInterval> | undefined

/** A window says nothing as it closes that a reload would not also say, so the dashboard looks. */
function watch() {
  watching ??= setInterval(() => {
    const open = Object.entries(usePopOuts.getState()).filter(([, held]) => !held.closed)
    if (open.length !== Object.keys(usePopOuts.getState()).length) usePopOuts.setState(Object.fromEntries(open), true)
    if (open.length) return
    clearInterval(watching)
    watching = undefined
  }, watchEvery)
}

function hold(runId: string, view: RunView, held: Window) {
  if (usePopOuts.getState()[keyOf(runId, view)] !== held) usePopOuts.setState({ [keyOf(runId, view)]: held })
  watch()
}

function forget(runId: string, view: RunView) {
  const { [keyOf(runId, view)]: _, ...rest } = usePopOuts.getState()
  usePopOuts.setState(rest, true)
}

function raise() {
  const shell = desktopBridge()
  if (shell?.raise) shell.raise()
  else window.focus()
}

/** Brings the view's window up, handing on where a link into the view leads. False when it has none. */
export function showPopOut(runId: string, view: RunView, to: { params?: Params; address?: string } = {}): boolean {
  const held = usePopOuts.getState()[keyOf(runId, view)]
  if (!held || held.closed) return false
  held.focus()
  held.postMessage({ channel, type: 'show', ...to } satisfies ToWindow & { channel: string }, window.location.origin)
  return true
}

/** Opens the view in a window of its own. False when the browser refused it one. Call it from the press itself. */
export function popOut(runId: string, view: RunView): boolean {
  if (showPopOut(runId, view)) return true
  const query = new URLSearchParams({ run: runId, view, window: '1' })
  const size = `popup,width=${Math.round(Math.min(1440, screen.availWidth * 0.8))},height=${Math.round(Math.min(960, screen.availHeight * 0.85))}`
  const held = window.open(`/?${query}`, `cloudfield ${keyOf(runId, view)}`, size)
  if (!held) {
    toast.error('Your browser blocked the new window. Allow pop-ups for this address, then try again.')
    return false
  }
  hold(runId, view, held)
  return true
}

/** Closes the view's window and shows the view in the dashboard again. */
export function bringBack(runId: string, view: RunView) {
  usePopOuts.getState()[keyOf(runId, view)]?.postMessage({ channel, type: 'back' } satisfies ToWindow & { channel: string }, window.location.origin)
}

/** Listens, in the dashboard, to the windows its views are in. */
export function listenToPopOuts(on: {
  navigate: (name: string, params: Params) => void
  browser: (runId: string, address: string) => void
}): () => void {
  const listen = (event: MessageEvent<(FromWindow & { channel?: string }) | undefined>) => {
    const said = event.data
    if (event.origin !== window.location.origin || said?.channel !== channel || !event.source) return
    if (said.type === 'here') {
      hold(said.runId, said.view, event.source as Window)
      const carried = carriers[said.view]?.take(said.runId)
      if (carried !== undefined) (event.source as Window).postMessage({ channel, type: 'carry', carried } satisfies ToWindow & { channel: string }, window.location.origin)
      return
    }
    if (said.type === 'left') return carriers[said.view]?.put(said.runId, said.carried)
    if (said.type === 'back') {
      forget(said.runId, said.view)
      on.navigate('run', { runId: said.runId, view: said.view })
    } else if (said.type === 'navigate') on.navigate(said.name, said.params)
    else on.browser(said.runId, said.address)
    raise()
  }
  window.addEventListener('message', listen)
  return () => window.removeEventListener('message', listen)
}

/** The popped-out window's side: what it asks of the dashboard, which is the window that opened it. */
function tell(message: FromWindow): boolean {
  const opener = window.opener as Window | null
  if (!opener || opener.closed) return false
  opener.postMessage({ channel, ...message }, window.location.origin)
  return true
}

/** Whether a dashboard is there to take over what this window holds unsent. */
export const canHandBack = () => Boolean(poppedView && window.opener && !(window.opener as Window).closed)

/** Goes somewhere in the dashboard, or in a new one when the window's own is gone. */
export function navigateDashboard(name: string, params: Params, href: string) {
  if (!tell({ type: 'navigate', name, params })) window.open(href, '_blank')
}

export function browseInDashboard(runId: string, address: string) {
  tell({ type: 'browser', runId, address })
}

/** Closes this window and shows its view in the dashboard again. */
export function moveBack(own: PoppedView) {
  tell({ type: 'back', ...own })
  window.close()
}

export function keepDashboardTold(own: PoppedView, onShow: (to: { params?: Params; address?: string }) => void): () => void {
  const here = () => tell({ type: 'here', ...own })
  here()
  const timer = setInterval(here, sayHereEvery)
  const leave = () => {
    const carried = carriers[own.view]?.take(own.runId)
    if (carried !== undefined) tell({ type: 'left', ...own, carried })
  }
  const listen = (event: MessageEvent<(ToWindow & { channel?: string }) | undefined>) => {
    if (event.origin !== window.location.origin || event.source !== window.opener || event.data?.channel !== channel) return
    if (event.data.type === 'back') return moveBack(own)
    if (event.data.type === 'carry') return carriers[own.view]?.put(own.runId, event.data.carried)
    raise()
    onShow(event.data)
  }
  window.addEventListener('message', listen)
  window.addEventListener('pagehide', leave)
  return () => {
    clearInterval(timer)
    window.removeEventListener('pagehide', leave)
    window.removeEventListener('message', listen)
  }
}
