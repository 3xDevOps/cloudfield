import { useCallback, useContext, useEffect, useRef, useState } from 'react'
import type * as React from 'react'
import { ArrowLeft, ArrowRight, Bug, Camera, CircleAlert, CircleX, Ellipsis, ExternalLink, Globe, Info, Keyboard, MessageSquarePlus, Monitor, MonitorSmartphone, Pause, Plus, RotateCcw, RotateCw, Server, Sparkles, Undo2, Unplug, X } from '@/components/icons'
import { driveStoppable, useDriveStop } from '@/components/assistant/daily-card'
import { MissingRun } from '@/components/missing-run'
import { desktopBridge } from '@/components/shell/window-bar'
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from '@/components/ui/alert-dialog'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Button, buttonVariants } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { HeadTools, headChip } from '@/components/ui/head-tools'
import { Menu, MenuContent, MenuItem, MenuLabel, MenuRadioGroup, MenuRadioItem, MenuSeparator, MenuTrigger } from '@/components/ui/menu'
import { Spinner } from '@/components/ui/spinner'
import { Tooltip } from '@/components/ui/tooltip'
import { api, ApiError } from '@/lib/api'
import { message } from '@/lib/format'
import { coarsePointer, useDelayed, useElementSize, useMediaQuery } from '@/lib/hooks'
import { shortcutLabel, useKeybindings } from '@/lib/keybindings'
import { keyboardBusy, onTabListKeyDown } from '@/lib/keys'
import { memberColor, memberName, resolveMember } from '@/lib/member-name'
import { forwardURL, portAddress, refreshForwards } from '@/lib/ports'
import type { DevBrowserCloseParams, DevBrowserPage, DevBrowserResetParams, DevBrowserStatusResult, DevController, DevControlFence, DevSurface } from '@/lib/types'
import { cn } from '@/lib/utils'
import { FrameFocusContext } from '@/routes/run/agent-context'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { codeConflict } from '@/routes/terminal/attach'
import { useStore } from '@/store'
import { CoveredRoute, useCapability } from '@/store/hooks'
import { isTerminal } from '@/store/runs'
import { isRunLocal, lastAddress, normalizeAddress, rememberAddress } from './address'
import { PreviewHost } from './preview-host'
import { PreviewSurface } from './preview-surface'
import { AddressBar } from './address-bar'
import { AnnotateLayer } from './annotate'
import { addNote, closeNotes } from './feedback'
import { FeedbackBar } from './feedback-bar'
import { LogStrip, useBrowserLogs } from './logs'
import { OpenAPage, PortsControl, usePorts } from './ports'
import { BrowserSurface, type BrowserPick, type BrowserSurfaceHandle } from './surface'
import { paneViewport, viewportPresets } from './viewport'
import { UnreadMark } from '@/components/ui/status-dot'

// A tab-local identity survives pane detach but is never cloned through
// sessionStorage into another window. A reload starts a new one.
let tabControlSession: string | undefined

const fitDelay = 250
const localFitDelay = 50
// The head toolbar's own width, counted in mouse-sized controls, decides what folds into Browser actions: under
// `narrowBelow` Annotate, Screenshot and Open in my browser; under `compactBelow` Forward and Console and network too.
// Open in my browser and your avatar while you drive each need their own room on top.
const narrowBelow = 300
const compactBelow = 380
// Under this Screenshot, which Browser actions always holds too, gives its place to the address.
const tightBelow = 345
// From here the viewport chip fits beside the rest.
const wideFrom = 580
// A desktop preview that ran this long and then lost its connection, as over a laptop's sleep, is opened again.
const settledAfter = 30_000

const stateTitles: Record<string, string> = {
  creating: 'Starting the browser',
  paused: 'Browser paused',
  session_lost: 'Browser connection lost',
}

interface Lease { surface: DevSurface; fence: DevControlFence }
/** `card` names the card whose Stop steps the notice is about; it goes when that card ends. */
interface Notice { tone: 'failed' | 'info'; text: string; card?: string; /** An address only the server browser can open. */ serverURL?: string }
type Confirmation =
  | { action: 'close'; target: DevBrowserCloseParams }
  | { action: 'reset'; target: DevBrowserResetParams }

function browserSurface(session: string): DevSurface {
  return { kind: 'browser', id: 'browser', incarnation: session }
}

// A lease read from the server carries more than the two fields a mutation takes.
function fenceOf(control: DevControlFence): DevControlFence {
  return { control_session_id: control.control_session_id, control_generation: control.control_generation }
}

function isConflict(cause: unknown): boolean {
  return cause instanceof ApiError && cause.code === codeConflict
}

function pageLabel(page: DevBrowserPage): string {
  if (page.title) return page.title
  return page.url && page.url !== 'about:blank' ? page.url.replace(/^https?:\/\//, '') : 'New page'
}

interface BrowserViewProps {
  runID: string
  /** Whom notes on the page are sent to, under the Session composer's rules. */
  agent: AgentTerminal
  agentName: string
  onCaptures: (opener: HTMLElement | null) => void
}

/** Stop steps of the card whose steps hold the page; what it says goes to the page's notice. */
function StopSteps({ cardID, onNotice }: { cardID: string; onNotice: (notice: Notice) => void }) {
  const { stop, press } = useDriveStop(cardID)
  const idle = stop.state === 'idle' || stop.state === 'failed'
  return (
    <Button variant="danger" size="sm" aria-disabled={!idle || undefined} onClick={() => {
      if (idle) void press().then((text) => onNotice({ tone: 'info', text, card: cardID }), (err: unknown) => onNotice({ tone: 'failed', text: message(err), card: cardID }))
    }}>Stop steps</Button>
  )
}

export function BrowserView(props: BrowserViewProps) {
  const identity = useStore((state) => state.identityKey)
  return <BrowserRoute key={`${identity}:${props.runID}`} {...props} />
}

function BrowserRoute({ runID, agent, agentName, onCaptures }: BrowserViewProps) {
  const run = useStore((state) => state.runs[runID])
  const tileFocused = useContext(FrameFocusContext)
  const cap = useCapability()
  const coarse = useMediaQuery(coarsePointer)
  const members = useStore((state) => state.members)
  const mergedInto = useStore((state) => state.mergedInto)
  const self = useStore((state) => state.info?.member.id)
  const preset = useStore((state) => state.browserPresets[runID])
  const setPreset = useStore((state) => state.setBrowserPreset)
  const request = useStore((state) => state.browserRequests[runID])
  const requestBrowser = useStore((state) => state.requestBrowser)
  const [controlSession] = useState(() => tabControlSession ??= crypto.randomUUID())
  const [status, setStatus] = useState<DevBrowserStatusResult | null>(null)
  const [readError, setReadError] = useState('')
  const [pages, setPages] = useState<DevBrowserPage[]>([])
  const [selected, setSelected] = useState('')
  const [unseen, setUnseen] = useState<string[]>([])
  const [controller, setController] = useState<DevController | null>(null)
  const [lease, setLease] = useState<Lease | null>(null)
  const [pending, setPending] = useState<'load' | 'work' | 'takeover' | null>(null)
  const [going, setGoing] = useState('')
  const [resizing, setResizing] = useState(false)
  const [notice, setNotice] = useState<Notice | null>(null)
  const noticeEnded = useStore((state) => !!notice?.card && !state.assistantConfirmations.some((card) => card.id === notice.card))
  useEffect(() => {
    if (noticeEnded) setNotice(null)
  }, [noticeEnded])
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const [focusedTab, setFocusedTab] = useState(0)
  const [annotating, setAnnotating] = useState(false)
  // Why this browser session cannot inspect, in its server's words.
  const [refused, setRefused] = useState<{ session: string; reason: string } | null>(null)
  const [logsOpen, setLogsOpen] = useState(false)
  const [seenLog, setSeenLog] = useState<Record<string, number>>({})
  const pick = useRef<BrowserPick>(null)
  const annotateToggle = useRef<HTMLButtonElement>(null)
  const [paneRef, pane] = useElementSize<HTMLDivElement>()
  const [roomRef, pageRoom] = useElementSize<HTMLDivElement>()
  const [barRef, bar] = useElementSize<HTMLDivElement>()
  const address = useRef<HTMLInputElement>(null)
  const guests = useRef<HTMLDivElement>(null)
  const hosting = useRef<PreviewHost | null>(null)
  const [host, setHost] = useState<PreviewHost | null>(null)
  const pinned = useStore((state) => state.browserOnServer[runID] === true)
  const setPinned = useStore((state) => state.setBrowserOnServer)
  const [failedHere, setFailedHere] = useState(false)
  const onServer = pinned || failedHere
  // Someone else's input is on its way in and the lease does not name them yet.
  const [yielded, setYielded] = useState(false)
  const settling = useRef(0)
  /** The page list and the driver were read since the pane opened or its browser moved. */
  const [read, setRead] = useState(false)
  /** Set by the pane's first action, its own opening included: from then on it opens nothing by itself. */
  const started = useRef(false)
  /** This pane's own opening is under way, which a window that loses focus must not leave without a page. */
  const opening = useRef(false)
  /** The preview this pane closed, which the server may still name for a moment. */
  const left = useRef('')
  const startedAt = useRef(0)
  const [hushed, setHushed] = useState('')
  const surfaceHandle = useRef<BrowserSurfaceHandle>(null)
  const menuTrigger = useRef<HTMLButtonElement>(null)
  // Gets the keyboard back when the confirmation closes, unless it was confirmed: a closed page takes its chip along.
  const asker = useRef<HTMLElement | null>(null)
  // Set by a menu item that moves focus itself once its work is done.
  const leavingMenu = useRef(false)
  const inFlight = useRef(false)
  /** This pane's own commands may reach the page now. */
  const commanding = useRef(false)
  const fitting = useRef(false)
  const alive = useRef(true)
  const reading = useRef(false)
  const owning = useRef<Promise<boolean> | null>(null)
  const lastSurface = useRef<DevSurface | null>(null)
  const mutation = useRef(0)
  const focused = useRef(!document.hidden)
  // True from focus or a key landing elsewhere in the dashboard until the
  // Browser is used again.
  const away = useRef(false)
  const held = useRef<Lease | null>(null)
  const acquiring = useRef<Promise<DevControlFence | null> | null>(null)
  const queued = useRef<{ typed: string; settle: (opened: boolean) => void } | null>(null)
  const known = useRef<Set<string> | null>(null)

  const page = pages.find((item) => item.page_id === selected) ?? null
  const selectedTab = Math.max(0, pages.findIndex((item) => item.page_id === selected))
  const surface = status?.session_id ? browserSurface(status.session_id) : null
  const other = controller && controller.control_session_id !== controlSession ? controller : null
  // The card whose browser steps your own Assistant runs on this page; another member's Assistant is not yours to stop.
  const driveCard = useStore((state) => other?.kind === 'assistant' && other.member_id === self
    ? state.assistantConfirmations.find((card) => (card.state === 'approved' || card.state === 'running') && driveStoppable(card.method, card.params)
      && (card.params as { run_id?: unknown }).run_id === runID && String((card.params as { action?: unknown }).action).startsWith('browser_'))?.id
    : undefined)
  const fence = lease?.fence ?? null
  const chosen = preset ? viewportPresets[preset] : undefined
  // A page on this computer fits what a notice leaves of the pane; a shared one is not resized for everyone over it.
  const target = chosen ?? paneViewport(host ? pageRoom : pane)
  const driverMember = resolveMember({ members, mergedInto }, other?.member_id ?? '').member
  const driverName = driverMember ? memberName({ members, mergedInto }, other?.member_id ?? '') : 'Another member'
  const driver = !other ? ''
    : other.kind === 'run_agent' ? 'The agent is driving'
      : other.kind === 'assistant' ? 'The Assistant is driving'
      : other.member_id === self ? 'You are driving in another tab'
        : `${driverName} is driving`
  const latest = useRef({ surface, other, driver, page, status, target })
  latest.current = { surface, other, driver, page, status, target }
  const logs = useBrowserLogs(runID, page)
  const newestLog = logs.entries.at(-1)?.sequence ?? 0
  const logKey = page ? `${page.session_id}:${page.page_id}` : ''
  const unseenLogs = logsOpen ? 0 : logs.entries.filter((entry) => entry.sequence > (seenLog[logKey] ?? 0)).length
  const unannotatable = !cap.hasMethod('dev.browser.inspect')
    ? 'This server does not serve dev.browser.inspect, so a page cannot be annotated. Update cloudfield-server.'
    : refused && refused.session === status?.session_id ? refused.reason : ''

  const hold = (next: Lease | null) => {
    held.current = next
    setLease(next)
  }
  // A lease is kept while the window has focus and the Browser is in use, or
  // an action that began there is still running.
  const wanted = () => alive.current && (opening.current || (focused.current && (!away.current || inFlight.current)))

  const release = useCallback(async (given: Lease | null = held.current) => {
    if (!given) return
    held.current = null
    mutation.current++
    if (alive.current) {
      setLease(null)
      setController(null)
    }
    settling.current++
    try {
      await api.devControlRelease({ run_id: runID, surface: given.surface, ...given.fence })
    } catch (cause) {
      // Stale means the lease was already taken or revoked, which is the aim.
      if (alive.current && !isConflict(cause)) setNotice({ tone: 'failed', text: message(cause) })
    } finally { settling.current-- }
  }, [runID])

  // A lease held here never expires and keeps the agent out, so it is given
  // up as soon as the Browser is not what is being used: the window loses
  // focus, or focus or a key lands elsewhere in the dashboard. A menu or a
  // dialog may be the Browser's own, so those are left alone; the
  // Assistant is never the Browser's, even as a dialog.
  useEffect(() => {
    focused.current = !document.hidden
    const shell = desktopBridge()?.preview
    const blur = () => {
      focused.current = false
      // An older shell does not say when the window is back, so the page's next press has to ask for the lease.
      if (!shell?.onWindowFocus && document.activeElement instanceof HTMLElement && guests.current?.contains(document.activeElement)) document.activeElement.blur()
      if (!opening.current) void release()
    }
    const stopBlur = shell?.onWindowBlur(blur)
    // The keyboard returns to the page it left without a DOM event.
    const stopFocus = shell?.onWindowFocus?.(() => {
      focused.current = true
      if (guests.current?.contains(document.activeElement)) void reuse.current()
    })
    const documentBlur = () => { if (!hosting.current) blur() }
    const focus = () => { focused.current = !document.hidden }
    const visibility = () => { if (document.hidden) blur(); else focus() }
    const elsewhere = (event: Event) => {
      if (!(event.target instanceof Element) || !event.target.closest('#assistant') && event.target.closest(`[data-browser="${runID}"], [role="menu"], [role="dialog"], [role="alertdialog"]`)) return
      away.current = true
      // An action still running keeps the lease it works under until it ends.
      if (!inFlight.current) void release()
    }
    // A wheel or a touch on the page moves no focus, and neither does a
    // click on a button in Safari.
    const back = (event: Event) => {
      if (event.target instanceof Element && event.target.closest(`[data-browser="${runID}"]`)) away.current = false
      else if (event.type === 'pointerdown' && event.target instanceof Element && event.target.closest('#assistant')) elsewhere(event)
    }
    const uses = ['focusin', 'pointerdown', 'wheel']
    window.addEventListener('blur', documentBlur)
    window.addEventListener('focus', focus)
    document.addEventListener('visibilitychange', visibility)
    document.addEventListener('focusin', elsewhere)
    document.addEventListener('keydown', elsewhere)
    for (const type of uses) document.addEventListener(type, back, { capture: true, passive: true })
    return () => {
      stopBlur?.()
      stopFocus?.()
      window.removeEventListener('blur', documentBlur)
      window.removeEventListener('focus', focus)
      document.removeEventListener('visibilitychange', visibility)
      document.removeEventListener('focusin', elsewhere)
      document.removeEventListener('keydown', elsewhere)
      for (const type of uses) document.removeEventListener(type, back, true)
      focused.current = false
      alive.current = false
      hosting.current?.close()
      hosting.current = null
      void release()
    }
  }, [release])

  // Who holds the browser is read on its own, from the last session the
  // status named: status and the page list wait behind a step that holds
  // the browser, such as an Assistant's wait, and the lease does not.
  const owner = useCallback(() => {
    // Resolves true once the holder it read is the one shown.
    const read = async () => {
      const version = mutation.current
      const session = lastSurface.current
      const holder = session ? (await api.devControlStatus({ run_id: runID, surface: session })).controller ?? null : null
      if (!alive.current || version !== mutation.current || session !== lastSurface.current) return false
      const mine = session && holder?.control_session_id === controlSession ? { surface: session, fence: fenceOf(holder) } : null
      if (mine && !wanted()) void release(mine)
      else {
        setController(holder)
        held.current = mine
        setLease((previous) => previous?.surface.incarnation === mine?.surface.incarnation && previous?.fence.control_generation === mine?.fence.control_generation ? previous : mine)
      }
      return true
    }
    return owning.current ??= read().finally(() => { owning.current = null })
  }, [runID, controlSession, release])

  const refresh = useCallback(async () => {
    if (reading.current) return
    reading.current = true
    const version = mutation.current
    try {
      const next = await api.devBrowserStatus({ run_id: runID })
      if (left.current && next.session_id === left.current) {
        setTimeout(() => { if (alive.current) void refresh() }, 250)
        return
      }
      const session = next.session_id ? browserSurface(next.session_id) : null
      if (session?.incarnation !== lastSurface.current?.incarnation) lastSurface.current = session
      // Take control acts on this status while a step still holds the page list.
      if (alive.current && version === mutation.current) setStatus(next)
      const [inventory, owned] = await Promise.all([
        next.running && next.session_id ? api.devBrowserPages({ run_id: runID, session_id: next.session_id }) : null,
        owner(),
      ])
      if (!alive.current || version !== mutation.current) return
      const shown = inventory?.selected_page_id ?? next.selected_page_id ?? ''
      const ids = (inventory?.pages ?? []).map((item) => item.page_id)
      const arrived = known.current ? ids.filter((id) => id !== shown && !known.current!.has(id)) : []
      known.current = new Set(ids)
      setStatus(next)
      setReadError('')
      setPages(inventory?.pages ?? [])
      if (owned) setRead(true)
      setSelected(shown)
      if (arrived.length) setUnseen((previous) => [...previous, ...arrived])
    } catch (cause) {
      if (alive.current) setReadError(message(cause))
    } finally { reading.current = false }
  }, [runID, owner])

  const ended = run ? isTerminal(run.status) : false
  const ports = usePorts(runID, !ended)
  const bridge = !ended && self && self === run?.member_id && cap.hasWS('dev/preview') ? desktopBridge()?.preview : undefined
  const local = host && host.session === status?.session_id ? host : null
  const website = (url: string) => {
    if (!URL.canParse(url)) return
    const parsed = new URL(url)
    if (!isRunLocal(url) && !ports?.list?.some((item) => `${parsed.protocol}//${portAddress(item)}` === parsed.origin)) return
    const port = Number(parsed.port || (parsed.protocol === 'https:' ? 443 : 80))
    return ports?.forwards?.find((item) => item.port === port && item.scheme)
  }
  const site = page && website(page.url)
  const external = site && new URL(forwardURL(site))
  if (external && page) {
    const address = new URL(page.url)
    external.pathname = address.pathname
    external.search = address.search
    external.hash = address.hash
  }
  useEffect(() => {
    alive.current = true
    void refresh()
    const timer = ended ? undefined : setInterval(() => {
      if (document.hidden) return
      void refresh()
      owner().catch(() => {})
    }, 1500)
    return () => { alive.current = false; clearInterval(timer) }
  }, [refresh, owner, ended])
  useEffect(() => {
    setUnseen((previous) => (previous.includes(selected) ? previous.filter((id) => id !== selected) : previous))
  }, [selected])
  useEffect(() => setFocusedTab(selectedTab), [selectedTab])
  const paged = page !== null
  useEffect(() => {
    if (!paged) setAnnotating(false)
  }, [paged])
  useEffect(() => {
    if (logsOpen && logKey) setSeenLog((seen) => (seen[logKey] === newestLog ? seen : { ...seen, [logKey]: newestLog }))
  }, [logsOpen, logKey, newestLog])

  const acquire = async (given: DevSurface, takeover: boolean, expected: number): Promise<DevControlFence | null> => {
    mutation.current++
    settling.current++
    try {
      const result = await api.devControlAcquire({ run_id: runID, surface: given, control_session_id: controlSession, expected_generation: expected, takeover })
      if (!result.controller) return null
      const next = { surface: given, fence: fenceOf(result.controller) }
      if (!wanted()) {
        await release(next)
        return null
      }
      hold(next)
      setController(result.controller)
      return next.fence
    } catch (cause) {
      if (!alive.current) return null
      // A takeover refused because the holder changed reads control again: a page nobody holds is taken as any
      // first action takes it, and whoever holds it now shows in the driver row with Take control.
      const now = takeover && isConflict(cause) ? await api.devControlStatus({ run_id: runID, surface: given }).catch(() => null) : null
      if (!alive.current) return null
      if (now && !now.controller) return await acquire(given, false, 0)
      if (now) setController(now.controller)
      // Losing a free lease to someone quicker is not an error: the next read names them.
      else if (takeover || !isConflict(cause)) setNotice({ tone: 'failed', text: message(cause) })
      void refresh()
      return null
    } finally {
      mutation.current++
      settling.current--
    }
  }

  /** The lease, taken first when nobody holds it. Null when someone else does. */
  const ensureControl = (): Promise<DevControlFence | null> => {
    if (held.current) return Promise.resolve(held.current.fence)
    const now = latest.current
    if (now.other) setNotice({ tone: 'info', text: `${now.driver}. Take control to use the page.` })
    if (now.other || !now.surface) return Promise.resolve(null)
    return acquiring.current ??= acquire(now.surface, false, 0).finally(() => { acquiring.current = null })
  }

  /** The page on this computer took a press or a key, which the shell's window has focus for. */
  const use = () => {
    focused.current = true
    away.current = false
    return ensureControl()
  }
  const reuse = useRef(use)
  reuse.current = use

  const perform = async (operation: () => Promise<void>, kind: 'load' | 'work' | 'takeover' = 'work') => {
    if (inFlight.current) return
    started.current = true
    inFlight.current = true
    setPending(kind)
    setNotice(null)
    mutation.current++
    try {
      await surfaceHandle.current?.lift()
      commanding.current = true
      await operation()
    } catch (cause) { if (alive.current) setNotice({ tone: 'failed', text: message(cause) }) }
    finally {
      commanding.current = false
      mutation.current++
      // An action that outlasted its user's stay gives the lease back.
      if (away.current) await release()
      inFlight.current = false
      if (alive.current) {
        setPending(null)
        if (!queued.current) await refresh()
      }
    }
  }
  const drive = (operation: (held: DevControlFence) => Promise<void>, kind?: 'load' | 'work') => perform(async () => {
    const taken = await ensureControl()
    if (taken) await operation(taken)
  }, kind)
  const updatePage = (next: DevBrowserPage) => {
    mutation.current++
    setPages((previous) => previous.map((item) => item.page_id === next.page_id && item.session_id === next.session_id && item.page_revision <= next.page_revision ? next : item))
  }

  const stopHosting = (reason?: string) => {
    left.current = hosting.current?.session ?? ''
    hosting.current?.close()
    hosting.current = null
    setHost(null)
    setRead(false)
    hold(null)
    setController(null)
    setPages([])
    setStatus(null)
    mutation.current++
    if (reason) {
      const again = performance.now() - startedAt.current > settledAfter
      if (again) started.current = false
      else setFailedHere(true)
      setNotice({ tone: 'info', text: `${reason} ${again ? 'Opening it again.' : 'Using the server browser.'}` })
    }
    void refresh()
  }
  const toServer = (url?: string) => {
    setPinned(runID, true)
    setNotice(null)
    stopHosting()
    if (url) requestBrowser(runID, url)
  }
  /** Someone else drives now. Their name follows once the server has settled whose lease it is. */
  const yieldInput = () => {
    const given = lastSurface.current
    mutation.current++
    hold(null)
    setYielded(true)
    void (async () => {
      for (let attempt = 0; given && alive.current && attempt < 5; attempt++) {
        const now = (await api.devControlStatus({ run_id: runID, surface: given })).controller ?? null
        if (now?.control_session_id !== controlSession) {
          mutation.current++
          return setController(now)
        }
        await new Promise((resolve) => setTimeout(resolve, 200))
      }
    })().catch(() => {}).finally(() => setYielded(false))
  }
  /** Forwards an address of the session to this computer. False when there is no site to forward. */
  const forwarded = async (url: string) => {
    if (website(url)) return true
    if (!isRunLocal(url) || !cap.hasLocal('forward.site')) return false
    const { port, protocol } = new URL(url)
    try {
      await api.localForwardSite(`run:${runID}`, Number(port || (protocol === 'https:' ? 443 : 80)), true)
    } catch { return false }
    refreshForwards()
    return true
  }
  useEffect(() => {
    if (host && !bridge) stopHosting()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bridge, host])

  const openPage = async (url: string, startLocal = false): Promise<boolean> => {
    const now = latest.current
    let session = now.status?.session_id
    let taken: DevControlFence | null
    if (bridge && !hosting.current && (startLocal || (!session && !onServer && await forwarded(url)))) {
      if (held.current) await release()
      // The pane may have closed while its site was being forwarded.
      if (!alive.current || !guests.current) return false
      const preview = new PreviewHost(guests.current, bridge, runID, (command) => {
        if (hosting.current !== preview || (command ? commanding.current : settling.current)) return false
        yieldInput()
        return true
      }, (reason) => { if (hosting.current === preview) stopHosting(reason) },
      (next) => { if (alive.current && hosting.current === preview) updatePage(next) })
      hosting.current = preview
      startedAt.current = performance.now()
      try {
        session = await preview.connected
      } catch (cause) {
        if (hosting.current !== preview) return false
        hosting.current = null
        setFailedHere(true)
        setNotice({ tone: 'info', text: `${message(cause)} Using the server browser.` })
        return !startLocal && !session && now.status?.available
          ? openWithControl(url, undefined, { control_session_id: controlSession, control_generation: 0 }) : false
      }
      if (hosting.current !== preview) return false
      setHost(preview)
      lastSurface.current = browserSurface(session)
      setStatus({ available: true, running: true, session_id: session, state: 'running' })
      setPages([])
      taken = await acquire(browserSurface(session), false, 0)
      if (!isRunLocal(url)) {
        const mapped = new URL(url)
        mapped.hostname = 'localhost'
        url = mapped.href
      }
    } else {
      taken = session ? await ensureControl() : { control_session_id: controlSession, control_generation: 0 }
    }
    return openWithControl(url, session, taken)
  }
  const openWithControl = async (url: string, session: string | undefined, taken: DevControlFence | null) => {
    const now = latest.current
    if (!taken) return false
    const result = await api.devBrowserOpen({ run_id: runID, session_id: session, ...taken, url, width: now.target?.width, height: now.target?.height })
    const next = { surface: browserSurface(result.page.session_id), fence: fenceOf(result.control) }
    if (!wanted()) {
      await release(next)
      return true
    }
    hold(next)
    setStatus((previous) => previous && { ...previous, running: true, state: 'running', session_id: result.page.session_id })
    setPages((previous) => [...previous.filter((item) => item.page_id !== result.page.page_id), result.page])
    setSelected(result.page.page_id)
    return true
  }
  const go = async (typed: string): Promise<boolean> => {
    const url = normalizeAddress(typed)
    if (!url || (!latest.current.status?.available && !(bridge && website(url)))) return false
    if (hosting.current && !isRunLocal(url) && !website(url)) {
      setNotice({ tone: 'info', text: 'The preview on this computer opens only this session’s own sites.', serverURL: url })
      return false
    }
    if (inFlight.current) {
      // Enter during another action waits for it; only the latest one waits.
      queued.current?.settle(false)
      return new Promise((settle) => { queued.current = { typed, settle } })
    }
    let opened = false
    setGoing(url)
    await perform(async () => {
      const shown = latest.current.page
      if (!shown) opened = await openPage(url)
      else {
        const taken = await ensureControl()
        if (!taken) return
        if (hosting.current) await forwarded(url)
        const result = await api.devBrowserNavigate({ run_id: runID, session_id: shown.session_id, page_id: shown.page_id, page_revision: shown.page_revision, ...taken, direction: 'url', url, timeout_ms: 15000 })
        updatePage(result.page)
        opened = true
      }
    }, 'load')
    if (!alive.current) return false
    setGoing((current) => (current === url ? '' : current))
    return opened
  }
  const focusPage = () => {
    // Focus that has moved on since Enter stays where it went, also when it
    // moves in the frame before the page takes it: a popover opened then
    // closes when focus leaves it.
    if (document.activeElement !== address.current) return
    address.current?.blur()
    if (window.matchMedia?.(coarsePointer).matches) return
    requestAnimationFrame(() => {
      if (document.activeElement === document.body) surfaceHandle.current?.focus()
    })
  }
  // A port picked in the pane goes the way of an address typed and entered:
  // the field takes focus and hands it to the page once the port is open.
  const openPort = (typed: string) => {
    if (!window.matchMedia?.(coarsePointer).matches) address.current?.focus()
    void go(typed).then((opened) => { if (opened) focusPage() })
  }
  const navigate = (direction: 'back' | 'forward' | 'reload') => {
    if (!page) return
    void drive(async (taken) => {
      const result = await api.devBrowserNavigate({ run_id: runID, session_id: page.session_id, page_id: page.page_id, page_revision: page.page_revision, ...taken, direction, timeout_ms: 15000 })
      updatePage(result.page)
    }, 'load')
  }
  const selectPage = (next: DevBrowserPage) => void drive(async (taken) => {
    await api.devBrowserAction({ run_id: runID, session_id: next.session_id, page_id: next.page_id, page_revision: next.page_revision, ...taken, action: 'select' })
    setSelected(next.page_id)
  })
  const choosePreset = async (value: string) => {
    if (!local && latest.current.surface && !(await ensureControl())) return
    setPreset(runID, value === 'fit' ? null : value)
  }
  const takeOver = () => {
    // A takeover lands once the holder's running step returns, such as a page load.
    if (surface && other) void perform(async () => { await acquire(surface, true, other.control_generation) }, 'takeover')
  }
  const screenshot = () => {
    if (!page) return
    void perform(async () => {
      const { artifact } = await api.devBrowserScreenshot({ run_id: runID, session_id: page.session_id, page_id: page.page_id, page_revision: page.page_revision })
      // Its card is where it gets words, goes to the agent, or is kept as evidence.
      addNote(runID, { kind: 'screenshot', id: artifact.id, body: '', page: { url: page.url, width: artifact.width, height: artifact.height }, artifact })
      setAnnotating(true)
    })
  }
  const annotate = (on: boolean) => {
    if (on && unannotatable) setNotice({ tone: 'failed', text: unannotatable })
    if (on && (!page || unannotatable)) return
    // Leaving keeps what an open card holds and drops one left empty.
    if (!on) closeNotes(runID)
    // A press the page still holds could not be released once the pointer picks.
    else void surfaceHandle.current?.lift()
    setAnnotating(on)
    // The keyboard leaves the page with the pointer: a key typed while picking is not for the app.
    if (on) annotateToggle.current?.focus()
  }

  const newPage = () => {
    if (inFlight.current) return
    leavingMenu.current = true
    void perform(async () => {
      let opened = false
      try { opened = await openPage('') }
      finally { if (!away.current) (opened ? address : menuTrigger).current?.focus() }
    }, 'load')
  }

  const ask = async (action: Confirmation['action'], from: HTMLElement | null = menuTrigger.current) => {
    asker.current = from
    setNotice(null)
    const taken = await ensureControl()
    const now = latest.current
    const session = now.status?.session_id
    if (!alive.current) return
    if (taken && session && action === 'reset') setConfirmation({ action, target: { run_id: runID, session_id: session, ...taken } })
    else if (taken && now.page && now.status?.running) setConfirmation({ action: 'close', target: { run_id: runID, session_id: now.page.session_id, page_id: now.page.page_id, page_revision: now.page.page_revision, ...taken } })
    else if (!away.current) from?.focus()
  }
  const confirmationCurrent = Boolean(confirmation && fence
    && status?.session_id === confirmation.target.session_id
    && fence.control_session_id === confirmation.target.control_session_id
    && fence.control_generation === confirmation.target.control_generation
    && (confirmation.action === 'reset' || (status.running
      && page?.session_id === confirmation.target.session_id
      && page.page_id === confirmation.target.page_id
      && page.page_revision === confirmation.target.page_revision)))
  const confirm = () => {
    if (!confirmation || !confirmationCurrent || !focused.current) return
    const captured = confirmation
    void perform(async () => {
      if (captured.action === 'close') await api.devBrowserClose(captured.target)
      else {
        const fresh = await api.devBrowserReset(captured.target)
        setStatus((previous) => previous && { ...previous, session_id: fresh.session_id, selected_page_id: undefined })
        setPages([])
        setController(null)
        hold(null)
      }
      asker.current = null
      setConfirmation(null)
    })
  }

  useEffect(() => {
    if (!page || !target || (page.width === target.width && page.height === target.height)) return
    if (local) {
      if (other || yielded) return
      // A page that moved on meanwhile is sized once its new revision is read.
      const soon = setTimeout(() => void local.resize(page, target).then((result) => { if (alive.current) updatePage(result.page) }, () => {}), localFitDelay)
      return () => clearTimeout(soon)
    }
    if (!fence) return
    let timer = setTimeout(function apply() {
      if (inFlight.current || fitting.current || (surfaceHandle.current && !surfaceHandle.current.idle())) {
        timer = setTimeout(apply, fitDelay)
        return
      }
      fitting.current = true
      setResizing(true)
      api.devBrowserViewport({ run_id: runID, session_id: page.session_id, page_id: page.page_id, page_revision: page.page_revision, ...fence, width: target.width, height: target.height })
        .then((result) => { if (alive.current) updatePage(result.page) }, (cause: unknown) => {
          if (!alive.current) return
          // A stale revision is retried by the read it triggers.
          if (!isConflict(cause)) setNotice({ tone: 'failed', text: message(cause) })
          void refresh()
        })
        .finally(() => {
          fitting.current = false
          if (alive.current) setResizing(false)
        })
    }, fitDelay)
    return () => clearTimeout(timer)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [local, !other && !yielded, fence?.control_generation, page?.page_id, page?.page_revision, page?.width, page?.height, target?.width, target?.height])

  // Run from an effect so the queued address sees the page and session the
  // finished action left, which an open or a navigation has only just set.
  useEffect(() => {
    const next = queued.current
    if (pending || !next) return
    queued.current = null
    void go(next.typed).then(next.settle)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pending])
  // What was asked of this Browser from outside it: an address from
  // openRunLink, or '' for the address bar alone.
  useEffect(() => {
    if (request === undefined || !status) return
    requestBrowser(runID, null)
    if (request) void go(request)
    else address.current?.focus()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [request, status === null])

  useEffect(() => {
    if (page && page.url !== 'about:blank') rememberAddress(runID, page.url)
  }, [runID, page?.url])
  // On the desktop the page runs here without being asked: the one the session shows, else the one last open here, else
  // the only site there is. Once per pane, so a page a person closes stays closed.
  const sites = ports?.forwards?.filter((item) => item.scheme) ?? []
  const last = lastAddress(runID)
  const opensHere = !bridge || !read || onServer || local || other || lease || !status || status.session_id?.startsWith('preview-') || request !== undefined ? undefined
    : page ? (site ? page.url : undefined)
      : last && website(last) ? last
        : sites.length === 1 ? `${sites[0]!.scheme}://localhost:${sites[0]!.port}/` : undefined
  useEffect(() => {
    if (!opensHere || pending || started.current) return
    // Nobody has used the page yet, so the lease that opens it is given straight back.
    away.current = true
    void perform(async () => {
      opening.current = true
      try { await openPage(opensHere, true) }
      finally { opening.current = false }
      // An address field nobody has typed in gives way to the page's address.
      if (document.activeElement === address.current && address.current?.value === '') address.current.blur()
    }, 'load')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [opensHere, pending])

  const empty = Boolean(status?.available) && !page
  useEffect(() => {
    if (tileFocused && empty && !opensHere && !window.matchMedia?.(coarsePointer).matches) address.current?.focus()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [empty])

  const chord = (act: () => void) => (event: KeyboardEvent) => {
    // The page must not also receive a key the toolbar acted on.
    event.preventDefault()
    event.stopPropagation()
    act()
  }
  useKeybindings('browser', tileFocused ? {
    'browser-reload': chord(() => navigate('reload')),
    'browser-back': chord(() => navigate('back')),
    'browser-forward': chord(() => navigate('forward')),
    'browser-annotate': chord(() => annotate(!annotating)),
  } : {})
  // Escape leaves a run, and the table gives a key to one binding. While a
  // page is annotated this answers it first, wherever in the run focus is;
  // a card, a menu or a dialog keeps its own Escape, and New session over the run its own.
  const covered = useContext(CoveredRoute) !== null
  useEffect(() => {
    if (!annotating || !tileFocused || covered) return
    const leave = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented || keyboardBusy(event)) return
      event.preventDefault()
      annotate(false)
    }
    window.addEventListener('keydown', leave, true)
    return () => window.removeEventListener('keydown', leave, true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [annotating, tileFocused, covered])

  const waiting = useDelayed(!status && !readError)
  if (!run) return <MissingRun runId={runID} tiled />
  const loading = pending === 'load'
  const blockedHost = local && page ? local.selectedTab(page)?.page.blocked_host : undefined
  const switchShown = Boolean(bridge && (local || (site && !status?.session_id?.startsWith('preview-'))))
  // A touch control is half as wide again as a mouse one.
  const room = bar.width / (coarse ? 1.5 : 1) - (external ? 30 : 0) - (lease && !local ? 28 : 0)
  // Narrow, Annotate starts from Browser actions, and while it is on its toggle
  // takes the place of Keyboard, which a page being annotated has no use for.
  const narrow = bar.width > 0 && room < narrowBelow
  const compact = bar.width > 0 && room < compactBelow
  const tight = bar.width > 0 && room < tightBelow
  const wide = bar.width === 0 || room >= wideFrom
  const missingSite = local && page && isRunLocal(page.url) && ports?.forwards && !site
  const shownNotice = confirmation ? null : notice ?? (status && readError ? { tone: 'failed' as const, text: readError }
    : missingSite ? { tone: 'info' as const, text: 'This site is not forwarded. Check Ports, then reload when it is available.' }
      : blockedHost && blockedHost !== hushed ? { tone: 'info' as const, text: `Blocked here: ${blockedHost}. Parts of this page may be missing.`, serverURL: page!.url } : null)
  const ViewportIcon = chosen?.Icon ?? MonitorSmartphone
  const viewportItems = (
    <MenuRadioGroup value={chosen ? preset : 'fit'} onValueChange={(value) => void choosePreset(value)}>
      <MenuRadioItem value="fit">Fit the pane</MenuRadioItem>
      {Object.entries(viewportPresets).map(([id, size]) => (
        <MenuRadioItem key={id} value={id}>
          {size.label}
          <span className="ml-auto pl-4 text-ui-sm text-muted tabular-nums">{size.width} × {size.height}</span>
        </MenuRadioItem>
      ))}
    </MenuRadioGroup>
  )

  const selfMember = resolveMember({ members, mergedInto }, self ?? '').member
  const shareHere = () => {
    if (local || !page) return
    setPinned(runID, false)
    setFailedHere(false)
    void perform(async () => { await openPage(page.url, true) }, 'load')
  }
  const PlaceIcon = local ? Monitor : Server
  // The page's ring and the driver row take the driver's identity: a person's colour, or the working colour for an agent.
  const driverColour = other?.kind === 'member' ? memberColor(driverMember) : 'var(--state-working)'

  return <div data-browser={runID} className="flex h-full min-h-0 min-w-0 flex-col">
    <HeadTools ref={barRef} label="Browser" data-browser={runID} className="relative gap-0.5">
      <Button variant="ghost" size="icon" label="Back" hint={`Back / ${shortcutLabel('browser-back')}`} aria-disabled={!page || undefined} onClick={() => navigate('back')}><ArrowLeft /></Button>
      {!compact && <Button variant="ghost" size="icon" label="Forward" hint={`Forward / ${shortcutLabel('browser-forward')}`} aria-disabled={!page || undefined} onClick={() => navigate('forward')}><ArrowRight /></Button>}
      <Button variant="ghost" size="icon" label={loading ? 'Loading' : 'Reload'} hint={loading ? 'Loading' : `Reload / ${shortcutLabel('browser-reload')}`} aria-disabled={!page || loading || undefined} onClick={() => navigate('reload')}>
        {loading || page?.loading ? <Spinner label="Page loading" className="size-3.75" /> : <RotateCw />}
      </Button>
      <AddressBar url={page && page.url !== 'about:blank' ? page.url : ''} going={going} disabled={!status?.available} ports={page ? ports?.list ?? [] : []} input={address} onSubmit={go} onOpened={focusPage}
        loading={loading || page?.loading}
        compact={compact}
        place={<Tooltip content={local ? 'Runs on this computer' : 'Runs on the server, beside the session'}><span role="img" aria-label={local ? 'Runs on this computer' : 'Runs on the server'} className="pointer-events-auto flex"><PlaceIcon /></span></Tooltip>}
        trailing={wide && (
          <Menu>
            <MenuTrigger asChild>
              <Button variant="ghost" size="sm" aria-label="Viewport" hint="Viewport" className="h-5.5 w-20 justify-start gap-1 rounded-full px-1.5 text-ui-sm font-normal coarse:h-9">
                <ViewportIcon />
                <span className="min-w-0 truncate">{chosen?.label ?? 'Fit'}</span>
              </Button>
            </MenuTrigger>
            <MenuContent align="end">{viewportItems}</MenuContent>
          </Menu>
        )} />
      {external && !narrow && <a className={buttonVariants({ size: 'icon', variant: 'ghost' })} href={external.href} target="_blank" rel="noreferrer"
        aria-label="Open in my browser" title={`Open ${external.href} in my browser`}><ExternalLink /></a>}
      <PortsControl runID={runID} ports={ports} available={Boolean(status?.available || (bridge && ports?.forwards?.some((item) => item.scheme)))} onOpen={openPort} />
      {!(narrow && annotating) && <Button variant="ghost" size="icon" label="Keyboard" className="hidden coarse:inline-flex" aria-disabled={!page || undefined} onClick={() => surfaceHandle.current?.focus()}><Keyboard /></Button>}
      {(!narrow || annotating) && (
        <Button ref={annotateToggle} variant="ghost" size="icon" label="Annotate" hint={unannotatable || `Annotate for the agent / ${shortcutLabel('browser-annotate')}`}
          aria-pressed={annotating} aria-disabled={!page || (unannotatable !== '' && !annotating) || undefined} onClick={() => annotate(!annotating)}><MessageSquarePlus /></Button>
      )}
      {!tight && <Button variant="ghost" size="icon" label="Screenshot" aria-disabled={!page || undefined} onClick={() => { if (page) screenshot() }}><Camera /></Button>}
      {!compact && (
        <Button variant="ghost" size="sm" aria-label="Console and network" hint={unseenLogs ? `Console and network: ${unseenLogs} new` : 'Console and network'}
          aria-pressed={logsOpen} aria-disabled={!page || undefined} className="min-w-7 gap-1 px-1.5" onClick={() => { if (page) setLogsOpen(!logsOpen) }}>
          <Bug className="size-3.75 text-current" />
          {unseenLogs > 0 && <span className="text-ui-sm font-semibold text-state-failed tabular-nums">{unseenLogs}</span>}
        </Button>
      )}
      <Menu>
        <MenuTrigger asChild>
          <Button ref={menuTrigger} variant="ghost" size="icon" label="Browser actions">
            <Ellipsis />
            {compact && unseenLogs > 0 && <UnreadMark className="absolute top-1 right-1 bg-state-failed" />}
          </Button>
        </MenuTrigger>
        <MenuContent
          align="end"
          onCloseAutoFocus={(event) => {
            if (!leavingMenu.current) return
            leavingMenu.current = false
            event.preventDefault()
          }}
        >
          {!wide && <>
            <MenuLabel>Viewport</MenuLabel>
            {viewportItems}
            <MenuSeparator />
          </>}
          {compact && <MenuItem icon={<ArrowRight />} disabled={!page} onSelect={() => navigate('forward')}>Forward</MenuItem>}
          {narrow && !annotating && <MenuItem icon={<MessageSquarePlus />} disabled={!page} onSelect={() => annotate(true)}>Annotate</MenuItem>}
          <MenuItem icon={<Plus />} disabled={!status?.available} onSelect={newPage}>New page</MenuItem>
          <MenuItem icon={<Camera />} disabled={!page} onSelect={screenshot}>Screenshot</MenuItem>
          {narrow && external && <MenuItem icon={<ExternalLink />} onSelect={() => window.open(external.href, '_blank', 'noopener,noreferrer')}>Open in my browser</MenuItem>}
          {compact && <MenuItem icon={<Bug />} disabled={!page} onSelect={() => setLogsOpen(!logsOpen)}>{logsOpen ? 'Hide console and network' : unseenLogs ? `Console and network (${unseenLogs} new)` : 'Console and network'}</MenuItem>}
          {switchShown && <>
            <MenuSeparator />
            <MenuLabel>Page runs on</MenuLabel>
            <MenuRadioGroup value={local ? 'desktop' : 'server'} onValueChange={(value) => { if (value === 'desktop') shareHere(); else if (local) toServer() }}>
              <MenuRadioItem value="desktop" description="Quick; opens this session’s own sites" disabled={!local && (!!other || !!pending)}>This computer</MenuRadioItem>
              <MenuRadioItem value="server" description="Slower; opens any site" disabled={!!pending}>Server browser</MenuRadioItem>
            </MenuRadioGroup>
          </>}
          {lease && <MenuItem icon={<Undo2 />} onSelect={() => void release()}>Release control</MenuItem>}
          <MenuSeparator />
          <MenuItem icon={<X />} disabled={!page} onSelect={() => { leavingMenu.current = true; void ask('close') }}>Close page…</MenuItem>
          <MenuItem icon={<RotateCcw />} tone="danger" disabled={!surface} onSelect={() => { leavingMenu.current = true; void ask('reset') }}>Reset browser…</MenuItem>
        </MenuContent>
      </Menu>
      {lease && !local && (
        <span className="flex shrink-0 items-center gap-1.5 pr-1 pl-1.5 text-ui-sm text-muted">
          <span role="img" aria-label="You are driving" className="grid place-items-center"><Avatar name={selfMember ? memberName({ members, mergedInto }, self ?? '') : 'You'} member={selfMember} control /></span>
          <span aria-hidden className="hidden @3xl:inline">You are driving</span>
        </span>
      )}
    </HeadTools>
    {pages.length > 1 && (
      <div className="flex shrink-0 items-center gap-0.5 border-b border-seam px-1.5 py-1">
        <div role="tablist" aria-label="Pages" className="flex min-w-0 items-center gap-0.5 overflow-x-auto [scrollbar-width:none]">
          {pages.map((item, index) => {
            const fresh = unseen.includes(item.page_id)
            const current = item.page_id === selected
            return (
              <div key={item.page_id} className={cn('flex min-w-0 shrink-0 items-center rounded-control transition-colors motion-reduce:transition-none', current ? 'bg-chosen pr-0.5 shadow-chosen' : 'hover:bg-hover')}>
                <Button
                  role="tab"
                  variant="ghost"
                  size="sm"
                  aria-selected={current}
                  aria-label={fresh ? `${pageLabel(item)} (new)` : undefined}
                  tabIndex={index === focusedTab ? 0 : -1}
                  className={cn(headChip, 'max-w-48 hover:bg-transparent aria-selected:bg-transparent aria-selected:shadow-none', current && 'pr-1')}
                  onFocus={() => setFocusedTab(index)}
                  onKeyDown={(event) => onTabListKeyDown(event, pages.length, focusedTab, setFocusedTab)}
                  onClick={() => { if (!current) selectPage(item) }}
                >
                  {item.loading ? <Spinner /> : <Globe aria-hidden />}
                  <span className="min-w-0 truncate">{pageLabel(item)}</span>
                  {fresh && <UnreadMark />}
                </Button>
                {current && <Button variant="ghost" size="icon-sm" label={`Close ${pageLabel(item)}`} tabIndex={-1} className="size-5 coarse:size-11 [&_svg]:size-3" aria-disabled={!page || undefined} onClick={(event) => { if (page) void ask('close', event.currentTarget) }}><X /></Button>}
              </div>
            )
          })}
        </div>
        <Button variant="ghost" size="icon-sm" label="New page" aria-disabled={!status?.available || undefined} onClick={() => { if (status?.available) newPage() }}><Plus /></Button>
      </div>
    )}
    {other && (
      <div role="status" className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-b border-seam py-1.5 pr-2 pl-2.5" style={{ backgroundColor: `color-mix(in srgb, ${driverColour ?? 'var(--text)'} var(--tone-wash), transparent)` }}>
        <span className="flex min-w-24 flex-1 items-center gap-2">
          {other.kind === 'run_agent'
            ? <AgentGlyph agent={run.harness ?? ''} className="text-state-working" />
            : other.kind === 'assistant'
              ? <Sparkles aria-hidden className="size-3.5 shrink-0 text-state-working" />
              : <Avatar name={driverName} member={driverMember} control />}
          <span className="min-w-0 flex-1 truncate text-ui font-medium">{driver}</span>
        </span>
        <span className="ml-auto flex flex-wrap items-center gap-2 *:grow">
          <Button variant="secondary" size="sm" aria-disabled={pending !== null || undefined} onClick={takeOver}>
            {pending === 'takeover' ? (page?.loading ? 'Taking control when the page finishes loading' : 'Taking control') : 'Take control'}
          </Button>
          {driveCard && <StopSteps key={driveCard} cardID={driveCard} onNotice={setNotice} />}
        </span>
      </div>
    )}
    <FeedbackBar run={run} agent={agent} agentName={agentName} />
    {/* The fit size takes in the notice row, so a notice scales the page down a little instead of resizing it for everyone. */}
    <div ref={paneRef} className="flex min-h-0 min-w-0 flex-1 flex-col">
      {shownNotice && (
        <div role={shownNotice.tone === 'failed' ? 'alert' : 'status'} className={cn('flex shrink-0 animate-fade-in items-start gap-2 border-b border-seam py-1.5 pr-1.5 pl-2.5 text-ui-sm text-text motion-reduce:animate-none', shownNotice.tone === 'failed' && 'bg-state-failed/(--tone-wash)')}>
          {shownNotice.tone === 'failed' ? <span className="flex h-lh shrink-0 items-center"><CircleX aria-hidden className="size-3.5 shrink-0 text-state-failed" /></span> : <span className={cn('flex h-lh shrink-0 items-center', shownNotice.serverURL && 'mt-1.25')}><Info aria-hidden className="size-3.5 shrink-0 text-icon-faint" /></span>}
          <span className={cn('min-w-0 flex-1 break-words', shownNotice.serverURL ? 'py-1.25' : 'py-px')}>{shownNotice.text}</span>
          {shownNotice.serverURL && <Button variant="secondary" size="sm" onClick={() => toServer(shownNotice.serverURL)}>Open in the server browser</Button>}
          {(notice || shownNotice.serverURL) && <Button variant="ghost" size="icon-sm" label="Dismiss" onClick={() => { if (notice) setNotice(null); else if (blockedHost) setHushed(blockedHost) }}><X /></Button>}
        </div>
      )}
      <div ref={roomRef} style={other && page ? { '--driver': driverColour } as React.CSSProperties : undefined}
        className={cn('relative min-h-0 min-w-0 flex-1', other && page && 'after:pointer-events-none after:absolute after:inset-0 after:z-10 after:outline-[1.5px] after:-outline-offset-[1.5px] after:outline-(--driver) after:outline-solid')}>
        {bridge && <div ref={guests} className="absolute inset-0 overflow-hidden pointer-events-none" />}
        {page && local ? (
          <PreviewSurface ref={surfaceHandle} host={local} runID={runID} page={page} free={!other && !yielded}
            acquire={use} pick={annotating && !unannotatable ? pick : undefined}
            onBlocked={() => setNotice({ tone: 'info', text: `${driver}. Take control to use the page.` })}
            onError={(text) => { setNotice({ tone: 'failed', text }); void refresh() }} />
        ) : page ? (
          <BrowserSurface key={`${page.session_id}:${page.page_id}`} ref={surfaceHandle} runID={runID} page={page} control={fence}
            free={!other} acquire={ensureControl} paused={pending !== null || resizing} pick={annotating && !unannotatable ? pick : undefined}
            onBlocked={() => setNotice({ tone: 'info', text: `${driver}. Take control to use the page.` })}
            onError={(text) => { setNotice({ tone: 'failed', text }); void refresh() }}
            onNavigated={() => void refresh()} onPage={updatePage} />
        ) : (
          <div className="h-full overflow-y-auto">
            {!status ? (readError
              ? <EmptyState icon={<CircleAlert />} title="Browser unavailable"><span role="alert" className="break-words">{readError}</span></EmptyState>
              : waiting && <EmptyState icon={<Spinner size={16} />} title="Checking the browser" />
            ) : loading || status.state === 'creating' ? (
              <EmptyState icon={<Spinner size={16} />} title={stateTitles.creating}>{hosting.current ? 'Opening a shared preview on this computer.' : 'The first page takes longer: the server is starting a browser beside the session.'}</EmptyState>
            ) : status.available || (bridge && ports?.forwards?.some((item) => item.scheme)) ? (
              <OpenAPage runID={runID} ports={ports} onOpen={openPort} />
            ) : (
              <EmptyState
                icon={status.state === 'paused' ? <Pause /> : status.state === 'session_lost' ? <Unplug /> : <CircleAlert />}
                title={stateTitles[status.state] ?? 'Browser unavailable'}
                action={surface && status.state !== 'paused' && <Button variant="secondary" onClick={() => void ask('reset')}>Reset browser…</Button>}
              >
                {status.reason && <span role="alert" className="break-words">{status.reason}</span>}
              </EmptyState>
            )}
          </div>
        )}
        {annotating && page && (
          <AnnotateLayer key={`notes:${page.session_id}:${page.page_id}`} ref={pick} runID={runID} page={page} surface={surfaceHandle} picking={!unannotatable}
            onUnavailable={(reason) => {
              setRefused({ session: page.session_id, reason })
              annotate(false)
              setNotice({ tone: 'failed', text: reason })
            }}
            onNotice={(text) => setNotice({ tone: 'info', text })} onCaptures={onCaptures} />
        )}
      </div>
    </div>
    {logsOpen && page && <LogStrip runID={runID} logs={logs} onClose={() => setLogsOpen(false)} />}
    <AlertDialog open={confirmation !== null} onOpenChange={(open) => { if (!open && !inFlight.current) setConfirmation(null) }}>
      <AlertDialogContent onCloseAutoFocus={(event) => { event.preventDefault(); (asker.current?.isConnected ? asker.current : menuTrigger.current)?.focus() }}>
        <AlertDialogHeader>
          <AlertDialogTitle>{confirmation?.action === 'close' ? 'Close shared page?' : 'Reset shared browser?'}</AlertDialogTitle>
          <AlertDialogDescription>{confirmation?.action === 'close'
            ? 'Close this shared page for everyone? Other pages and the browser remain.'
            : 'All pages, cookies and logins will be lost.'}</AlertDialogDescription>
        </AlertDialogHeader>
        {!confirmationCurrent && <p role="alert" className="text-ui text-state-failed">The browser page or control changed. Cancel and choose the action again.</p>}
        {notice?.tone === 'failed' && <p role="alert" className="break-words text-ui text-state-failed">{notice.text}</p>}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending !== null}>Cancel</AlertDialogCancel>
          <AlertDialogAction variant={confirmation?.action === 'close' ? 'primary' : 'danger'} disabled={pending !== null || !confirmationCurrent} onClick={(event) => { event.preventDefault(); confirm() }}>{confirmation?.action === 'close' ? 'Close page' : 'Reset browser'}</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  </div>
}
