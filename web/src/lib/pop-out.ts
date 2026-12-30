import { toast } from 'sonner'
import { create } from 'zustand'
import { desktopBridge } from '@/components/shell/window-bar'
import { isRunView, type RunView } from '@/routes/run/views'

/**
 * The views worth a window of their own: a tool to work in beside the session, not the conversation it belongs to. Files
 * stays: its unsaved edits are shared with the Files page and guard a server switch, which another window cannot see.
 */
export const popOutViews: readonly RunView[] = ['changes', 'terminal', 'browser']

export interface PoppedView {
  runId: string
  view: RunView
}

type Params = Record<string, string>

/** What a view holds in its window's memory and moves with it. `take` leaves no unsent work behind. */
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
  /** It is open, said again and again and answered each time; `first` once it can take over what the view holds. */
  | ({ type: 'here'; first?: boolean } & PoppedView)
  | ({ type: 'back'; carried: unknown } & PoppedView)
  /** It is closing or reloading, and hands over what it held unsent. */
  | ({ type: 'left'; carried: unknown } & PoppedView)
  | { type: 'navigate'; name: string; params: Params }
  | { type: 'browser'; runId: string; address: string }
  | { type: 'publish'; runId: string; key: string }
  | { type: 'answer'; runId: string; fact: string }
/** What the dashboard tells a popped-out window. */
type ToWindow = { type: 'show'; params?: Params; address?: string } | { type: 'back' } | { type: 'heard' } | { type: 'taken' } | { type: 'carry'; carried: unknown }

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

/** Closes every popped-out window: the dashboard is about to leave or forget the server they show. */
export function closePopOuts() {
  const call = new BroadcastChannel(channel)
  call.postMessage('bye')
  call.close()
}

/** Listens, in the dashboard, to the windows its views are in. */
export function listenToPopOuts(on: {
  navigate: (name: string, params: Params) => void
  browser: (runId: string, address: string) => void
  publish: (runId: string, key: string) => void
  answer: (runId: string, fact: string) => void
}): () => void {
  const listen = (event: MessageEvent<(FromWindow & { channel?: string }) | undefined>) => {
    const said = event.data
    if (event.origin !== window.location.origin || said?.channel !== channel || !event.source) return
    if (said.type === 'here') {
      hold(said.runId, said.view, event.source as Window)
      const reply: ToWindow = said.first ? { type: 'carry', carried: carriers[said.view]?.take(said.runId) } : { type: 'heard' }
      ;(event.source as Window).postMessage({ channel, ...reply }, window.location.origin)
      return
    }
    if (said.type === 'left') return carriers[said.view]?.put(said.runId, said.carried)
    if (said.type === 'back') {
      if (said.carried !== undefined) carriers[said.view]?.put(said.runId, said.carried)
      ;(event.source as Window).postMessage({ channel, type: 'taken' } satisfies ToWindow & { channel: string }, window.location.origin)
      forget(said.runId, said.view)
      on.navigate('run', { runId: said.runId, view: said.view })
    } else if (said.type === 'navigate') on.navigate(said.name, said.params)
    else if (said.type === 'publish') on.publish(said.runId, said.key)
    else if (said.type === 'answer') on.answer(said.runId, said.fact)
    else on.browser(said.runId, said.address)
    raise()
  }
  window.addEventListener('message', listen)
  // A dashboard that reloaded holds none of its windows, so it asks them to speak up.
  const call = new BroadcastChannel(channel)
  call.postMessage('who')
  call.close()
  return () => window.removeEventListener('message', listen)
}

// The popped-out window's side. Its dashboard is the window that opened it, for as long as that answers: one that closed, or
// went to another site, does not.
let unanswered: number | null = null
const answerWithin = 1500

function tell(message: FromWindow): boolean {
  const opener = window.opener as Window | null
  if (!opener || opener.closed || (unanswered !== null && performance.now() - unanswered > answerWithin)) return false
  opener.postMessage({ channel, ...message }, window.location.origin)
  return true
}

/** Goes somewhere in the dashboard, or in a new one when the window's own is gone. */
export function navigateDashboard(name: string, params: Params, href: string) {
  if (tell({ type: 'navigate', name, params })) (window.opener as Window).focus()
  else window.open(href, '_blank')
}

export function browseInDashboard(runId: string, address: string, href: string) {
  if (tell({ type: 'browser', runId, address })) return
  const next = window.open(href, '_blank')
  // The new dashboard calls out once it listens.
  const call = new BroadcastChannel(channel)
  call.onmessage = ({ data }) => {
    if (data !== 'who') return
    next?.postMessage({ channel, type: 'browser', runId, address } satisfies FromWindow & { channel: string }, window.location.origin)
    call.close()
  }
}

const gone = () => toast.error('The dashboard this window came from is closed. Finish here, then open Cloudfield again.')

/** Opens a Publish dialog in the dashboard, which keeps what is typed in it while Changes moves. */
export function publishInDashboard(runId: string, key: string) {
  if (!tell({ type: 'publish', runId, key })) gone()
}

export function answerInDashboard(runId: string, fact: string) {
  if (!tell({ type: 'answer', runId, fact })) gone()
}

let returning: { timer: ReturnType<typeof setTimeout> } | null = null

/** Shows this window's view in the dashboard again, and closes it once the dashboard says it holds what the view did. */
export function moveBack(own: PoppedView) {
  if (returning) return
  const carried = carriers[own.view]?.take(own.runId)
  const stay = () => {
    returning = null
    if (carried !== undefined) carriers[own.view]?.put(own.runId, carried)
    gone()
  }
  if (!tell({ type: 'back', ...own, carried })) return stay()
  returning = { timer: setTimeout(stay, answerWithin) }
}

/** Keeps the dashboard told that this window is open. `onReady` runs once what the view held there has arrived. */
export function keepDashboardTold(own: PoppedView, on: { ready: () => void; show: (to: { params?: Params; address?: string }) => void }): () => void {
  const here = (first?: boolean) => {
    const opener = window.opener as Window | null
    if (!opener || opener.closed) return
    unanswered ??= performance.now()
    opener.postMessage({ channel, type: 'here', first, ...own } satisfies FromWindow & { channel: string }, window.location.origin)
  }
  here(true)
  const late = setTimeout(on.ready, answerWithin)
  const timer = setInterval(() => here(), sayHereEvery)
  const call = new BroadcastChannel(channel)
  call.onmessage = ({ data }) => (data === 'bye' ? window.close() : here())
  const leave = () => {
    const carried = carriers[own.view]?.take(own.runId)
    if (carried !== undefined) tell({ type: 'left', ...own, carried })
  }
  const listen = (event: MessageEvent<(ToWindow & { channel?: string }) | undefined>) => {
    if (event.origin !== window.location.origin || event.source !== window.opener || event.data?.channel !== channel) return
    unanswered = null
    if (event.data.type === 'heard') return
    if (event.data.type === 'taken') {
      if (!returning) return
      clearTimeout(returning.timer)
      returning = null
      return window.close()
    }
    if (event.data.type === 'back') return moveBack(own)
    if (event.data.type === 'carry') {
      if (event.data.carried !== undefined) carriers[own.view]?.put(own.runId, event.data.carried)
      return on.ready()
    }
    raise()
    on.show(event.data)
  }
  window.addEventListener('message', listen)
  window.addEventListener('pagehide', leave)
  return () => {
    clearTimeout(late)
    clearInterval(timer)
    call.close()
    window.removeEventListener('pagehide', leave)
    window.removeEventListener('message', listen)
  }
}
