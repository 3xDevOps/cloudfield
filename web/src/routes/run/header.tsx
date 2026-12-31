import { useCallback, useContext, useLayoutEffect, useReducer, useRef, useState } from 'react'
import type * as React from 'react'
import { AppWindow, ArrowUpRight, Camera, Copy, Eye, MessageSquarePlus, MessagesSquare, Network, ScrollText, Users } from '@/components/icons'
import { permissionLabel, permissions } from '@/components/launch/permission-control'
import { ReasonWarning } from '@/components/reason-warning'
import { RunActions, type MenuPoint } from '@/components/run-actions'
import { Slot } from '@/components/slots'
import { ParkedCheckouts } from '@/components/parked-checkouts'
import { UnpublishedBranches } from '@/components/unpublished-branches'
import { narrowBelow } from '@/components/tiles/area'
import { ConnectionLine } from '@/components/shell/connection'
import { Badge } from '@/components/ui/badge'
import { PerUseBadge } from '@/components/per-use-badge'
import { Button } from '@/components/ui/button'
import { ProgressBar } from '@/components/ui/progress-bar'
import { StateBadge, StatusMark, UnreadMark } from '@/components/ui/status-dot'
import { TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Tooltip } from '@/components/ui/tooltip'
import { WorkspaceIcon } from '@/components/ui/workspace-icon'
import { useIsMobile } from '@/lib/breakpoints'
import { copyText } from '@/lib/clipboard'
import { runLoginName, useRunAccountOwner, useRunAccountWords, useRunPayer } from '@/lib/run-account'
import { extraRepoCount, repoLabel } from '@/lib/repos'
import { isSudo } from '@/lib/run-requests'
import type { AgentInfo } from '@/lib/types'
import { useClock } from '@/lib/clock'
import { useElementSize, useReducedMotion } from '@/lib/hooks'
import { terminalAction } from '@/lib/needs-you'
import { headerStateName, markOf, runLabel, stateName, stateTitle, stateWords, toneOf, waitLine } from '@/lib/status'
import { cn } from '@/lib/utils'
import { watchHint, watchRoute } from '@/lib/watches'
import { HeaderNewConversation, useAgentAction } from '@/routes/run/agent-callout'
import { FrameFocusContext } from '@/routes/run/agent-context'
import { modeLabel } from '@/routes/run/agent-name'
import { AutoAllowBadge } from '@/routes/run/auto-allow-status'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { RunLineage, useChildRunsItems } from '@/routes/run/child-runs'
import { useHarnessSwitch } from '@/routes/run/harness-switch'
import { useModeSwitch } from '@/routes/run/mode-switch'
import { useSubscriptionSwitch } from '@/routes/run/subscription-switch'
import { PresenceControls, PresenceErrors, usePresenceSummary, useSharedPresence, useTakeoverParty } from '@/routes/run/multiplayer-controls'
import { useOpenInEditor } from '@/routes/run/open-in-editor'
import { RunLinearIssue } from '@/routes/run/linear-issue'
import type { RunPullRequest } from '@/routes/run/pull-request'
import { useDraftTyped } from '@/routes/run/composer-state'
import { requestCardID } from '@/routes/run/requests'
import { useResumeAction } from '@/routes/run/resume-action'
import { PhoneRunHeader } from '@/routes/run/phone-header'
import { runViewIcon } from '@/routes/run/view-icons'
import { sideQuestionsID } from '@/routes/run/side-questions'
import { runViewLabel, type RunView } from '@/routes/run/views'
import type { FrameTile } from '@/routes/run'
import { useStore } from '@/store'
import { agentMailVia, heldFor, unansweredQuestions } from '@/store/collaboration'
import { useNeedsYouRuns, useRunPresentation, useRunSince, useSessionNeed } from '@/store/hooks'
import { useParks } from '@/store/parks'
import type { RunRecord } from '@/store/runs'
import type { NavigateOptions } from '@/store/ui'
import { agentState } from '@/store/subagents'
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
  disabled?: boolean
}

/** The needs-you table names the action; the frame performs it in place. `shown` are the views on screen in the frame. */
export function usePrimaryAction(run: RunRecord, shown: RunView[], agent: AgentTerminal, nav: RunNavigation): FrameAction | null {
  const condition = useSessionNeed(run)
  const questionID = useStore((s) => s.askItems?.[run.id]?.question ?? s.ignoredItems?.[run.id]?.find((item) => item.question)?.question?.id)
  const room = useStore((s) => s.roomMessages[run.id])
  const selfID = useStore((s) => s.info?.member.id)
  const presented = useRunPresentation(run, 'header')
  const requested = useStore((s) => Boolean(s.acpSessions[run.id]?.pending.length))
  const agentAction = useAgentAction(run)
  // A refusal shows in the callout above Chat's composer and the terminal.
  const agentStart = agentAction && {
    ...agentAction,
    act: () => {
      if (!shown.includes('session') && !shown.includes('terminal')) nav.go('terminal', { remember: false })
      agentAction.act()
    },
  }
  // A finished run asks nothing of anyone, so Review is not a needs-you action.
  if (!condition) {
    return agentStart ?? (presented.state === 'ready' && run.member_id === selfID && !shown.includes('changes')
      ? { label: 'Review', act: () => nav.go('changes', { remember: false }) }
      : null)
  }

  const action = condition.action(run)
  const openTerminal = (): FrameAction | null =>
    !agent.hasAgentTerminal || shown.includes('terminal')
      ? null
      : { label: action.label, act: () => { nav.go('terminal', { remember: false }); if (!agent.localControl && !agent.controlUnavailable) agent.session.takeControl() } }

  // Chat answers a pending request on its card, which is the tile's one filled button.
  if (action.kind === 'reply') return requested && shown.includes('session') ? null : { label: action.label, act: nav.focusComposer }
  switch (condition.target(run)) {
    // Chat and Terminal show the form that answers it.
    case 'chat':
      return shown.includes('session') || shown.includes('terminal') ? null : { label: action.label, act: () => nav.go('session', { remember: false }) }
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
      return questionID ? { label: action.label, act: () => useStore.getState().navigate('needs-you', { question: questionID }) } : null
    }
    case 'run':
      return agentStart
  }
}

// The views a desktop tile docks an Enhanced session's message box under, as routes/run/index.tsx does.
const dockViews: RunView[] = ['changes', 'files', 'trace']

/**
 * The header's filled action, and Resume plain beside it when the session asks for another one, such as Review, or while
 * the message box on screen, Chat's or the docked one, holds a message, whose Resume and send is then the filled one.
 */
export function useHeaderActions(run: RunRecord, shown: RunView[], agent: AgentTerminal, nav: RunNavigation) {
  const needed = usePrimaryAction(run, shown, agent, nav)
  const docked = !useIsMobile() && run.acp === true && agent.steerable && dockViews.includes(shown[0])
  const resume = useResumeAction(run, shown.includes('session') || docked || (!run.acp && shown.includes('terminal')))
  const typed = useDraftTyped(run.id) && (shown.includes('session') || docked)
  // Only Start again helps a session whose machine was removed; in the message box's place, or over the terminal, it is the page's one main button.
  if (run.machine?.state === 'lost') return { primary: (run.acp ? shown.includes('session') || docked : shown.includes('terminal')) ? null : resume.action, beside: null }
  const plain = Boolean(needed) || typed || run.sandbox?.waits_for_room === true
  return { primary: needed ?? (plain ? null : resume.action), beside: plain ? resume.action : null }
}

/** A phone's header line cuts what a wait last read short, so it gets a line of its own. */
function WaitLine({ run }: { run: RunRecord }) {
  const shown = useRunPresentation(run, 'header')
  const now = useClock()
  const line = shown.state === 'needs-you' && shown.wait?.kind === 'system_fault'
    ? stateWords(shown, undefined, now).detail
    : waitLine(shown.wait, shown.state, now)
  if (!line) return null
  return (
    <p className="flex gap-1.5 border-b border-seam px-4 py-1 text-ui-sm text-muted">
      <StatusMark tone={toneOf(shown)} mark={markOf(shown)} className="mt-px" />
      <span className="min-w-0 break-words">{line}</span>
    </p>
  )
}

/** The narrowest the state's reason shows; under it the reason goes whole. */
const reasonFloor = 96

/** The session's access tier, unless it is Default, and its Always allow. */
function AccessBadges({ run }: { run: RunRecord }) {
  return (
    <>
      {run.permission && run.permission !== 'default' && (
        <Badge tone={run.permission === 'root' ? 'warning' : 'neutral'} title={permissions.find((p) => p.value === run.permission)?.detail}><span className="truncate">{permissionLabel(run.permission)}</span></Badge>
      )}
      <AutoAllowBadge run={run} />
    </>
  )
}

/**
 * The state's dot and label, for which `chip` stands in, then on a wide row the reason and what the session runs as.
 * `compact` is a row under 800px, where the per-use badge names who pays instead of the account line.
 * `squeeze` is a run that names a login or is billed per use, whose reason keeps the mode under its 96px floor.
 * `accountFolded` drops the line naming the viewer's own login, the row's first fold, or, its last, lets a line naming who
 * else pays truncate, or under 800px folds the per-use badge that stands for it to its coins.
 * `badges` draws the access badges, which the chat card's head carries while it is on screen.
 */
export function StateLine({ run, agentName, narrow, compact, squeeze, accountFolded = false, controls, chip, people, badges = false }: { run: RunRecord; agentName: string; narrow: boolean; compact: boolean; squeeze: boolean; accountFolded?: boolean; controls: boolean; chip?: React.ReactNode; people?: React.ReactNode; badges?: boolean }) {
  const presented = useRunPresentation(run, 'status')
  const asks = useNeedsYouRuns([run.id]).has(run.id)
  const presentation = run.switching
    ? { state: 'working' as const, reason: run.switching === run.mode ? 'Switching agents…' : `Switching to ${modeLabel[run.switching] ?? run.switching}…` }
    : presented
  const { state } = presentation
  const subagents = useStore((s) =>
    state === 'waiting-agents'
      ? Object.values(s.acpSessions[run.id]?.agents.agents ?? {}).filter((agent) => agentState(agent) === 'running').length
      : 0,
  )
  const since = useRunSince(run, state, 'status')
  const words = stateWords(presentation, since, useClock())
  const name = headerStateName(run, presentation, useParks(run))
  const afterName = (text?: string) => (text?.startsWith(`${name}: `) ? text.slice(name.length + 2).replace(/^open the agent conversation: /, '') : text)
  const detail = [
    subagents > 0 && !chip && `${subagents} ${subagents === 1 ? 'subagent' : 'subagents'} running`,
    words.label !== stateName(presentation) && words.label !== name && afterName(words.label),
    // Completed already says what Marked complete or Finished would.
    state !== 'completed' && afterName(words.detail),
  ]
    .filter(Boolean)
    .join(' / ')
  const account = useRunAccountWords(run)
  const payer = useRunPayer(run)
  const owner = useRunAccountOwner(run)
  const login = runLoginName(run)
  // Whose account pays stays in sight at every width; the viewer's own subscription login leaves first, and on a narrow row.
  const pinned = account !== null && squeeze && (payer !== null || owner !== null || !narrow && !accountFolded)
  const shortAccount = compact && owner !== null && login ? `${owner}'s login ${login}` : account
  const mode = modeLabel[run.mode] ?? run.mode
  const watch = useStore((s) => runWatch(s, run.id))
  const navigate = useStore((s) => s.navigate)
  const part = 'flex h-full min-w-0 items-center gap-1.5'
  const [reasonRef, reason] = useElementSize<HTMLDivElement>()
  // Under its 96px floor the reason goes whole, so that it and not the state's label gives way.
  const short = reason.width > 0 && reason.width < reasonFloor
  const bare = narrow || (short && !squeeze)
  return (
    <>
      {chip ? (
        <>
          <span role="status" className="sr-only">{name}</span>
          {chip}
        </>
      ) : (
        <StateBadge tone={toneOf(presentation)} mark={markOf(presentation)} title={stateTitle(presentation, since)}>
          <span data-fold="text" role={controls ? 'status' : undefined}>{name}</span>
        </StateBadge>
      )}
      {people}
      {/* One line of a wrapping row: a part that does not fit whole wraps out of sight with its separator, and the reason, first, is the one that truncates. */}
      <div
        ref={reasonRef}
        data-slot="state-reason"
        className="flex h-full min-w-0 flex-1 basis-0 flex-wrap content-start gap-x-1.5 overflow-hidden whitespace-nowrap text-ui-sm text-muted"
        title={narrow ? undefined : stateTitle(presentation, since)}
      >
        {!bare && (
          <>
            {/* Without the reason the first part could not wrap away and would truncate instead. */}
            {short && <span aria-hidden className="h-full" />}
            {detail && !short && (
              <span className={part}>
                <span aria-hidden className="text-icon-faint">/</span>
                <span className={asks && !run.switching ? 'min-w-0 truncate text-text' : 'min-w-0 truncate'}>{detail}</span>
              </span>
            )}
            {run.linear_issue && (
              <span className={part}>
                <span aria-hidden className="text-icon-faint">/</span>
                <RunLinearIssue run={run} />
              </span>
            )}
            {extraRepoCount(run) > 0 && (
              <span className={part}>
                <span aria-hidden className="text-icon-faint">/</span>
                <span className="min-w-0 truncate" title={run.repos!.map((repo) => repo.name).join(', ')}>{repoLabel(run.repos![0]!.name, run)}</span>
              </span>
            )}
            <span className={part}>
              <span aria-hidden className="text-icon-faint">/</span>
              <span className="min-w-0 truncate" title={[agentName, mode, run.model, run.effort].filter(Boolean).join(' / ')}>
                <span className="sr-only">{agentName} · </span>
                {mode}
              </span>
            </span>
            {!squeeze && account && (
              <span className={part}>
                <span aria-hidden className="text-icon-faint">/</span>
                <span className="min-w-0 truncate">{account}</span>
              </span>
            )}
            {run.via && (
              <span className={part}>
                <span aria-hidden className="text-icon-faint">/</span>
                <span className="min-w-0 truncate">Launched via {run.via}</span>
              </span>
            )}
          </>
        )}
      </div>
      {pinned && !(compact && payer) && (
        <span className={cn('max-w-1/2 truncate text-ui-sm text-muted', accountFolded ? 'min-w-0' : 'shrink-0')} title={account}>{shortAccount}</span>
      )}
      {/* What the session costs stays when every other part has gone. */}
      {payer && <PerUseBadge className="shrink-0" payer={compact ? payer.payer : undefined} folded={compact && accountFolded} title={payer.title} />}
      {!narrow && badges && <AccessBadges run={run} />}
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

/** Outlines the tile `arrow` points at while the pointer or the keyboard is on the control that carries it. */
const arrowHandlers = (arrow: FrameTile['arrows'][RunView], onArrow: FrameTile['onArrow']) => arrow && {
  onPointerEnter: () => onArrow(arrow.tile),
  onPointerLeave: () => onArrow(null),
  onFocus: () => onArrow(arrow.tile),
  onBlur: () => onArrow(null),
}

/**
 * The chat card's head: the switch between the views that fill the card, then the access badges. While `covering`, the
 * workbench's panels cover all of the card, so no view reads as current and a pick closes them. A view on screen in another
 * tile carries an arrow there.
 */
export function ChatHead({ run, view, views, covering, peeking, elsewhere, uncover, arrows, onArrow, onPopOut }: {
  run: RunRecord
  /** What the card shows: one of `views`, or a panel's view opened in a tile of its own, which the head names. */
  view: RunView
  views: RunView[]
  covering: boolean
  /** The card peeks over an expanded panel, with Hide chat at the head's end. */
  peeking: boolean
  elsewhere: RunView[]
  uncover: () => void
  arrows: FrameTile['arrows']
  onArrow: FrameTile['onArrow']
  /** Moves the shown view into a window of its own; absent for a view that stays with the session. */
  onPopOut?: () => void
}) {
  const Shown = runViewIcon[view]
  return (
    <div className="flex h-(--panel-head-height) shrink-0 items-center border-b border-seam px-1.5">
      {!views.includes(view) && (
        <span className="flex min-w-0 items-center gap-1.75 pr-2.5 pl-1 text-ui font-medium">
          <Shown aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
          <span className="truncate">{runViewLabel[view]}</span>
        </span>
      )}
      <TabsList look="segmented" aria-label="Main view">
        {views.map((item) => {
          const Icon = runViewIcon[item]
          const arrow = arrows[item]
          const label = runViewLabel[item]
          // A view another tile holds is shown there, so picking it leaves this tile's panels open.
          const frees = covering && !elsewhere.includes(item)
          const more = arrow?.where ?? (frees ? 'Closes the panels to show it' : undefined)
          return (
            <Tooltip key={item} side="bottom" disabled={!more} content={`${label}\n${more}`}>
              <TabsTrigger
                value={item}
                aria-label={arrow ? `${label}, ${arrow.where}` : label}
                // Radix ignores a press on the selected tab, so the click, which Enter and Space also fire, uncovers.
                {...(covering && { 'aria-selected': false, 'data-indicator-key': undefined, onClick: () => frees && uncover() })}
                {...arrowHandlers(arrow, onArrow)}
              >
                <Icon aria-hidden />
                {label}
                {arrow && <ArrowUpRight aria-hidden className="size-2.5! text-muted" />}
              </TabsTrigger>
            </Tooltip>
          )
        })}
      </TabsList>
      {/* Badges give way, truncating, before the view switch does. */}
      <div className={cn('ml-auto flex min-w-0 items-center gap-1 pl-2 empty:hidden [&>*]:min-w-0 [&>*]:shrink', peeking && 'pr-8 coarse:pr-13')}>
        <AccessBadges run={run} />
        {onPopOut && <Button variant="ghost" size="icon-sm" label={`Open ${runViewLabel[view]} in its own window`} className="shrink-0!" onClick={onPopOut}><AppWindow aria-hidden /></Button>}
      </div>
    </div>
  )
}

type FoldPart = 'crumb' | 'pile' | 'text' | 'words' | 'name' | 'count' | 'chips' | 'side' | 'pullRequest' | 'account'

/** The multiplayer controls' parts, in the order they fold. */
const controlParts: FoldPart[] = ['pile', 'words', 'name', 'count']

/**
 * The parts a desktop header row has folded to stay inside its width, of `parts` in the order they fold. A part folds while
 * the row overflows, a part in `yields` also while the state's reason, which takes the row's spare room, is under its floor,
 * and any part while a part after it is folded, so no part stays on screen over one people use more; the last folded comes
 * back once the reason holds the room it took again, over its floor for a part in `yields`. That room is
 * how much the row's content, all but the reason, narrowed as the part folded, measured once it has, for the `width` the
 * row was laid out for, its `layout`, and the multiplayer controls' words, `controls`. A part that folds or unfolds with
 * the keyboard on it, in the row or in a menu the row opened, hands `refocus` the element that left.
 */
function useRowFold(row: HTMLElement | null, width: number, layout: string, controls: string, parts: FoldPart[], yields: FoldPart[], refocus: (lost: Element) => void) {
  const [fold, setFold] = useState<Partial<Record<FoldPart, { content: number; width: number; layout: string; controls: string; room?: number }>>>({})
  const [, remeasure] = useReducer((n: number) => n + 1, 0)
  const held = useRef<Element | null>(null)
  const step = useRef((): typeof fold | undefined => undefined)
  step.current = () => {
    if (!row) return
    // A part measured for another layout or while the row was laid out anew, or a multiplayer controls' part measured for
    // other words, folds again from here if it must.
    const stale = parts.filter((part) => {
      const folded = fold[part]
      const pending = folded?.room === undefined
      return folded && (folded.layout !== layout || folded.controls !== controls && (pending || controlParts.includes(part)) || pending && folded.width !== width)
    })
    if (stale.length) return { ...fold, ...Object.fromEntries(stale.map((part) => [part, undefined])) }
    const room = row.querySelector<HTMLElement>('[data-slot=state-reason]')!.offsetWidth
    const content = row.scrollWidth - room
    // The next part folds only once the last one's room is known.
    const pending = parts.find((part) => fold[part] && fold[part].room === undefined)
    if (pending) return { ...fold, [pending]: { ...fold[pending], room: fold[pending]!.content - content } }
    const overflows = row.scrollWidth > row.clientWidth
    // A row with no layout has no room to keep.
    const short = row.clientWidth > 0 && room < reasonFloor
    const next = parts.find((part, i) => !fold[part] && (overflows || short && yields.includes(part) || parts.slice(i + 1).some((later) => fold[later])))
    if (next) return { ...fold, [next]: { content, width, layout, controls } }
    const last = parts.filter((part) => fold[part]).at(-1)
    const kept = last && yields.includes(last) ? reasonFloor : 0
    // Two pixels spare keep a part measured a pixel short from folding and unfolding in turn.
    if (!overflows && last && room - kept > fold[last]!.room! + 2) return { ...fold, [last]: undefined }
  }
  useLayoutEffect(() => {
    const lost = held.current
    held.current = null
    if (lost && !lost.isConnected && document.activeElement === document.body) refocus(lost)
    const next = step.current()
    if (next) {
      const active = document.activeElement
      held.current = active && (row!.contains(active) || active.closest('[role=menu]')) ? active : null
      // Set here, a step renders before anything else can change the row, so the next step measures this one alone.
      setFold(next)
    }
    if (!row) return
    // Observed afresh on each render, so a part that mounts or changes its words later is measured too.
    const observer = new ResizeObserver(() => step.current() && remeasure())
    for (const node of [row, ...row.children]) observer.observe(node)
    return () => observer.disconnect()
  })
  return fold
}

export function RunHeader({
  run,
  view,
  views,
  shown,
  bar,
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
  pullRequest,
  sideQuestions,
  headEndHidden,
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
  /** The workbench's panel bar and Layout menu, at the toolbar's end on a desktop. */
  bar: React.ReactNode
  agent: AgentTerminal
  nav: RunNavigation
  /** The phone's soft keyboard is up, so the header folds to one row. */
  keyboard: boolean
  detailsOpen: boolean
  onDetails: (returnTo: HTMLElement | null) => void
  onComment: (returnTo: HTMLElement | null) => void
  onCaptures: (returnTo: HTMLElement | null) => void
  onEvents: (returnTo: HTMLElement | null) => void
  /** This desktop tile carries the session's controls; its other tiles show the state and the panel bar. */
  controls: boolean
  /** Where a right-click opened the session's menu, desktop only. */
  menuAt: MenuPoint | null
  onMenuClose: () => void
  pullRequest: RunPullRequest
  /** The Side questions panel's toggle, where the session's agent answers side questions. */
  sideQuestions?: { open: boolean; unseen: boolean; onToggle: () => void }
  /** An expanded panel, or panels lying over the chat card, hide the end of its head, so its access badges show here instead. */
  headEndHidden: boolean
}) {
  const mobile = useIsMobile()
  const workspace = useStore((s) => s.workspaces[run.workspace_id])
  const navigate = useStore((s) => s.navigate)
  const setActiveWorkspace = useStore((s) => s.setActiveWorkspace)
  const [rowRef, row] = useElementSize<HTMLElement>()
  const [header, setHeader] = useState<HTMLElement | null>(null)
  const headerRef = useCallback((node: HTMLElement | null) => {
    setHeader(node)
    rowRef(node)
  }, [rowRef])
  const narrow = row.width > 0 && row.width < narrowBelow
  const compact = row.width > 0 && row.width < 800
  const squeeze = runLoginName(run) !== '' || !!run.account_login_per_use
  const accountOwner = useRunAccountOwner(run)
  const { primary, beside } = useHeaderActions(run, shown, agent, nav)
  const focused = useContext(FrameFocusContext)
  const unpublished = (
    <>
      <UnpublishedBranches run={run} controls={controls} className="border-b border-seam px-4 py-1" />
      <ParkedCheckouts run={run} controls={controls} className="border-b border-seam px-4 py-1" />
    </>
  )
  const harnessSwitch = useHarnessSwitch(run, agent, agentName)
  const modeSwitch = useModeSwitch(run, agent, agentEntry)
  const subscriptionSwitch = useSubscriptionSwitch(run, agent)
  const editor = useOpenInEditor(run)
  const childRunsItems = useChildRunsItems(run)
  const reducedMotion = useReducedMotion()
  const shared = useSharedPresence(run, agent)
  const { asker } = useTakeoverParty(agent)
  const said = usePresenceSummary(run, agent).summary
  const pullRequestShown = controls && !narrow && Boolean(pullRequest.status)
  const presence = controls && run.mode === 'acp' && shared
  // The viewer's own login gives way first, then the parent crumb, the watchers, the words, the
  // multiplayer controls' words a step at a time, the panel bar's words, the Side questions toggle, the pull request, and
  // last whose account pays when it is someone else's or billed per use. Where the row draws no account line, its part
  // frees nothing.
  const ownLogin = squeeze && !run.account_login_per_use && accountOwner === null
  const order: FoldPart[] = ['crumb', 'pile', 'text', 'words', 'name', 'count', 'chips', 'side', 'pullRequest']
  const sequence: FoldPart[] = ownLogin ? ['account', ...order] : [...order, 'account']
  const parts = sequence.filter((part) =>
    part === 'crumb' ? Boolean(workspace) : part === 'chips' ? Boolean(bar)
    : part === 'pullRequest' ? pullRequestShown : part === 'account' ? squeeze : part === 'side' ? sideQuestions !== undefined : part === 'text' || presence)
  const fold = useRowFold(
    header,
    row.width,
    `${narrow} ${compact} ${ownLogin}`,
    said,
    parts,
    // The reason keeps its floor over the viewer's own login and the crumb, a prefix of the order, and gives way to the
    // rest. A narrow row draws no reason.
    narrow ? [] : ownLogin ? ['account', 'crumb'] : ['crumb'],
    // A Side questions toggle that folds hands the keyboard to More, where it went.
    (lost) => lost.matches(`[aria-controls="${sideQuestionsID}"]`) && header!.querySelector<HTMLElement>('[aria-label=More]')?.focus(),
  )
  const pullRequestFolded = pullRequestShown && fold.pullRequest !== undefined
  const sideFolded = sideQuestions !== undefined && fold.side !== undefined
  const sideItem = sideQuestions && { id: 'side-questions', label: 'Side questions', Icon: MessagesSquare, onSelect: sideQuestions.onToggle, dot: sideQuestions.unseen ? 'new answer' : undefined }
  const level = controlParts.filter((part) => fold[part]).length
  const extra = [
    { id: 'comment', label: 'Leave a comment…', Icon: MessageSquarePlus, onSelect: onComment },
    ...(modeSwitch.item ? [modeSwitch.item] : []),
    ...(subscriptionSwitch.item ? [subscriptionSwitch.item] : []),
    ...(editor.item ? [editor.item] : []),
    ...childRunsItems,
    ...(run.mode === 'acp' && !shared && agent.localControl ? [{ id: 'release-control', label: 'Release control', Icon: Users, onSelect: agent.session.releaseControl }] : []),
    { id: 'captures', label: 'Captures…', Icon: Camera, onSelect: onCaptures },
    { id: 'events', label: 'Raw events…', Icon: ScrollText, onSelect: onEvents },
    { id: 'copy-id', label: 'Copy session ID', Icon: Copy, onSelect: () => void copyText(run.id, null) },
  ]
  const dialogs = (
    <>
      {controls && <HeaderNewConversation run={run} />}
      {harnessSwitch.dialog}
      {modeSwitch.dialog}
      {subscriptionSwitch.dialog}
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
          beside={beside}
          detailsOpen={detailsOpen}
          onDetails={onDetails}
          onWorkflow={onWorkflow}
          sideQuestions={sideItem}
          harnessSwitch={harnessSwitch.item}
          extra={extra}
          badges={<AccessBadges run={run} />}
          pullRequest={pullRequest.status}
        />
        {!keyboard && <WaitLine run={run} />}
        {!keyboard && <ReasonWarning warning={run.warning} className="border-b border-seam px-4 py-1" />}
        {!keyboard && <RunLineage run={run} />}
        {!keyboard && <Slot name="run:strip" run={run} />}
        {unpublished}
        {dialogs}
      </>
    )
  }

  const Heading = focused ? 'h1' : 'h2'
  return (
    <>
      <header
        ref={headerRef}
        data-slot="pane-header"
        className={cn('@container/views relative flex h-(--toolbar-height) shrink-0 items-center gap-1.5 pr-2 pl-2.5', fold.text && '[&_[data-fold=text]]:sr-only [&_[data-slot=state-badge]]:gap-0 [&_[data-slot=state-badge]]:px-0.75',
          fold.crumb && '[&_[data-fold=crumb]]:hidden [&_[data-fold=layout]]:sr-only', fold.chips && '[&_[data-fold=chips]]:hidden')}
      >
        {/* The tile's tab names the session; the heading is for screen readers and for the keyboard landing on the tile. */}
        <Heading tabIndex={-1} className="sr-only">{runLabel(run)}</Heading>
        {workspace && (
          <Button
            variant="ghost"
            size="sm"
            hint={workspace.name}
            data-fold="crumb"
            onClick={() => {
              setActiveWorkspace(run.workspace_id)
              navigate('board')
            }}
            className="max-w-40 min-w-0 rounded-control-sm px-1.5 font-normal text-icon-faint hover:not-aria-disabled:bg-hover-chrome hover:not-aria-disabled:text-text @max-[1000px]/views:hidden"
          >
            <WorkspaceIcon workspace={workspace} className="size-4" />
            <span className="min-w-0 truncate">{workspace.name}</span>
          </Button>
        )}
        <StateLine
          run={run}
          agentName={agentName}
          narrow={narrow}
          compact={compact}
          squeeze={squeeze}
          accountFolded={fold.account !== undefined}
          controls={controls}
          badges={headEndHidden}
          chip={controls && !narrow ? workflow : undefined}
          people={presence && <PresenceControls run={run} agent={agent} level={level} onPeople={() => nav.reveal('details-people')} />}
        />
        {/* One element whether or not this tile has the controls, so a switch that moves them to another tile keeps its focus. */}
        {/* It holds the row's end padding, which Chromium leaves out of an overflowing row's scrollWidth. */}
        <div {...(controls && { role: 'toolbar', 'aria-label': 'Session actions' })} className="flex shrink-0 items-center gap-1">
          {pullRequestShown && !pullRequestFolded && pullRequest.status}
          {controls && beside && <Button size="sm" variant="secondary" disabled={beside.disabled} onClick={beside.act}>{beside.label}</Button>}
          {controls && primary && <Button size="sm" variant={focused ? 'primary' : 'secondary'} disabled={primary.disabled} onClick={primary.act}>{primary.label}</Button>}
          {/* Held in every tile, so the press that moves the controls here does not move what it pressed out from under it. */}
          <div aria-hidden={!controls || undefined} inert={!controls} className={cn('flex items-center gap-1', !controls && 'invisible')}>
            {sideQuestions && !sideFolded && (
              <Button
                variant="ghost"
                size="icon"
                label={sideQuestions.unseen ? 'Side questions, new answer' : 'Side questions'}
                aria-expanded={sideQuestions.open}
                aria-controls={sideQuestionsID}
                className={cn(sideQuestions.open && 'bg-hover text-text')}
                onClick={sideQuestions.onToggle}
              >
                <MessagesSquare />
                {sideQuestions.unseen && <UnreadMark className="pointer-events-none absolute top-1 right-0.5 coarse:top-3 coarse:right-2" />}
              </Button>
            )}
            <RunActions
              run={run}
              compact
              leading={harnessSwitch.item}
              extra={[
                ...(narrow ? [{ id: 'workflow', label: 'Session tree', Icon: Network, onSelect: onWorkflow }] : []),
                ...(narrow || pullRequestFolded ? pullRequest.more : []),
                ...(sideItem && sideFolded ? [sideItem] : []),
                ...extra,
              ]}
              at={menuAt}
              onAtClose={onMenuClose}
            />
          </div>
        </div>
        {bar}
        {controls && agent.takeover.holderProgress !== undefined && !agent.takeover.review && (
          <ProgressBar
            role="progressbar"
            aria-label={`${asker} asks for control`}
            value={reducedMotion ? 1 : agent.takeover.holderProgress}
            max={1}
            className="absolute inset-x-0 bottom-0 h-0.5 rounded-none bg-transparent"
            fillClassName="rounded-none bg-state-failed transition-none"
          />
        )}
      </header>
      <ReasonWarning warning={run.warning} className="border-b border-seam px-4 py-1" />
      {/* Drawn in each of the session's tiles so that focus moves no pane, and read out from one. */}
      <div aria-hidden={!controls || undefined} className="contents">
        {run.mode === 'acp' && <PresenceErrors run={run} agent={agent} />}
      </div>
      <RunLineage run={run} />
      <Slot name="run:strip" run={run} />
      {unpublished}
      <div aria-hidden={!controls || undefined} className="contents">
        <ConnectionLine className="border-b border-seam px-4 py-1" />
      </div>
      {dialogs}
    </>
  )
}
