import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { useAssistantDocked, useAssistantFloating } from '@/components/assistant/panel'
import type { MenuPoint } from '@/components/run-actions'
import { changeTiles, focusHeading, openToSide } from '@/components/tiles/area'
import { TileArea } from '@/components/tiles/tile-area'
import { replaceRouteKeepingFocus } from '@/components/shell/center-view'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { Tabs, TabsContent } from '@/components/ui/tabs'
import { minReadableWidth, uncoveredWidth, useIsMobile } from '@/lib/breakpoints'
import { useDrag, useElementSize } from '@/lib/hooks'
import { splitterTarget } from '@/lib/keys'
import { useKeybindings } from '@/lib/keybindings'
import { redirectRoute } from '@/lib/url-state'
import { cn, focusRing } from '@/lib/utils'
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
import { MainViewTab, RunHeader, type RunNavigation } from '@/routes/run/header'
import { MultiplayerControls, useSharedPresence } from '@/routes/run/multiplayer-controls'
import { useKeyboardFold } from '@/routes/run/phone-header'
import { PanelColumn, panelOrder } from '@/routes/run/panels'
import { useRunPullRequest } from '@/routes/run/pull-request'
import { dockedRequestID } from '@/routes/run/request-dock'
import { notesRailMinWidth } from '@/routes/run/session-notes'
import { SessionView } from '@/routes/run/session-view'
import { SideQuestionsPanel, sideQuestionsID, useSideQuestionsPanel } from '@/routes/run/side-questions'
import { WorkflowChip, WorkflowPanel, workflowPanelID } from '@/routes/run/workflow-panel'
import { SubagentInspector } from '@/routes/run/subagent-inspector'
import { TerminalView } from '@/routes/run/terminal-view'
import { TraceView } from '@/routes/run/trace-view'
import { defaultView, isRunView, mainViews, offeredViews, runViewLabel, type RunView } from '@/routes/run/views'
import { useStore } from '@/store'
import { maxRunDetailsWidth, minRunDetailsWidth, minRunPanelWidth } from '@/store/ui'
import { useCapability } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'
import { activeTab, resolveView, routeTiles, tileList, tilesAfter, viewContext, viewHolder, withMain, withoutPanel } from '@/store/tiles'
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

function ResizeDetails({ width, max, onResize, className }: { width: number; max: number; onResize: (width: number) => void; className: string }) {
  const beginDrag = useDrag()
  const startResize = (event: React.PointerEvent) => {
    event.preventDefault()
    const startX = event.clientX
    const drag = beginDrag()
    window.addEventListener('pointermove', (ev) => onResize(Math.min(max, Math.max(minRunDetailsWidth, width - (ev.clientX - startX)))), { signal: drag.signal })
    for (const end of ['pointerup', 'pointercancel']) window.addEventListener(end, () => drag.abort(), { signal: drag.signal })
  }
  const resizeKey = (event: React.KeyboardEvent) => {
    const next = splitterTarget(event.key, { value: width, min: minRunDetailsWidth, max, grow: 'ArrowLeft', shrink: 'ArrowRight' })
    if (next === null) return
    event.preventDefault()
    onResize(Math.min(max, Math.max(minRunDetailsWidth, next)))
  }
  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label="Resize session details"
      aria-controls="run-details"
      aria-valuenow={Math.round(width)}
      aria-valuemin={minRunDetailsWidth}
      aria-valuemax={max}
      tabIndex={0}
      onPointerDown={startResize}
      onKeyDown={resizeKey}
      className={cn(focusRing, 'absolute inset-y-0 z-10 w-2 cursor-col-resize touch-none hover:bg-hover-chrome coarse:w-6', className)}
    />
  )
}

function RunRoute({ params }: RouteProps) {
  return <TileArea params={params} Frame={RunFrame} />
}

/** Where a frame sits among the session tiles. */
export interface FrameTile {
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

const lone: FrameTile = { panels: [], focused: true, controls: true, alone: true, terminalHost: true, chatOnScreen: false, onCovered: () => {}, elsewhere: [], arrows: {}, onArrow: () => {}, roomBeside: true, right: 0 }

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
  const { panels, focused, controls, alone, terminalHost, chatOnScreen, onCovered, elsewhere, arrows, onArrow, roomBeside, right } = tile ?? lone
  const open = panelOrder.filter((item) => panels.includes(item))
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
  const preferredDetailsWidth = useStore((s) => s.runDetailsWidth)
  const setRunDetailsWidth = useStore((s) => s.setRunDetailsWidth)
  // Open panels keep their least width beside the view: an inspector that does not fit beside both opens as a sheet.
  const readable = minReadableWidth + (open.length ? minRunPanelWidth : 0)
  const inline = alone && row.width >= minRunDetailsWidth + readable
  const agentInline = alone && row.width >= agentWidth + readable
  const navigate = useStore((s) => s.navigate)
  const memory = useStore((s) => s.runViewMemory)
  const detailsPreference = useStore((s) => s.detailsOpen)
  const setDetailsPreference = useStore((s) => s.setDetailsOpen)
  const [overlayDetails, setOverlayDetails] = useState(false)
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
  const [tabRef, tab] = useElementSize<HTMLDivElement>(true)
  const notesWide = pane.width >= notesRailMinWidth

  const views = offeredViews(run, cap)
  const browser = views.includes('browser')
  const files = views.includes('files')
  const view = resolveView({ runId: run.id, view: isRunView(params.view) ? params.view : undefined }, run, cap, memory)
  const visited = useVisited([view], elsewhere)
  // Changes and Files stay mounted once closed as panels, as they do as views, so a Publish draft or an open file survives.
  const opened = useVisited(open, elsewhere)
  const kept = mobile ? [] : panelOrder.filter((item) => (item === 'changes' || item === 'files') && views.includes(item) && opened.has(item) && !open.includes(item) && !visited.has(item))
  const shown = [view, ...open]
  // A link's file, line or review is for the one panel the route names; Changes elsewhere keeps the repo its tab holds.
  const named = useStore((s) => (focused ? s.route.params.view : undefined))
  const repo = useStore((s) => (focused ? activeTab(tileList(s.tiles.root).find((each) => each.id === s.tiles.focused)!)?.repo : params.repo))
  const panelParams = useMemo(
    () => Object.fromEntries(panelOrder.map((item) => [item, item === named ? { ...params, view: item } : { runId: run.id, view: item, ...((item === 'changes' || item === 'files') && repo && { repo }) }])),
    [params, named, run.id, repo],
  )
  const setShownRunView = useStore((s) => s.setShownRunView)
  useEffect(() => {
    if (focused) setShownRunView(run.id, view)
  }, [focused, setShownRunView, run.id, view])

  // A tile off Chat keeps a field for the agent unless the session's Chat is on screen. A pending request is answered in Chat,
  // and a Browser or a Terminal keeps its height, which a field that opens and folds would change.
  const requested = useStore((s) => Boolean(s.acpSessions[run.id]?.pending.length))
  const docked = Boolean(tile) && run.acp === true && agent.steerable && !requested && (view === 'changes' || view === 'files' || view === 'trace') && !chatOnScreen

  const switchable = agentEntry?.switchable === true
  const shared = useSharedPresence(run, agent)
  const keyboard = useKeyboardFold()

  const agentID = focused && defaultView(run) === 'session' ? params.agent : undefined
  const agentOpener = useRef<HTMLElement | null>(null)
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
  useEffect(() => {
    if (resized) rowBefore.current = { width: row.width, docked: assistantDocked }
    if (squeezed && agentID) replaceRouteKeepingFocus({ name: 'run', params: { runId: run.id, view } })
    else if (squeezed) useStore.getState().closeSideQuestions(run.id)
  }, [resized, squeezed, row.width, assistantDocked, run.id, view])

  // The Session tree rail sits beside the session when it fits; otherwise it opens as a sheet.
  const workflowInline = alone && row.width >= workflowWidth + readable
  const besideDetails = row.width >= workflowWidth + minRunDetailsWidth + readable
  const besideAgent = row.width >= workflowWidth + agentWidth + readable
  const detailsOpen = inline ? detailsPreference && !inspecting : overlayDetails
  const workflowOpen = workflowInline
    ? workflowPreference && (!inspecting || besideAgent) && (!(inline && detailsOpen) || besideDetails)
    : overlayWorkflow
  // Inline, Details gives way to the view and to the Session tree beside it; the sheet lies over the window.
  const detailsMaxWidth = inline
    ? Math.min(maxRunDetailsWidth, row.width - readable - (workflowInline && workflowOpen ? workflowWidth : 0))
    : maxRunDetailsWidth
  const detailsWidth = Math.min(preferredDetailsWidth, detailsMaxWidth)
  // The row less the inline asides, known in this render: the column docks or lies over in the very frame an aside gives way to it.
  const work = row.width - (agentInline && inspecting ? agentWidth : 0) - (workflowInline && workflowOpen ? workflowWidth : 0) - (inline && detailsOpen ? detailsWidth : 0)
  // The column sits to the left of a floating assistant over the tile, so both show.
  const aside = Math.max(0, useAssistantFloating() - right)
  const area = Math.max(0, work - aside)
  const panelsOver = area < minRunPanelWidth + minReadableWidth
  // Over the main view the column leaves 240px of it, or covers all of it rather than a strip.
  const panelsFill = area < minRunPanelWidth + uncoveredWidth
  const covered = measured && panelsFill && open.length > 0
  // At phone width the frame reports to no tile, so it reports again once it has one back.
  useLayoutEffect(() => onCovered(covered), [covered, onCovered])
  const uncover = () => changeTiles((layout) => open.reduce((next, item) => withoutPanel(next, run.id, item), layout))
  const setDetails = useCallback((open: boolean) => {
    if (inline && open && inspecting) closeInspector()
    if (inline) setDetailsPreference(open)
    else setOverlayDetails(open)
  }, [inline, setDetailsPreference, inspecting, closeInspector])
  // A change to what is on screen from inside the sheet, such as the git card's Review changes opening Changes, leaves the sheet.
  const onScreen = shown.join()
  useEffect(() => setOverlayWorkflow(false), [onScreen])
  const setWorkflow = useCallback((open: boolean) => {
    if (!workflowInline) {
      setOverlayWorkflow(open)
      return
    }
    if (open && inspecting && !besideAgent) closeInspector()
    if (open && inline && detailsOpen && !besideDetails) setDetailsPreference(false)
    setWorkflowPreference(open)
  }, [workflowInline, inspecting, besideAgent, closeInspector, inline, detailsOpen, besideDetails, setDetailsPreference, setWorkflowPreference])
  useLayoutEffect(() => {
    if (!agentID) return
    agentOpener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
    return () => {
      if (inlineNow.current && agentOpener.current?.isConnected) agentOpener.current.focus()
    }
  }, [Boolean(agentID)])

  // The view this tile's own `go` just asked for: only it may animate the panel it opens, and only until two frames pass.
  const asked = useRef<RunView | null>(null)
  // A phone's tabs swap the view in place, so back leaves the session instead of stepping through them.
  const go = useCallback((next: RunView, options?: NavigateOptions, extra?: Record<string, string>) => {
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
    asked.current = next
    requestAnimationFrame(() => requestAnimationFrame(() => {
      if (asked.current === next) asked.current = null
    }))
    // Another tab that shows the view takes the navigation; `focus` has it close the panels that cover all of the view there.
    navigate('run', viewHolder(s.tiles, run.id, next, viewContext(s)) ? { ...params, focus: 'view' } : params, options)
  }, [mobile, navigate, run.id])
  useEffect(() => {
    if (controls && browserRequest !== undefined && browser) go('browser')
  }, [controls, browserRequest, browser, go])
  const openDialog = (kind: 'captures' | 'events') => (opener: HTMLElement | null) => {
    returnTo.current = opener
    setDialog(kind)
  }
  const openCaptures = openDialog('captures')
  const nav: RunNavigation = {
    go,
    reveal: (cardID) => {
      returnTo.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
      setDetails(true)
      requestAnimationFrame(() => requestAnimationFrame(() => {
        const card = document.getElementById(cardID)
        card?.scrollIntoView({ block: 'nearest' })
        ;(card?.querySelector<HTMLElement>('textarea') ?? card)?.focus()
      }))
    },
    focusComposer: () => {
      if (!mobile) return navigate('run', { runId: run.id, view: 'session', focus: 'composer' }, { remember: false })
      go('session', { remember: false })
      requestAnimationFrame(() => textarea.current?.focus())
    },
    focusRequest: () => {
      if (!inline) setOverlayDetails(false)
      if (!mobile) return navigate('run', { runId: run.id, view: 'session', focus: 'request' }, { remember: false })
      go('session', { remember: false })
      requestAnimationFrame(() => requestAnimationFrame(() => document.getElementById(dockedRequestID(run.id))?.focus()))
    },
  }

  const [composeRequested, setComposeRequested] = useState(false)
  // With panels open, waits until the measure that tells whether their column covers all of the view is current, which it
  // is not yet in a parked tile just maximized, and then closes them.
  useEffect(() => {
    if (!focused || !params.focus || (open.length > 0 && Math.floor(rowNode.current?.getBoundingClientRect().width ?? 0) !== row.width)) return
    if (covered) uncover()
    if (params.focus === 'composer') setComposeRequested(true)
    else if (params.focus === 'request') requestAnimationFrame(() => requestAnimationFrame(() => document.getElementById(dockedRequestID(run.id))?.focus()))
    // Served once: a tile focused again would otherwise take the keyboard back. The address never carried it.
    useStore.setState((s) => ({ route: { ...s.route, params: Object.fromEntries(Object.entries(s.route.params).filter(([key]) => key !== 'focus')) } }))
  }, [focused, row.width, open.length, params])

  // A panel moved to another tile can leave this one too narrow for its main view: once that width is measured, the
  // panels left behind close rather than cover all of the view the tab names. Panels that already covered it stay.
  const before = useRef({ open, covered })
  const movedOut = useRef(false)
  useEffect(() => {
    if (!before.current.covered && before.current.open.some((item) => !open.includes(item) && elsewhere.includes(item))) movedOut.current = true
    before.current = { open, covered }
    if (!movedOut.current || Math.floor(rowNode.current?.getBoundingClientRect().width ?? 0) !== row.width) return
    movedOut.current = false
    if (covered) uncover()
  }, [open.length, row.width, covered])

  // A desktop tile steps through its main views; the others are panels, with switches of their own.
  const main = mainViews(run).filter((item) => views.includes(item))
  const free = (tile ? main : views).filter((item) => !elsewhere.includes(item))
  const step = (delta: number) => free.length && go(free[(free.indexOf(view) + delta + free.length) % free.length]!)
  useKeybindings('run', focused ? {
    ...(!tile && { 'leave-run': () => (agentID ? closeAgent() : navigate('board')) }),
    'run-view-next': () => step(1),
    'run-view-previous': () => step(-1),
    'run-details': (event) => {
      event.preventDefault()
      returnTo.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
      setDetails(!detailsOpen)
    },
    'focus-composer': () => (dockedTextarea.current && !covered ? dockedTextarea.current.focus() : nav.focusComposer()),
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
  const runPullRequest = useRunPullRequest(run, agent, agentName, nav)
  // A press in the Details sheet, or in the checks dialog it opens, that moves the person elsewhere closes the sheet, which
  // would otherwise cover where they went. The place is what the focused tile shows, read from the store, whose writes
  // apply at once even while its listeners wait for a frame; the route's spelling of it, such as an explicit primary repo, is not.
  const place = () => {
    const s = useStore.getState()
    const tile = tileList(s.tiles.root).find((each) => each.id === s.tiles.focused)
    const tab = tile && activeTab(tile)
    const own = tab?.runId === run.id
    const primary = run.repos?.find((each) => each.primary)?.workspace_id ?? run.workspace_id
    const view = own ? resolveView({ runId: run.id, view: tab.view }, run, cap, s.runViewMemory) : tab?.view
    return JSON.stringify([
      s.route.name, s.route.params.agent, s.tiles.focused, tab?.runId, view, [...(tab?.panels ?? [])].sort(), own && tab.repo === primary ? undefined : tab?.repo,
    ])
  }
  const leftByPress = useRef(false)
  const pressInDetails = (event: React.MouseEvent) => {
    const host = event.nativeEvent.currentTarget
    if (inline || !overlayDetails || !host) return
    const before = place()
    const press = event.nativeEvent
    // Added during the press to the node whose listener React is dispatching it from, so it runs after React's bubble
    // listener there, in the same task: no microtask runs between them, and an inner stopPropagation stops neither.
    const after = (event: Event) => {
      host.removeEventListener('click', after)
      if (event !== press || place() === before) return
      leftByPress.current = true
      setOverlayDetails(false)
    }
    host.addEventListener('click', after)
  }
  const pullRequest = { ...runPullRequest, panel: runPullRequest.panel && <div className="contents" onClickCapture={pressInDetails}>{runPullRequest.panel}</div> }
  const details = (inset: boolean) => (
    <RunDetails run={run} shown={shown} agent={agent} agentName={agentName} room={room} nav={nav} inset={inset} noteFocus={noteFocus} onNoteFocused={() => setNoteFocus(false)} notesWide={notesShownInRail} pullRequest={pullRequest} />
  )

  return (
    <RunParamsContext value={params}>
    <FrameFocusContext value={focused}>
    <Tabs value={view} onValueChange={(next) => isRunView(next) && go(next)} asChild>
    <div ref={setRow} className="flex h-full min-w-0 flex-col">
      <RunHeader
        run={run}
        view={view}
        views={views}
        shown={shown}
        onPanel={(item) => (open.includes(item) ? changeTiles((layout) => withoutPanel(layout, run.id, item)) : go(item))}
        arrows={arrows}
        onArrow={onArrow}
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
          setDetails(true)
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
      <div className="flex min-h-0 flex-1">
        <div className="relative flex min-h-0 min-w-0 flex-1 overflow-x-clip">
        <div className="flex min-w-0 flex-1 flex-col">
        {!mobile && <MainViewTab ref={tabRef} views={main} covering={covered ? open : []} elsewhere={elsewhere} uncover={uncover} arrows={arrows} onArrow={onArrow} />}
        {/* A column that covers all of the main view leaves none of it to reach. */}
        <div className="flex min-h-0 flex-1 flex-col" inert={covered}>
        {/* Isolated, so no layer of a view rises over the tab or the panel column. */}
        <div
          ref={paneRef}
          data-main-pane=""
          className="relative isolate min-h-0 min-w-0 flex-1"
          // The tab rises 1px over the header's line, so 1px less of it lies over the view.
          style={mobile ? undefined : { '--main-tab-w': `${tab.width}px`, '--main-tab-h': `${tab.height - 1}px` } as CSSProperties}
        >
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
                textarea={textarea}
                focusComposer={composeRequested && !covered}
                onComposing={(focused) => {
                  if (focused) setComposeRequested(false)
                }}
                shells={shells}
                switchable={switchable}
                notesWide={notesWide}
                changesBeside={open.includes('changes')}
              />
            </TabsContent>
          )}
          {view === 'trace' && (
            <TabsContent value="trace" aria-label={runViewLabel.trace} className={panel}>
              <TraceView run={run} nav={nav} />
            </TabsContent>
          )}
          {terminalHost && !open.includes('terminal') && (
            <TabsContent value="terminal" aria-label={runViewLabel.terminal} forceMount inert={view !== 'terminal'} className={cn(panel, view !== 'terminal' && 'invisible')}>
              <TerminalView run={run} agent={agent} shells={shells} onCaptures={openCaptures} />
            </TabsContent>
          )}
          {visited.has('changes') && !open.includes('changes') && (
            <TabsContent value="changes" aria-label={runViewLabel.changes} forceMount inert={view !== 'changes'} className={cn(panel, view !== 'changes' && 'invisible')}>
              <ChangesView runID={run.id} agent={agent} agentName={agentName} />
            </TabsContent>
          )}
          {files && visited.has('files') && !open.includes('files') && (
            <TabsContent value="files" aria-label={runViewLabel.files} forceMount inert={view !== 'files'} className={cn(panel, view !== 'files' && 'invisible')}>
              <RunFiles run={run} shown={view === 'files'} />
            </TabsContent>
          )}
          {view === 'browser' && (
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
            collapsed={!dockedOpen}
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
        </div>
        {open.length + kept.length > 0 && measured && (
          <PanelColumn
            runId={run.id}
            panels={open}
            kept={kept}
            areaWidth={area}
            minWidth={panelsFill ? area : minRunPanelWidth}
            maxWidth={panelsFill ? area : area - (panelsOver ? uncoveredWidth : minReadableWidth)}
            overlay={panelsOver}
            covers={panelsFill}
            tabWidth={tab.width}
            inset={aside}
            beside={roomBeside}
            asked={asked}
            onClose={(item) => changeTiles((layout) => withoutPanel(layout, run.id, item))}
            onDetach={(item, panel) => {
              openToSide(run.id, item, panel)
              requestAnimationFrame(() => focusHeading(useStore.getState().tiles.focused))
            }}
          >
            {(item) => (
              <RunParamsContext value={panelParams[item]!}>
                {item === 'terminal' && <TerminalView run={run} agent={agent} shells={shells} onCaptures={openCaptures} />}
                {item === 'changes' && <ChangesView runID={run.id} agent={agent} agentName={agentName} />}
                {item === 'files' && <RunFiles run={run} shown={open.includes('files')} />}
                {item === 'browser' && <BrowserView runID={run.id} agent={agent} agentName={agentName} onCaptures={openCaptures} />}
              </RunParamsContext>
            )}
          </PanelColumn>
        )}
        </div>
      {agentInline && agentID && (
        <aside aria-label="Subagent" className="flex w-[28rem] shrink-0 flex-col border-l border-seam bg-canvas">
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
        <aside id={workflowPanelID} aria-label="Session tree" className="flex w-80 shrink-0 flex-col border-l border-seam bg-canvas">
          <WorkflowPanel run={run} shown={shown} agent={agent} nav={nav} onClose={() => setWorkflow(false)} />
        </aside>
      )}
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
      {inline && detailsOpen && (
        <aside id="run-details" aria-label="Session details" style={{ width: detailsWidth }} className="relative shrink-0 border-l border-seam bg-canvas">
          <div className="h-full overflow-y-auto">{details(true)}</div>
          <ResizeDetails width={detailsWidth} max={detailsMaxWidth} onResize={setRunDetailsWidth} className="-left-1 coarse:-left-2" />
        </aside>
      )}
      {!inline && (
        <Dialog open={detailsOpen} onOpenChange={setDetails}>
          <DialogContent
            id="run-details"
            variant={mobile ? 'bottom' : 'side'}
            aria-describedby={undefined}
            onOpenAutoFocus={(event) => {
              event.preventDefault()
              ;(event.currentTarget as HTMLElement).focus()
            }}
            onCloseAutoFocus={(event) => {
              if (leftByPress.current) {
                leftByPress.current = false
                event.preventDefault()
                // Where nothing at the place gone to took the keyboard, its tile's heading does, as when focus moves between tiles.
                // A phone has no tiles and focuses no heading on a view change; its selected view tab names where the person is.
                if (document.activeElement !== document.body) return
                if (mobile) rowNode.current?.querySelector<HTMLElement>('[role=tablist][aria-label="Session views"] [role=tab][aria-selected=true]')?.focus()
                else focusHeading(useStore.getState().tiles.focused)
                return
              }
              if (!returnTo.current?.isConnected) return
              event.preventDefault()
              returnTo.current.focus()
            }}
            onClickCapture={pressInDetails}
            style={mobile ? undefined : { width: detailsWidth }}
            // On a phone only Details scrolls, under the title and Close; what sticks inside it holds to that one scroller. Clipped, not
            // hidden: a hidden overflow is still a scroller, which scrollIntoView would move the title and Close in.
            className={mobile ? 'flex flex-col overflow-clip' : undefined}
          >
            <div className={cn('flex min-h-0 flex-col gap-1 px-4 pt-4 max-md:p-0', !mobile && 'overflow-y-auto')}>
              <DialogTitle className={mobile ? 'border-b border-seam pb-3' : undefined}>Session details</DialogTitle>
              {mobile ? <div className="-mx-4 min-h-0 overflow-y-auto px-4">{details(false)}</div> : details(false)}
            </div>
            {!mobile && <ResizeDetails width={detailsWidth} max={detailsMaxWidth} onResize={setRunDetailsWidth} className="left-0 coarse:w-4" />}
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
          setDetails(true)
        }}
      />
      <RawEventsDialog
        run={run}
        open={dialog === 'events'}
        onOpenChange={(open) => setDialog(open ? 'events' : null)}
        returnTo={returnTo.current}
      />
      </div>
    </div>
    </Tabs>
    </FrameFocusContext>
    </RunParamsContext>
  )
}

registerRoute('run', RunRoute)
