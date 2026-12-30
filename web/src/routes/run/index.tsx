import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useAssistantDocked, useAssistantFloating } from '@/components/assistant/panel'
import type { MenuPoint } from '@/components/run-actions'
import { changeTiles, focusHeading, openToSide } from '@/components/tiles/area'
import { TileArea } from '@/components/tiles/tile-area'
import { replaceRouteKeepingFocus } from '@/components/shell/center-view'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { Tabs, TabsContent } from '@/components/ui/tabs'
import { PanelBar } from '@/components/workbench/bar'
import { CHAT_MIN, GAP, panelOrder, PANEL_MIN } from '@/components/workbench/layout'
import { BenchArea, useWorkbench, type BenchPanel } from '@/components/workbench/workbench'
import { Info } from '@/components/icons'
import { minReadableWidth, useIsMobile } from '@/lib/breakpoints'
import { useElementSize } from '@/lib/hooks'
import { shortcutLabel, useKeybindings } from '@/lib/keybindings'
import { redirectRoute } from '@/lib/url-state'
import type { RoomMessageKind } from '@/lib/types'
import { cn } from '@/lib/utils'
import { BrowserView } from '@/routes/browser'
import { ChangesView } from '@/routes/diff'
import { RunFiles } from '@/routes/files/run-files'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { FrameFocusContext, RunAgentContext, RunParamsContext } from '@/routes/run/agent-context'
import { CapturesDialog } from '@/routes/run/captures'
import { RawEventsDialog } from '@/routes/run/raw-events'
import { FinishBox } from '@/routes/run/finish-box'
import { Composer } from '@/routes/run/composer'
import { RunDetails } from '@/routes/run/details'
import { bringBack, isPoppedOut, popOut, popOutViews, showPopOut, usePopOuts } from '@/lib/pop-out'
import { PoppedOut } from '@/routes/run/popped-out'
import { arrive, firstOpen, markOpened, settle } from '@/routes/run/first-open'
import { ChatHead, RunHeader, type RunNavigation } from '@/routes/run/header'
import { MultiplayerControls, useSharedPresence } from '@/routes/run/multiplayer-controls'
import { notesSection } from '@/routes/run/note-thread'
import { useKeyboardFold } from '@/routes/run/phone-header'
import { useRunPullRequest } from '@/routes/run/pull-request'
import { dockedRequestID } from '@/routes/run/request-dock'
import { notesRailMinWidth } from '@/routes/run/session-notes'
import { SessionView } from '@/routes/run/session-view'
import { SideQuestionsPanel, sideQuestionsID, useSideQuestionsPanel } from '@/routes/run/side-questions'
import { WorkflowChip, WorkflowPanel, workflowPanelID } from '@/routes/run/workflow-panel'
import { SubagentInspector } from '@/routes/run/subagent-inspector'
import { TerminalView } from '@/routes/run/terminal-view'
import { TraceView } from '@/routes/run/trace-view'
import { runViewIcon } from '@/routes/run/view-icons'
import { defaultView, isPanelView, isRunView, mainViews, offeredViews, runViewLabel, type RunView } from '@/routes/run/views'
import { useStore } from '@/store'
import { CoveredRoute, useCapability, usePageRoute } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'
import { activeTab, resolveView, routeTiles, tileList, tilesAfter, viewContext, viewHolder, withMain, withoutPanel, withTabPanels } from '@/store/tiles'
import type { NavigateOptions } from '@/store/ui'

/** Inactive views stay laid out but invisible: a terminal hidden with
 * display:none measures zero and would resize the shared PTY. */
const panel = 'absolute inset-0 outline-none'
// Where the browser's own menu is worth more than the session's: copy a link, paste, copy code.
const nativeMenuTargets = 'a, input, textarea, select, [contenteditable], pre, code, img, video, .xterm'

function selectionCovers(node: Node): boolean {
  const selection = window.getSelection()
  return Boolean(selection && !selection.isCollapsed && selection.getRangeAt(0).intersectsNode(node))
}

/** The inline inspectors' widths: `w-[28rem]` and `w-80`. */
const agentWidth = 448
const workflowWidth = 320
/** Each panel's narrowest width. */
const panelMinWidth: Record<string, number> = { details: 300, changes: 360, files: 260, terminal: 340, browser: 360 }
/** An inline inspector beside the workbench is a card like the panels. */
const inspectorCard = 'flex shrink-0 flex-col overflow-hidden rounded-panel bg-canvas shadow-panel'

function RunRoute({ params }: RouteProps) {
  return <TileArea params={params} Frame={RunFrame} />
}

/** Where a frame sits among the session tiles. */
export interface FrameTile {
  tabId: string
  /** The views open beside the tab's view. */
  panels: RunView[]
  focused: boolean
  /** This tile carries the session's controls: its focused tile, else its first. */
  controls: boolean
  /** No other tile is on screen. */
  alone: boolean
  /** This tile mounts the session's one Terminal. */
  terminalHost: boolean
  /** Another tile on screen shows this session's Chat, and its panels do not cover all of it. */
  chatOnScreen: boolean
  /** Tells the area whether this tile's panels cover all of its main view. */
  onCovered: (covered: boolean) => void
  /** The views of this session that other tabs hold. */
  elsewhere: RunView[]
  /** Of those, the ones on screen in another tile, with that tile and the words that say where it is. */
  arrows: Partial<Record<RunView, { tile: string; where: string }>>
  /** Marks a tile while the arrow of the view it shows is pointed at. */
  onArrow: (tileId: string | null) => void
  /** The tile area has room to split this tile to its right, where `openToSide` opens a panel's view in its own tile. */
  roomBeside: boolean
  /** Pixels from the tile's right edge to the tile area's, where the floating assistant lands first. */
  right: number
}

const lone: FrameTile = { tabId: '', panels: [], focused: true, controls: true, alone: true, terminalHost: true, chatOnScreen: false, onCovered: () => {}, elsewhere: [], arrows: {}, onArrow: () => {}, roomBeside: true, right: 0 }

function useVisited(views: RunView[], elsewhere: RunView[]) {
  const visited = useRef(new Set<RunView>())
  for (const held of elsewhere) visited.current.delete(held)
  for (const view of views) visited.current.add(view)
  return visited.current
}

/**
 * One view of a session, inside a `RunSession`. Without `tile` it is a phone's:
 * the only frame on screen, which registers `leave-run` itself. `params` are the route's
 * in the focused tile and the tab's view and repo elsewhere.
 */
export function RunFrame({ run, params, tile }: { run: RunRecord; params: RouteProps['params']; tile?: FrameTile }) {
  const { tabId, panels, focused, controls, alone, terminalHost, chatOnScreen, onCovered, elsewhere, arrows, onArrow, roomBeside, right } = tile ?? lone
  const windows = usePopOuts()
  const away = (item: RunView) => isPoppedOut(windows, run.id, item)
  // A panel keeps its place while its view is in a window of its own, and is back there once that closes.
  const open = panelOrder.filter((item) => panels.includes(item as RunView) && !away(item as RunView)) as RunView[]
  const { agent, agentName, agentEntry, room, shells } = useContext(RunAgentContext)!
  const cap = useCapability()
  const mobile = useIsMobile()
  // Measured with the inspectors inside it, so opening one never changes the answer, and before paint, so a
  // tile or window resize never draws the panels laid out for the old width.
  const [rowRef, row] = useElementSize<HTMLDivElement>(true)
  const rowNode = useRef<HTMLDivElement | null>(null)
  const setRow = useCallback((node: HTMLDivElement | null) => {
    rowNode.current = node
    rowRef(node)
  }, [rowRef])
  const measured = row.width > 0
  const [entering] = useState(() => firstOpen(run.id))
  useLayoutEffect(() => {
    markOpened(run.id)
    if (!entering) return
    const frame = rowNode.current
    settle(frame?.querySelector('[data-slot=chat-card]'))
    // The tab's underline measures the tab, so the tab's contents move, not the tab.
    if (tabId) arrive(document.querySelectorAll(`[data-tab="${tabId}"] > [role=tab] > *, [data-tab="${tabId}"] > button`), 0)
    for (const [index, part] of [...(frame?.querySelector('[data-slot=pane-header]')?.children ?? [])].entries()) arrive([part], index + 1)
  }, [])
  const navigate = useStore((s) => s.navigate)
  const memory = useStore((s) => s.runViewMemory)
  const detailsPreference = useStore((s) => s.detailsOpen)
  const setDetailsPreference = useStore((s) => s.setDetailsOpen)
  // A tile beside others opens its Details on demand; a phone shows it as a sheet.
  const [ownDetails, setOwnDetails] = useState(false)
  const workflowPreference = useStore((s) => s.workflowOpen)
  const setWorkflowPreference = useStore((s) => s.setWorkflowOpen)
  const [overlayWorkflow, setOverlayWorkflow] = useState(false)
  const [dialog, setDialog] = useState<'captures' | 'events' | null>(null)
  const returnTo = useRef<HTMLElement | null>(null)
  const [noteFocus, setNoteFocus] = useState(false)
  const [menuAt, setMenuAt] = useState<MenuPoint | null>(null)
  // Chromium on macOS selects the word under a right-click before contextmenu
  // fires, so a pointer opener reads the selection at mousedown; null when the
  // keyboard opened it.
  const selectedBeforeMenu = useRef<boolean | null>(null)
  useEffect(() => {
    if (mobile) setMenuAt(null)
  }, [mobile])
  const textarea = useRef<HTMLTextAreaElement>(null)
  const dockedTextarea = useRef<HTMLTextAreaElement>(null)
  const [dockedOpen, setDockedOpen] = useState(false)

  const browserRequest = useStore((s) => s.browserRequests[run.id])
  const requestBrowser = useStore((s) => s.requestBrowser)
  const [paneRef, pane] = useElementSize<HTMLDivElement>()
  const notesWide = pane.width >= notesRailMinWidth
  const changedFiles = useStore((s) => (s.diffs[run.id]?.snapshots[0] ?? s.diffs[run.id]?.persisted)?.files.length ?? 0)

  const views = offeredViews(run, cap)
  const browser = views.includes('browser')
  const files = views.includes('files')
  const view = resolveView({ runId: run.id, view: isRunView(params.view) ? params.view : undefined }, run, cap, memory)
  const visited = useVisited([view], elsewhere)
  // Changes and Files stay mounted once closed as panels, as they do as views, so a Publish draft or an open file survives.
  const opened = useVisited(open, elsewhere)
  const kept = mobile ? [] : (['changes', 'files'] as RunView[]).filter((item) => views.includes(item) && !open.includes(item) && !visited.has(item) && (opened.has(item) || away(item)))
  // A link's file, line or review is for the one panel the route names; Changes elsewhere keeps the repo its tab holds.
  const named = usePageRoute((route) => (focused ? route.params.view : undefined))
  const repo = useStore((s) => (focused ? activeTab(tileList(s.tiles.root).find((each) => each.id === s.tiles.focused)!)?.repo : params.repo))
  const panelParams = useMemo(
    () => Object.fromEntries(open.concat(kept).map((item) => [item, item === named ? { ...params, view: item } : { runId: run.id, view: item, ...((item === 'changes' || item === 'files') && repo && { repo }) }])),
    [params, named, run.id, repo, open.join(), kept.join()],
  )
  const setShownRunView = useStore((s) => s.setShownRunView)
  useEffect(() => {
    if (focused) setShownRunView(run.id, view)
  }, [focused, setShownRunView, run.id, view])

  // A tile off Chat keeps a field for the agent unless the session's Chat is on screen. A pending request is answered in Chat,
  // and a Browser or a Terminal keeps its height, which a field that opens and folds would change. Trace, Chat's other view,
  // keeps Chat's whole composer; Changes and Files fold it to one line until it takes focus.
  const requested = useStore((s) => Boolean(s.acpSessions[run.id]?.pending.length))
  const docked = Boolean(tile) && run.acp === true && agent.steerable && !requested && (view === 'changes' || view === 'files' || view === 'trace') && !chatOnScreen

  const switchable = agentEntry?.switchable === true
  const shared = useSharedPresence(run, agent)
  const keyboard = useKeyboardFold()

  const agentID = focused && defaultView(run) === 'session' ? params.agent : undefined
  const agentOpener = useRef<HTMLElement | null>(null)
  // The workbench keeps its chat readable, and a panel beside it once one is open; an inspector that does not fit beside both
  // opens as a sheet. Details gives way to an inspector, so it takes no room from one.
  const benchOpen = !mobile && open.length > 0
  const readable = minReadableWidth + (benchOpen ? PANEL_MIN : 0)
  const agentInline = alone && row.width >= agentWidth + readable
  const inlineNow = useRef(agentInline)
  inlineNow.current = agentInline
  const closeAgent = useCallback(() => redirectRoute(useStore, { name: 'run', params: { runId: run.id, view } }), [run.id, view])
  const side = useSideQuestionsPanel(run, controls, agentID, closeAgent)
  // Side questions dock where the subagent inspector does, so they give and take room the same way.
  const inspecting = Boolean(agentID) || side.shown
  const closeInspector = useCallback(() => (agentID ? closeAgent() : useStore.getState().closeSideQuestions(run.id)), [agentID, closeAgent, run.id])
  // An inline inspector squeezed out by the assistant docking closes rather than reopening as a modal over it.
  // The assistant docks a render before the row's new width arrives, so compare against the last width's state.
  const assistantDocked = useAssistantDocked()
  const rowBefore = useRef({ width: row.width, docked: assistantDocked })
  const resized = rowBefore.current.width !== row.width
  const squeezed = inspecting && resized && !agentInline && assistantDocked && !rowBefore.current.docked
    && rowBefore.current.width >= agentWidth + readable
  // Under New session the address is New session's; the inspector reopens as a sheet once the session shows.
  const underLaunch = useContext(CoveredRoute) !== null
  useEffect(() => {
    if (resized) rowBefore.current = { width: row.width, docked: assistantDocked }
    if (squeezed && agentID) {
      if (!underLaunch) replaceRouteKeepingFocus({ name: 'run', params: { runId: run.id, view } })
    } else if (squeezed) useStore.getState().closeSideQuestions(run.id)
  }, [resized, squeezed, row.width, assistantDocked, run.id, view, underLaunch])

  // The Session tree rail sits beside the workbench when it fits; otherwise it opens as a sheet.
  const workflowInline = alone && row.width >= workflowWidth + readable
  const besideAgent = row.width >= workflowWidth + agentWidth + readable
  // Details is a workbench panel on a desktop, which gives way to an inspector beside a lone tile; a phone opens it as a sheet.
  // The device's choice holds only where Details fits beside a readable chat; elsewhere it opens on demand.
  const remembered = alone && !mobile && row.width >= panelMinWidth.details + CHAT_MIN + GAP
  const detailsOpen = remembered ? detailsPreference && !inspecting : ownDetails
  const workflowOpen = workflowInline ? workflowPreference && (!inspecting || besideAgent) : overlayWorkflow
  // The workbench ends where a floating assistant over the tile begins, so both show.
  const aside = Math.max(0, useAssistantFloating() - right)
  const setDetails = useCallback((open: boolean) => {
    if (alone && !mobile && open && inspecting) closeInspector()
    if (remembered) setDetailsPreference(open)
    else setOwnDetails(open)
  }, [alone, mobile, remembered, setDetailsPreference, inspecting, closeInspector])
  // A change to what is on screen from inside the sheet, such as the git card's Review changes opening Changes, leaves the sheet.
  const onScreen = [view, ...open].join()
  useEffect(() => setOverlayWorkflow(false), [onScreen])
  const setWorkflow = useCallback((open: boolean) => {
    if (!workflowInline) {
      setOverlayWorkflow(open)
      return
    }
    if (open && inspecting && !besideAgent) closeInspector()
    setWorkflowPreference(open)
  }, [workflowInline, inspecting, besideAgent, closeInspector, setWorkflowPreference])
  useLayoutEffect(() => {
    if (!agentID) return
    agentOpener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
    return () => {
      if (inlineNow.current && agentOpener.current?.isConnected) agentOpener.current.focus()
    }
  }, [Boolean(agentID)])

  // A phone's tabs swap the view in place, so back leaves the session instead of stepping through them.
  const goTo = useCallback((next: RunView, options?: NavigateOptions, extra?: Record<string, string>) => {
    if (mobile && next === 'changes') setOwnDetails(false)
    const params = { ...extra, runId: run.id, view: next }
    const s = useStore.getState()
    if (mobile) {
      // Routed first, as `navigate` does, so the address names the repo of the tab that shows the view and a reload shows it again.
      const routed = tilesAfter(s, (layout, context) => routeTiles(layout, params, context))
      useStore.setState(routed)
      replaceRouteKeepingFocus({ name: 'run', params: withMain(routed.tiles, params, viewContext(s)) })
      if (options?.remember !== false) useStore.getState().rememberRunView(run.id, next)
      return
    }
    // Another tab that shows the view takes the navigation; `focus` has it close the panels that cover all of the view there.
    navigate('run', viewHolder(s.tiles, run.id, next, viewContext(s)) ? { ...params, focus: 'view' } : params, options)
  }, [mobile, navigate, run.id])

  const benchPanels: BenchPanel[] = mobile ? [] : panelOrder.flatMap((id): BenchPanel[] => {
    if (id === 'details') return [{ id, label: 'Details', Icon: Info, minWidth: panelMinWidth[id], name: 'Session details', aside: 'run-details', keys: shortcutLabel('run-details') }]
    if (!views.includes(id) || !isPanelView(run, id)) return []
    return [{
      id,
      label: runViewLabel[id],
      Icon: runViewIcon[id],
      minWidth: panelMinWidth[id],
      count: id === 'changes' && changedFiles > 0 ? changedFiles : undefined,
      detach: roomBeside ? 'beside' : 'tab',
      popOut: popOutViews.includes(id) ? () => popOut(run.id, id) : undefined,
      window: away(id) ? { show: () => showPopOut(run.id, id), back: () => bringBack(run.id, id) } : undefined,
      arrow: arrows[id],
      own: id === view,
      tools: id === 'terminal' || id === 'browser',
    }]
  })
  const stored = useStore((s) => s.runBench)
  const bench = useWorkbench({
    panels: benchPanels,
    open: [...(detailsOpen ? ['details'] : []), ...open],
    kept,
    stored,
    onStore: useStore.getState().setRunBench,
    onOpen: (id) => (id === 'details' ? setDetails(true) : goTo(id as RunView)),
    onClose: (id) => (id === 'details' ? setDetails(false) : changeTiles((layout) => withoutPanel(layout, run.id, id as RunView))),
    onApply: (ids) => {
      setDetails(ids.includes('details'))
      // The tile's own view, and a view another tab holds, stay where they are.
      const next = benchPanels.filter((panel) => panel.id !== 'details' && !panel.own && !panel.window && !elsewhere.includes(panel.id as RunView) && ids.includes(panel.id))
      changeTiles((layout) => withTabPanels(layout, tabId, [...next.map((panel) => panel.id as RunView), ...panels.filter(away)]))
    },
    onDetach: (id, card) => {
      openToSide(run.id, id as RunView, card)
      requestAnimationFrame(() => focusHeading(useStore.getState().tiles.focused))
    },
    onHandoff: (id, from, x, y) => useStore.setState({ tileDrag: { runId: run.id, view: id as RunView, from, x, y } }),
    focused,
  })
  const covered = Boolean(bench.geo?.covered)
  const hidden = bench.big ? !bench.peek : covered
  // Covering the chat, the panels leave its head clear; lying over it, they hide the head's end.
  const headEndHidden = bench.big ? !bench.peek : Boolean(bench.geo?.overlay) && !covered
  // At phone width the frame reports to no tile, so it reports again once it has one back.
  useLayoutEffect(() => onCovered(covered), [covered, onCovered])
  const uncover = () => {
    if (detailsOpen) setDetails(false)
    changeTiles((layout) => open.reduce((next, item) => withoutPanel(next, run.id, item), layout))
  }
  /** A panel content asks for opens in its place in the workbench, or rings where it already is. */
  const go = (next: RunView, options?: NavigateOptions, extra?: Record<string, string>) => {
    if (mobile || !benchPanels.some((panel) => panel.id === next)) return goTo(next, options, extra)
    const already = open.includes(next)
    bench.show(next, () => goTo(next, options, extra))
    if (already) goTo(next, options, extra)
  }
  useEffect(() => {
    if (!controls || browserRequest === undefined || !browser) return
    if (showPopOut(run.id, 'browser', { address: browserRequest })) requestBrowser(run.id, null)
    else go('browser')
  }, [controls, browserRequest, browser])
  const openDialog = (kind: 'captures' | 'events') => (opener: HTMLElement | null) => {
    returnTo.current = opener
    setDialog(kind)
  }
  const openCaptures = openDialog('captures')
  /** Opens Details for what `id` names, unfolding it when it is a section that folds. */
  const showDetails = (id: string) => {
    useStore.getState().setDetailsFolded(id, false)
    if (mobile) setDetails(true)
    else bench.show('details')
  }
  // Read once: the landing waits in the store for what draws the message, and the address drops it, so neither Back nor
  // a reload lands again. Before the row is measured the tile cannot tell whether Details opens for this visit or for good.
  // A message to the agent is in Chat, clear of the panels, whichever link opened it.
  useEffect(() => {
    const { message, kind } = params
    if (!focused || !message || underLaunch || (!mobile && !measured)) return
    const { message: _, kind: __, ...rest } = useStore.getState().route.params
    redirectRoute(useStore, { name: 'run', params: kind === 'steer_request' ? { ...rest, focus: 'view' } : rest })
    useStore.getState().landOnMessage(run.id, { messageID: message, kind: kind as RoomMessageKind | undefined })
    if (kind !== 'steer_request') showDetails(notesSection)
  }, [focused, params.message, underLaunch, mobile, measured])
  const nav: RunNavigation = {
    go,
    reveal: (cardID) => {
      returnTo.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
      showDetails(cardID)
      requestAnimationFrame(() => requestAnimationFrame(() => {
        const card = document.getElementById(cardID)
        card?.scrollIntoView({ block: 'nearest' })
        ;(card?.querySelector<HTMLElement>('textarea') ?? card)?.focus()
      }))
    },
    focusComposer: () => {
      if (!mobile) return navigate('run', { runId: run.id, view: 'session', focus: 'composer' }, { remember: false })
      goTo('session', { remember: false })
      requestAnimationFrame(() => textarea.current?.focus())
    },
    focusRequest: () => {
      if (!mobile) return navigate('run', { runId: run.id, view: 'session', focus: 'request' }, { remember: false })
      setOwnDetails(false)
      goTo('session', { remember: false })
      requestAnimationFrame(() => requestAnimationFrame(() => document.getElementById(dockedRequestID(run.id))?.focus()))
    },
  }

  const [composeRequested, setComposeRequested] = useState(false)
  // With panels open, waits until the measure that tells whether they cover all of the chat is current, which it
  // is not yet in a parked tile just maximized, and then closes them.
  useEffect(() => {
    if (!focused || !params.focus || (bench.order.length > 0 && !bench.current())) return
    if (covered) uncover()
    else if (bench.big) bench.setPeek(true)
    if (params.focus === 'composer') setComposeRequested(true)
    else if (params.focus === 'request') requestAnimationFrame(() => requestAnimationFrame(() => document.getElementById(dockedRequestID(run.id))?.focus()))
    // Served once: a tile focused again would otherwise take the keyboard back. The address never carried it.
    useStore.setState((s) => ({ route: { ...s.route, params: Object.fromEntries(Object.entries(s.route.params).filter(([key]) => key !== 'focus')) } }))
  }, [focused, bench.size?.w, bench.order.length, params])

  // A panel moved to another tile can leave this one too narrow for its chat: once that width is measured, the
  // panels left behind close rather than cover all of it. Panels that already covered it stay.
  const before = useRef({ open, covered })
  const movedOut = useRef(false)
  useEffect(() => {
    if (!before.current.covered && before.current.open.some((item) => !open.includes(item) && elsewhere.includes(item))) movedOut.current = true
    before.current = { open, covered }
    if (!movedOut.current || !bench.current()) return
    movedOut.current = false
    if (covered) uncover()
  }, [open.length, bench.size?.w, covered])

  // A desktop tile steps through its main views; the others are panels, with chips of their own.
  const main = mainViews(run).filter((item) => views.includes(item))
  const free = (tile ? main : views).filter((item) => !elsewhere.includes(item))
  const step = (delta: number) => free.length && goTo(free[(free.indexOf(view) + delta + free.length) % free.length]!)
  useKeybindings('run', focused ? {
    ...(!tile && { 'leave-run': () => (agentID ? closeAgent() : navigate('board')) }),
    'run-view-next': () => step(1),
    'run-view-previous': () => step(-1),
    'run-details': (event) => {
      event.preventDefault()
      returnTo.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
      if (mobile) setDetails(!detailsOpen)
      else bench.toggle('details')
    },
    'focus-composer': () => (dockedTextarea.current && !hidden ? dockedTextarea.current.focus() : nav.focusComposer()),
  } : {})
  useKeybindings('browser', {
    'browser-address': browser && focused ? (event) => {
      // Stopped as well, so a focused page is not sent the key.
      event.preventDefault()
      event.stopPropagation()
      requestBrowser(run.id, '')
    } : undefined,
  })

  // Chat's rail only shows open comments while Chat itself is on screen;
  // otherwise Details must keep showing them, or they appear nowhere.
  const notesShownInRail = view === 'session' && notesWide
  const pullRequest = useRunPullRequest(run, agent, agentName, nav)
  const shown = [view, ...open]
  const details = (inset: boolean, overlaid = false) => (
    <RunDetails run={run} covered={overlaid} shown={shown} agent={agent} agentName={agentName} room={room} nav={nav} inset={inset} noteFocus={noteFocus} onNoteFocused={() => setNoteFocus(false)} notesWide={notesShownInRail} pullRequest={pullRequest} />
  )

  const mainPane = (
    // A workbench that covers all of the chat, or a panel expanded over it, leaves none of it to reach until it peeks.
    <div className="flex min-h-0 min-w-0 flex-1 flex-col" inert={hidden}>
      {/* Isolated, so no layer of a view rises over the card's head or the panels. */}
      <div ref={paneRef} data-main-pane="" className="relative isolate min-h-0 min-w-0 flex-1">
        {visited.has('session') && (
          <TabsContent value="session" aria-label={runViewLabel.session}
            forceMount
            inert={view !== 'session'}
            className={cn(panel, view !== 'session' && 'invisible')}
            onMouseDown={(event) => {
              if (event.button === 2 || (event.button === 0 && event.ctrlKey)) selectedBeforeMenu.current = selectionCovers(event.target as Node)
            }}
            onClick={() => {
              selectedBeforeMenu.current = null
            }}
            onContextMenu={mobile || !controls ? undefined : (event) => {
              const target = event.target as HTMLElement
              const selected = selectedBeforeMenu.current ?? selectionCovers(target)
              selectedBeforeMenu.current = null
              const touch = (event.nativeEvent as PointerEvent).pointerType === 'touch'
              // A portaled overlay opened from Chat still bubbles here through React.
              if (event.defaultPrevented || event.shiftKey || touch || selected || !event.currentTarget.contains(target) || target.closest(nativeMenuTargets)) return
              event.preventDefault()
              const active = document.activeElement
              setMenuAt({ x: event.clientX, y: event.clientY, returnTo: active instanceof HTMLElement && active !== document.body ? active : null })
            }}
          >
            <SessionView
              run={run}
              agent={agent}
              agentName={agentName}
              room={room}
              nav={nav}
              active={view === 'session'}
              covered={hidden}
              textarea={textarea}
              focusComposer={composeRequested && !covered}
              onComposing={(focused) => {
                if (focused) setComposeRequested(false)
              }}
              shells={shells}
              switchable={switchable}
              notesWide={notesWide}
              changesBeside={open.includes('changes')}
              entering={entering}
              repo={pullRequest.repos[0]!}
            />
          </TabsContent>
        )}
        {view === 'trace' && (
          <TabsContent value="trace" aria-label={runViewLabel.trace} className={panel}>
            <TraceView run={run} nav={nav} />
          </TabsContent>
        )}
        {away(view) && <PoppedOut run={run} view={view} />}
        {terminalHost && !open.includes('terminal') && !away('terminal') && (
          <TabsContent value="terminal" aria-label={runViewLabel.terminal} forceMount inert={view !== 'terminal'} className={cn(panel, view !== 'terminal' && 'invisible')}>
            <TerminalView run={run} agent={agent} shells={shells} onCaptures={openCaptures} />
          </TabsContent>
        )}
        {visited.has('changes') && !open.includes('changes') && (
          <TabsContent value="changes" aria-label={runViewLabel.changes} forceMount inert={view !== 'changes' || away('changes')} className={cn(panel, (view !== 'changes' || away('changes')) && 'invisible')}>
            <ChangesView runID={run.id} agent={agent} agentName={agentName} />
          </TabsContent>
        )}
        {files && visited.has('files') && !open.includes('files') && !away('files') && (
          <TabsContent value="files" aria-label={runViewLabel.files} forceMount inert={view !== 'files'} className={cn(panel, view !== 'files' && 'invisible')}>
            <RunFiles run={run} shown={view === 'files'} />
          </TabsContent>
        )}
        {view === 'browser' && !away('browser') && (
          <TabsContent value="browser" aria-label={runViewLabel.browser} className={panel}>
            <BrowserView runID={run.id} agent={agent} agentName={agentName} onCaptures={openCaptures} />
          </TabsContent>
        )}
      </div>
      {view !== 'session' && <FinishBox run={run} className="border-t border-seam p-2" />}
      {docked && (
        <Composer
          run={run}
          agent={agent}
          room={room}
          textarea={dockedTextarea}
          docked
          collapsed={view !== 'trace' && !dockedOpen}
          onFocusChange={(composing) => {
            if (composing) setDockedOpen(true)
          }}
          onEscape={() => {
            setDockedOpen(false)
            dockedTextarea.current?.blur()
          }}
        />
      )}
    </div>
  )

  return (
    <RunParamsContext value={params}>
    <FrameFocusContext value={focused}>
    <Tabs value={view} onValueChange={(next) => isRunView(next) && goTo(next)} asChild>
    <div ref={setRow} data-run-frame={run.id} className="flex h-full min-w-0 flex-col">
      <RunHeader
        run={run}
        view={view}
        views={views}
        shown={shown}
        agent={agent}
        nav={nav}
        keyboard={mobile && keyboard}
        detailsOpen={detailsOpen}
        onDetails={(opener) => {
          returnTo.current = opener
          setDetails(!detailsOpen)
        }}
        onComment={(opener) => {
          returnTo.current = opener
          setNoteFocus(true)
          showDetails(notesSection)
        }}
        onCaptures={openCaptures}
        onEvents={openDialog('events')}
        menuAt={menuAt}
        onMenuClose={() => setMenuAt(null)}
        pullRequest={pullRequest}
        onWorkflow={(opener) => {
          returnTo.current = opener
          setWorkflow(true)
        }}
        agentName={agentName}
        agentEntry={agentEntry}
        controls={controls}
        sideQuestions={side.toggle}
        headEndHidden={headEndHidden}
        bar={!mobile && <PanelBar bench={bench} onArrow={onArrow} />}
        workflow={(
          <WorkflowChip
            run={run}
            open={workflowOpen}
            onToggle={(opener) => {
              returnTo.current = opener
              setWorkflow(!workflowOpen)
            }}
          />
        )}
      />
      {mobile && run.mode === 'acp' && view !== 'browser' && view !== 'files' && shared && !keyboard && view !== 'terminal' && <MultiplayerControls run={run} agent={agent} onPeople={() => nav.reveal('details-people')} />}
      <div className="flex min-h-0 flex-1 gap-(--panel-gap)" style={{ paddingRight: bench.order.length ? aside : 0 }}>
        <BenchArea
          bench={bench}
          bare={mobile}
          chat={(
            <>
              {!mobile && <ChatHead run={run} view={view} views={main} covering={covered} peeking={Boolean(bench.big && bench.peek)} elsewhere={elsewhere} uncover={uncover} arrows={arrows} onArrow={onArrow} onPopOut={popOutViews.includes(view) && !away(view) ? () => popOut(run.id, view) : undefined} />}
              {mainPane}
            </>
          )}
          body={(id) => (id === 'details'
            ? <div className="h-full overflow-y-auto">{details(true, bench.big ? bench.big !== 'details' : Boolean(bench.geo?.folded.has('details')))}</div>
            : (
              <RunParamsContext value={panelParams[id]!}>
                {id === 'terminal' && <TerminalView run={run} agent={agent} shells={shells} onCaptures={openCaptures} />}
                {id === 'changes' && <ChangesView runID={run.id} agent={agent} agentName={agentName} />}
                {id === 'files' && <RunFiles run={run} shown={open.includes('files')} />}
                {id === 'browser' && <BrowserView runID={run.id} agent={agent} agentName={agentName} onCaptures={openCaptures} />}
              </RunParamsContext>
            ))}
        />
        {agentInline && agentID && (
          <aside aria-label="Subagent" className={cn(inspectorCard, 'w-[28rem]')}>
            <SubagentInspector key={agentID} run={run} agentID={agentID} agent={agent} nav={nav} onClose={closeAgent} />
          </aside>
        )}
        {measured && side.shown && (agentInline || !squeezed) && (
          <SideQuestionsPanel
            runID={run.id}
            inline={agentInline}
            mobile={mobile}
            fallback={() => [dockedTextarea.current, textarea.current, rowNode.current?.querySelector<HTMLElement>(`[aria-controls="${sideQuestionsID}"]`)]}
          />
        )}
        {workflowInline && workflowOpen && (
          <aside id={workflowPanelID} aria-label="Session tree" className={cn(inspectorCard, 'w-80')}>
            <WorkflowPanel run={run} shown={shown} agent={agent} nav={nav} onClose={() => setWorkflow(false)} />
          </aside>
        )}
      </div>
      {!workflowInline && (
        <Dialog open={workflowOpen} onOpenChange={setWorkflow}>
          <DialogContent
            id={workflowPanelID}
            variant={mobile ? 'bottom' : 'side'}
            showCloseButton={false}
            aria-describedby={undefined}
            onCloseAutoFocus={(event) => {
              event.preventDefault()
              if (returnTo.current?.isConnected) returnTo.current.focus()
            }}
            className={mobile ? 'flex max-h-[85dvh] min-h-0 flex-col p-0' : 'flex w-80 flex-col p-0'}
          >
            <DialogTitle className="sr-only">Session tree</DialogTitle>
            <WorkflowPanel
              run={run}
              shown={shown}
              agent={agent}
              nav={nav}
              onClose={() => setWorkflow(false)}
              onLeave={() => {
                returnTo.current = null
                setWorkflow(false)
              }}
              className="flex-1"
            />
          </DialogContent>
        </Dialog>
      )}
      {mobile && (
        <Dialog open={detailsOpen} onOpenChange={setDetails}>
          <DialogContent
            id="run-details"
            variant="bottom"
            aria-describedby={undefined}
            onOpenAutoFocus={(event) => {
              event.preventDefault()
              ;(event.currentTarget as HTMLElement).focus()
            }}
            onCloseAutoFocus={(event) => {
              if (!returnTo.current?.isConnected) return
              event.preventDefault()
              returnTo.current.focus()
            }}
            // On a phone only Details scrolls, under the title and Close; what sticks inside it holds to that one scroller. Clipped, not
            // hidden: a hidden overflow is still a scroller, which scrollIntoView would move the title and Close in.
            className="flex flex-col overflow-clip"
          >
            <div className="flex min-h-0 flex-col gap-1 px-4 pt-4 max-md:p-0">
              <DialogTitle className="border-b border-seam pb-3">Session details</DialogTitle>
              <div className="-mx-4 min-h-0 overflow-y-auto px-4">{details(false)}</div>
            </div>
          </DialogContent>
        </Dialog>
      )}
      {measured && !agentInline && !squeezed && (
        <Dialog open={Boolean(agentID)} onOpenChange={(open) => !open && closeAgent()}>
          <DialogContent
            variant={mobile ? 'bottom' : 'side'}
            showCloseButton={false}
            aria-describedby={undefined}
            onOpenAutoFocus={(event) => event.preventDefault()}
            onCloseAutoFocus={(event) => {
              if (!agentOpener.current?.isConnected) return
              event.preventDefault()
              agentOpener.current.focus()
            }}
            className={mobile ? 'flex h-[calc(85dvh-var(--keyboard-inset,0px))] min-h-0 flex-col p-0' : 'w-[28rem]'}
          >
            <DialogTitle className="sr-only">Subagent</DialogTitle>
            {agentID && <SubagentInspector key={agentID} run={run} agentID={agentID} agent={agent} nav={nav} onClose={closeAgent} />}
          </DialogContent>
        </Dialog>
      )}
      <CapturesDialog
        runID={run.id}
        workspaceID={run.workspace_id}
        open={dialog === 'captures'}
        returnTo={returnTo.current}
        onOpenChange={(open) => setDialog(open ? 'captures' : null)}
        onAnswer={(fact) => {
          setDialog(null)
          useStore.getState().setNoteDraft(run.id, fact)
          setNoteFocus(true)
          showDetails(notesSection)
        }}
      />
      <RawEventsDialog
        run={run}
        open={dialog === 'events'}
        onOpenChange={(open) => setDialog(open ? 'events' : null)}
        returnTo={returnTo.current}
      />
    </div>
    </Tabs>
    </FrameFocusContext>
    </RunParamsContext>
  )
}

registerRoute('run', RunRoute)
