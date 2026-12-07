import { useCallback, useContext, useLayoutEffect, useState } from 'react'
import type * as React from 'react'
import { ArrowUpRight, Camera, ChevronDown, Eye, MessageSquarePlus, Network, PanelRight, ScrollText } from '@/components/icons'
import { permissionLabel, permissions } from '@/components/launch/permission-control'
import { ReasonWarning } from '@/components/reason-warning'
import { RunActions, type MenuPoint } from '@/components/run-actions'
import { RunRetention } from '@/components/run-retention'
import { UnpublishedBranches } from '@/components/unpublished-branches'
import { narrowBelow } from '@/components/tiles/area'
import { ConnectionLine } from '@/components/shell/connection'
import { Badge } from '@/components/ui/badge'
import { PerUseBadge } from '@/components/per-use-badge'
import { Button } from '@/components/ui/button'
import { ProgressBar } from '@/components/ui/progress-bar'
import { Menu, MenuContent, MenuRadioGroup, MenuRadioItem, MenuTrigger } from '@/components/ui/menu'
import { StatusDot } from '@/components/ui/status-dot'
import { useIsMobile } from '@/lib/breakpoints'
import { memberName } from '@/lib/member-name'
import { runLoginName, useRunAccountOwner, useRunAccountWords, useRunPayer } from '@/lib/run-account'
import { extraRepoCount, repoLabel } from '@/lib/repos'
import { isSudo } from '@/lib/run-requests'
import type { AgentInfo } from '@/lib/types'
import { useClock } from '@/lib/clock'
import { useElementSize, useReducedMotion } from '@/lib/hooks'
import { shortcutLabel } from '@/lib/keybindings'
import { needsYou, terminalAction } from '@/lib/needs-you'
import { runLabel, stateName, stateTitle, stateWords, toneOf, waitLine } from '@/lib/status'
import { cn } from '@/lib/utils'
import { watchHint, watchRoute } from '@/lib/watches'
import { FrameFocusContext } from '@/routes/run/agent-context'
import { modeLabel } from '@/routes/run/agent-name'
import { AutoAllowBadge } from '@/routes/run/auto-allow-status'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { RunLineage, useChildRunsItems } from '@/routes/run/child-runs'
import { useModeSwitch } from '@/routes/run/mode-switch'
import { PresenceControls, PresenceErrors } from '@/routes/run/multiplayer-controls'
import { useOpenInEditor } from '@/routes/run/open-in-editor'
import { RunLinearIssue } from '@/routes/run/linear-issue'
import { useRunPullRequest } from '@/routes/run/pull-request'
import { requestCardID } from '@/routes/run/requests'
import { PhoneRunHeader } from '@/routes/run/phone-header'
import { runViewIcon } from '@/routes/run/view-icons'
import { PanelToggles, panelOrder } from '@/routes/run/panels'
import { isPanelView, isRunView, runViewLabel, type RunView } from '@/routes/run/views'
import type { FrameTile } from '@/routes/run'
import { useStore } from '@/store'
import { agentMailVia, heldFor, unansweredQuestions } from '@/store/collaboration'
import { useHeaderPrimary, useNeedsYouRuns, useRunPresentation, useRunSince } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'
import type { NavigateOptions } from '@/store/ui'
import { agentState } from '@/store/subagents'
import { stateContextOf } from '@/store/selectors'
import { runWatch } from '@/store/watches'

export interface RunNavigation {
  go: (view: RunView, options?: NavigateOptions, params?: Record<string, string>) => void
  reveal: (cardID: string) => void
  /** Opens Chat with its composer focused. */
  focusComposer: () => void
  focusRequest: () => void
}

interface FrameAction {
  label: string
  act: () => void
}

/** The needs-you table names the action; the frame performs it in place. `shown` are the views on screen in the frame. */
export function usePrimaryAction(run: RunRecord, shown: RunView[], agent: AgentTerminal, nav: RunNavigation): FrameAction | null {
  const now = useClock()
  const condition = useStore((s) => needsYou(run, stateContextOf(s, now)))
  const room = useStore((s) => s.roomMessages[run.id])
  const selfID = useStore((s) => s.info?.member.id)
  const presented = useRunPresentation(run)
  const requested = useStore((s) => Boolean(s.acpSessions[run.id]?.pending.length))
  // A finished run asks nothing of anyone, so Review is not a needs-you action.
  if (!condition) {
    return presented.state === 'ready' && run.member_id === selfID && !shown.includes('changes')
      ? { label: 'Review', act: () => nav.go('changes', { remember: false }) }
      : null
  }

  const action = condition.action(run)
  const openTerminal = (): FrameAction | null =>
    !agent.hasAgentTerminal || shown.includes('terminal')
      ? null
      : { label: action.label, act: () => { nav.go('terminal', { remember: false }); if (!agent.localControl && !agent.controlUnavailable) agent.session.takeControl() } }

  // Chat answers a pending request on its card, which is the tile's one filled button.
  if (action.kind === 'reply') return requested && shown.includes('session') ? null : { label: action.label, act: nav.focusComposer }
  switch (condition.target) {
    case 'changes':
      return shown.includes('changes') ? null : { label: action.label, act: () => nav.go('changes', { remember: false }) }
    case 'notes': {
      const question = unansweredQuestions(room ?? []).find((m) => m.actor_id !== run.member_id)
      return { label: action.label, act: () => nav.reveal(question ? requestCardID.question(question.id) : 'details-needs-you') }
    }
    case 'request': {
      if (action.label === terminalAction.label) return openTerminal()
      const steer = condition.id === 'queued-message' ? heldFor(room ?? [], selfID)[0] : undefined
      const input = run.pending_inputs?.find((request) => isSudo(request) === (condition.id === 'sudo'))
      if (!steer && input && run.acp && !isSudo(input)) return { label: action.label, act: () => nav.focusRequest() }
      const card = steer ? requestCardID.steer(steer.id) : input ? requestCardID.input(input.id) : 'details-needs-you'
      return { label: steer?.via === agentMailVia ? 'Agent mail' : action.label, act: () => nav.reveal(card) }
    }
    case 'terminal':
      return openTerminal()
    case 'question': {
      const question = useStore.getState().askItems?.[run.id]?.question
      return question ? { label: action.label, act: () => useStore.getState().navigate('needs-you', { question }) } : null
    }
    case 'run':
      return null
  }
}

/** A phone's header line cuts what a wait last read short, so it gets a line of its own. */
function WaitLine({ run }: { run: RunRecord }) {
  const shown = useRunPresentation(run)
  const now = useClock()
  const line = shown.state === 'needs-you' && shown.wait?.kind === 'system_fault'
    ? stateWords(shown, undefined, now).detail
    : waitLine(shown.wait, shown.state, now)
  if (!line) return null
  return (
    <p className="flex gap-1.5 border-b border-seam px-4 py-1 text-ui-sm text-muted">
      <StatusDot tone={toneOf(shown)} className="mt-1" />
      <span className="min-w-0 break-words">{line}</span>
    </p>
  )
}

/**
 * The state's dot and label, for which `chip` stands in, then on a wide row the reason and what the session runs as.
 * `compact` is a row under 800px, where the per-use badge names who pays instead of the account line.
 * `squeeze` is a run that names a login or is billed per use, whose row folds the label and keeps the mode to make room for it.
 */
export function StateLine({ run, agentName, narrow, compact, squeeze, controls, chip }: { run: RunRecord; agentName: string; narrow: boolean; compact: boolean; squeeze: boolean; controls: boolean; chip?: React.ReactNode }) {
  const presented = useRunPresentation(run)
  const asks = useNeedsYouRuns([run.id]).has(run.id)
  const presentation = run.switching
    ? { state: 'working' as const, reason: `Switching to ${modeLabel[run.switching] ?? run.switching}…` }
    : presented
  const { state } = presentation
  const subagents = useStore((s) =>
    state === 'waiting-agents'
      ? Object.values(s.acpSessions[run.id]?.agents.agents ?? {}).filter((agent) => agentState(agent) === 'running').length
      : 0,
  )
  const since = useRunSince(run, state)
  const words = stateWords(presentation, since, useClock())
  const detail = [
    subagents > 0 && !chip && `${subagents} ${subagents === 1 ? 'subagent' : 'subagents'} running`,
    words.label !== stateName(presentation) && words.label,
    words.detail,
  ]
    .filter(Boolean)
    .join(' · ')
  const account = useRunAccountWords(run)
  const payer = useRunPayer(run)
  const owner = useRunAccountOwner(run)
  const login = runLoginName(run)
  // A fallback with no login to name reads, and wraps out of sight, as it did before logins.
  const accountID = !squeeze && run.requested_account_member_id ? run.account_member_id ?? '' : ''
  const accountOwner = useStore((s) => memberName(s, accountID))
  // Whose account pays stays in sight at every width; on a narrow row the viewer's own subscription login leaves with the rest.
  const pinned = account !== null && squeeze && (payer !== null || owner !== null || !narrow)
  const shortAccount = compact && owner !== null && login ? `${owner}'s login ${login}` : account
  const mode = modeLabel[run.mode] ?? run.mode
  const watch = useStore((s) => runWatch(s, run.id))
  const navigate = useStore((s) => s.navigate)
  const part = 'flex h-full min-w-0 items-center gap-1.5'
  const [reasonRef, reason] = useElementSize<HTMLDivElement>()
  // Under its 96px floor the reason goes whole, so that it and not the view switch gives way.
  const short = reason.width > 0 && reason.width < 96
  const bare = narrow || (short && !squeeze)
  const name = stateName(presentation)
  const [label, setLabelNode] = useState<HTMLSpanElement | null>(null)
  const [labelRef, labelBox] = useElementSize<HTMLSpanElement>()
  const setLabel = useCallback((node: HTMLSpanElement | null) => {
    setLabelNode(node)
    labelRef(node)
  }, [labelRef])
  // The label is the first part a full row squeezes, and folds to its dot; it returns once the reason's room holds it.
  const [folded, setFolded] = useState<{ name: string; width: number } | null>(null)
  useLayoutEffect(() => {
    if (!label) return
    if (folded === null) {
      if (label.scrollWidth > label.clientWidth) setFolded({ name, width: label.scrollWidth })
    } else if (folded.name !== name || reason.width >= folded.width + 6) setFolded(null)
  }, [label, folded, name, labelBox.width, reason.width])
  return (
    <>
      {chip ? (
        <>
          <span role="status" className="sr-only">{name}</span>
          {chip}
        </>
      ) : (
        <span className={squeeze ? 'flex min-w-0 items-center gap-1.5 text-ui-sm' : 'flex shrink-0 items-center gap-1.5 text-ui-sm'} title={stateTitle(presentation, since)}>
          <StatusDot tone={toneOf(presentation)} pulse={state === 'working'} />
          <span ref={squeeze ? setLabel : undefined} role={controls ? 'status' : undefined} className={!squeeze ? 'font-medium' : folded ? 'sr-only' : 'min-w-0 overflow-hidden font-medium whitespace-nowrap'}>{name}</span>
        </span>
      )}
      {/* One line of a wrapping row: a part that does not fit whole wraps out of sight with its separator, and the reason, first, is the one that truncates. */}
      <div
        ref={reasonRef}
        className="flex h-full min-w-0 flex-1 basis-0 flex-wrap content-start gap-x-1.5 overflow-hidden whitespace-nowrap text-ui-sm text-muted"
        title={narrow ? undefined : stateTitle(presentation, since)}
      >
        {!bare && (
          <>
            {/* Without the reason the first part could not wrap away and would truncate instead. */}
            {short && <span aria-hidden className="h-full" />}
            {detail && !short && (
              <span className={part}>
                <span aria-hidden>·</span>
                <span className={asks && !run.switching ? 'min-w-0 truncate text-text' : 'min-w-0 truncate'}>{detail}</span>
              </span>
            )}
            {run.linear_issue && (
              <span className={part}>
                <span aria-hidden>·</span>
                <RunLinearIssue run={run} />
              </span>
            )}
            {extraRepoCount(run) > 0 && (
              <span className={part}>
                <span aria-hidden>·</span>
                <span className="min-w-0 truncate" title={run.repos!.map((repo) => repo.name).join(', ')}>{repoLabel(run.repos![0]!.name, run)}</span>
              </span>
            )}
            <span className={part}>
              <span aria-hidden>·</span>
              <span className="min-w-0 truncate" title={[agentName, mode, run.model, run.effort].filter(Boolean).join(' · ')}>
                <span className="sr-only">{agentName} · </span>
                {mode}
              </span>
            </span>
            {accountID && (
              <span className={part}>
                <span aria-hidden>·</span>
                <span className="min-w-0 truncate">On {accountOwner}&apos;s account (fallback)</span>
              </span>
            )}
            {run.via && (
              <span className={part}>
                <span aria-hidden>·</span>
                <span className="min-w-0 truncate">Launched via {run.via}</span>
              </span>
            )}
          </>
        )}
      </div>
      {pinned && !(compact && payer) && (
        <span className="max-w-1/2 min-w-0 truncate text-ui-sm text-muted" title={account}>{shortAccount}</span>
      )}
      {/* What the session costs stays when every other part has gone. */}
      {payer && <PerUseBadge className="shrink-0" payer={compact ? payer.payer : undefined} title={payer.title} />}
      {!narrow && run.permission && run.permission !== 'default' && (
        <Badge tone={run.permission === 'root' ? 'needs-you' : 'neutral'} className="shrink-0" title={permissions.find((p) => p.value === run.permission)?.detail}>{permissionLabel(run.permission)}</Badge>
      )}
      {!narrow && <AutoAllowBadge run={run} />}
      {!narrow && controls && watch && (
        <Button
          variant="quiet"
          size="sm"
          hint={watchHint(watch)}
          className="shrink-0"
          onClick={() => {
            const route = watchRoute(watch.id)
            navigate(route.name, route.params)
          }}
        >
          <Eye aria-hidden />
          <span className="sr-only">{watch.state === 'paused' ? 'Watch paused' : watch.state === 'error' ? 'Watch failing' : 'Watch on'}</span>
        </Button>
      )}
    </>
  )
}

/**
 * The view that fills the tile, named on a button that drops a menu of the
 * others. A view on screen in another tile carries an arrow there, and
 * picking it goes to that tile.
 */
function MainViewMenu({ view, views, go, arrows }: {
  view: RunView
  views: RunView[]
  go: (view: RunView) => void
  arrows: FrameTile['arrows']
}) {
  const Icon = runViewIcon[view]
  return (
    <Menu>
      <MenuTrigger asChild>
        <Button variant="ghost" size="sm" aria-label={`View: ${runViewLabel[view]}`} className="shrink-0 gap-1 px-1.5 aria-expanded:bg-hover-chrome aria-expanded:text-text">
          <Icon aria-hidden />
          {runViewLabel[view]}
          <ChevronDown aria-hidden className="size-3 text-muted" />
        </Button>
      </MenuTrigger>
      <MenuContent align="start">
        <MenuRadioGroup value={view} onValueChange={(next) => isRunView(next) && go(next)}>
          {views.map((item) => {
            const ItemIcon = runViewIcon[item]
            const arrow = arrows[item]
            return (
              <MenuRadioItem key={item} value={item} title={arrow?.where}>
                <ItemIcon aria-hidden />
                {runViewLabel[item]}
                {arrow && <ArrowUpRight aria-label={arrow.where} className="ml-auto size-3 text-muted" />}
              </MenuRadioItem>
            )
          })}
        </MenuRadioGroup>
      </MenuContent>
    </Menu>
  )
}

export function RunHeader({
  run,
  view,
  views,
  shown,
  onPanel,
  arrows,
  onArrow,
  agent,
  nav,
  keyboard,
  detailsOpen,
  onDetails,
  onComment,
  onCaptures,
  onEvents,
  menuAt,
  onMenuClose,
  agentName,
  agentEntry,
  workflow,
  onWorkflow,
  controls,
}: {
  run: RunRecord
  agentName: string
  agentEntry: AgentInfo | undefined
  /** The Session tree chip, which is the state's dot and label on a wide desktop tile. */
  workflow: React.ReactNode
  /** Opens the session tree, which a phone or a narrow tile lists under the session's actions instead of the chip. */
  onWorkflow: (returnTo: HTMLElement | null) => void
  view: RunView
  views: RunView[]
  /** The views on screen in the tile: `view` and the panels open beside it. */
  shown: RunView[]
  /** Opens or closes a panel. */
  onPanel: (view: RunView) => void
  arrows: FrameTile['arrows']
  onArrow: FrameTile['onArrow']
  agent: AgentTerminal
  nav: RunNavigation
  /** The phone's soft keyboard is up, so the header folds to one row. */
  keyboard: boolean
  detailsOpen: boolean
  onDetails: (returnTo: HTMLElement | null) => void
  onComment: (returnTo: HTMLElement | null) => void
  onCaptures: (returnTo: HTMLElement | null) => void
  onEvents: (returnTo: HTMLElement | null) => void
  /** This desktop tile carries the session's controls; its other tiles show the switch and the state alone. */
  controls: boolean
  /** Where a right-click opened the session's menu, desktop only. */
  menuAt: MenuPoint | null
  onMenuClose: () => void
}) {
  const mobile = useIsMobile()
  const [rowRef, row] = useElementSize<HTMLElement>()
  const narrow = row.width > 0 && row.width < narrowBelow
  const compact = row.width > 0 && row.width < 800
  const squeeze = runLoginName(run) !== '' || !!run.account_login_per_use
  const primary = usePrimaryAction(run, shown, agent, nav)
  const modeSwitch = useModeSwitch(run, agent, agentEntry)
  const pullRequest = useRunPullRequest(run, agent, agentName)
  const editor = useOpenInEditor(run)
  const childRunsItems = useChildRunsItems(run)
  const focused = useContext(FrameFocusContext)
  const reducedMotion = useReducedMotion()
  useHeaderPrimary(focused && Boolean(primary))
  const extra = [
    { id: 'comment', label: 'Leave a comment…', Icon: MessageSquarePlus, onSelect: onComment },
    ...(modeSwitch.item ? [modeSwitch.item] : []),
    ...(editor.item ? [editor.item] : []),
    ...childRunsItems,
    { id: 'captures', label: 'Captures…', Icon: Camera, onSelect: onCaptures },
    { id: 'events', label: 'Raw events…', Icon: ScrollText, onSelect: onEvents },
  ]
  const dialogs = (
    <>
      {modeSwitch.dialog}
      {pullRequest.panel}
      {editor.dialog}
    </>
  )

  if (mobile) {
    return (
      <>
        <PhoneRunHeader
          run={run}
          view={view}
          views={views}
          nav={nav}
          agentName={agentName}
          keyboard={keyboard}
          primary={primary}
          detailsOpen={detailsOpen}
          onDetails={onDetails}
          onWorkflow={onWorkflow}
          extra={extra}
          pullRequest={pullRequest.status}
        />
        {!keyboard && <WaitLine run={run} />}
        {!keyboard && <ReasonWarning warning={run.warning} className="border-b border-seam px-4 py-1" />}
        {!keyboard && <RunLineage run={run} />}
        <RunRetention run={run} className="border-b border-seam px-4 py-2" />
        <UnpublishedBranches refusals={run.publish_refusals} className="border-b border-seam px-4 py-2" />
        {dialogs}
      </>
    )
  }

  const Heading = focused ? 'h1' : 'h2'
  const toggles = (
    <PanelToggles
      runId={run.id}
      views={panelOrder.filter((item) => views.includes(item) && isPanelView(run, item))}
      main={view}
      shown={shown}
      arrows={arrows}
      onArrow={onArrow}
      onToggle={onPanel}
    />
  )
  return (
    <>
      <header ref={rowRef} data-slot="pane-header" className="@container/views relative flex h-8 shrink-0 items-center gap-1.5 border-b border-seam px-2 coarse:h-11">
        <Heading tabIndex={-1} className="sr-only">{runLabel(run)}</Heading>
        {controls && run.mode === 'acp' && <PresenceControls run={run} agent={agent} wide={!narrow} />}
        <MainViewMenu view={view} views={views.filter((item) => item === view || !isPanelView(run, item))} go={nav.go} arrows={arrows} />
        <StateLine run={run} agentName={agentName} narrow={narrow} compact={compact} squeeze={squeeze} controls={controls} chip={controls && !narrow ? workflow : undefined} />
        {/* One element whether or not this tile has the controls, so a switch that moves them to another tile keeps its focus. */}
        <div {...(controls && { role: 'toolbar', 'aria-label': 'Session actions' })} className="flex shrink-0 items-center gap-1">
          {controls && !narrow && pullRequest.status}
          {controls && primary && <Button size="sm" variant={focused ? 'primary' : 'secondary'} onClick={primary.act}>{primary.label}</Button>}
          {toggles}
          {/* Held in every tile, so the press that moves the controls here does not move the switches out from under it. */}
          <div aria-hidden={!controls || undefined} inert={!controls} className={cn('flex items-center gap-1', !controls && 'invisible')}>
            <Button
              variant="ghost"
              size="icon"
              label={detailsOpen ? 'Hide details' : 'Show details'}
              hint={`Details (${shortcutLabel('run-details')})`}
              aria-expanded={detailsOpen}
              aria-controls="run-details"
              className={cn(detailsOpen && 'bg-hover-chrome text-text')}
              onClick={(event) => onDetails(event.currentTarget)}
            >
              <PanelRight />
            </Button>
            <RunActions
              run={run}
              compact
              extra={narrow ? [{ id: 'workflow', label: 'Session tree', Icon: Network, onSelect: onWorkflow }, ...pullRequest.more, ...extra] : extra}
              at={menuAt}
              onAtClose={onMenuClose}
            />
          </div>
        </div>
        {controls && agent.takeover.holderProgress !== undefined && !agent.takeover.review && (
          <ProgressBar
            role="progressbar"
            aria-label="A teammate is holding to request control"
            value={reducedMotion ? 1 : agent.takeover.holderProgress}
            max={1}
            className="absolute inset-x-0 bottom-0 h-0.5 rounded-none bg-transparent"
            fillClassName="rounded-none bg-state-failed"
          />
        )}
      </header>
      <ReasonWarning warning={run.warning} className="border-b border-seam px-4 py-1" />
      {/* Drawn in each of the session's tiles so that focus moves no pane, and read out from one. */}
      <div aria-hidden={!controls || undefined} className="contents">
        {run.mode === 'acp' && <PresenceErrors run={run} agent={agent} />}
      </div>
      <RunLineage run={run} />
      <RunRetention run={run} className="border-b border-seam px-4 py-2" />
      <UnpublishedBranches refusals={run.publish_refusals} className="border-b border-seam px-4 py-2" />
      <div aria-hidden={!controls || undefined} className="contents">
        <ConnectionLine className="border-b border-seam px-4 py-1" />
      </div>
      {dialogs}
    </>
  )
}
