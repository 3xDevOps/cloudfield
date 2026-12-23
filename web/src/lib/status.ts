import type { Mark, Tone } from '@/components/ui/status-dot'
import {
  agentNotRunning,
  awaitsCompletion,
  isPaused,
  memberName,
  needsYou,
  outcomeHeld,
  sessionContext,
  terminalInUse,
  waitingOn,
  waitsForSubsessions,
  type NeedsYouCondition,
  type StateContext,
} from '@/lib/needs-you'
import { clockTime, compactAge, timeAgo } from '@/lib/format'
import { heldLine, heldTimes, heldWait, type HeldWait } from '@/lib/held-wait'
import { agentNotRunningPrefix, plainReason, possibleStallPrefix } from '@/lib/reasons'
import type { BackgroundTask } from '@/lib/session-types'
import type { RunActivity, RunParks, RunStatus, RunStatusCause, RunWait } from '@/lib/types'
import { isTerminal, type RunRecord } from '@/store/runs'

/**
 * A live run's state; one without a state is shown by its status. `ended` is the wire's `waiting`, a
 * turn that ended with no report; `waiting` is a run waiting on a member other than the viewer.
 * `not-running` is a Standard session whose terminal runs a login shell, not the agent Cloudfield started.
 */
type LiveState = Exclude<RunActivity, 'idle' | 'finished'> | 'ended' | 'ready' | 'running' | 'not-running'

type Outcome = 'completed' | 'merged' | 'closed' | 'interrupted'

/**
 * A live run's state, a finished run's outcome, or Paused. `stalled` is the wire's `waiting` parked by a
 * stall whose reason names the turn's phase: the turn may still be in flight, so it did not end.
 */
/** `reported` is a subsession's success, which is for its parent agent only (outcomeHeld). `closing`: the session's end is saving its work and removing its sandbox. */
export type PresentationState = LiveState | Outcome | 'paused' | 'stalled' | 'reported' | 'closing' | 'terminal'

export type RunGroup = 'needs-you' | 'working' | 'review' | 'finished'

/** The run's `cause` from the server, `agent-start` while the open session's agent has not started, or `sandbox-start` while its sandbox starts. */
export type StateCause = RunStatusCause | 'agent-start' | 'sandbox-start'

export interface RunPresentation {
  state: PresentationState
  reason: string
  /** What happens next, or what the viewer can do; absent when nothing is to say. */
  next?: string
  needsYou?: NeedsYouCondition
  /** What chose the state; absent once the run is not live. */
  cause?: StateCause
  wait?: ShownWait
}

/** What Aether verified about the wait the server's state shows, absent under any other state, and the condition the session holds. */
export interface ShownWait extends Partial<RunWait> {
  held?: HeldWait
}

export function backgroundReason(tasks: BackgroundTask[]): string {
  const held = tasks.filter((task) => task.holds).length
  return held === 0 ? 'Working in background' : `Working in background: ${held} ${held === 1 ? 'task' : 'tasks'}`
}

// Mirrors domain.RunActivity.ShowsSummary.
const summaryStates = new Set<string | undefined>(['waiting-agents', 'waiting-ci', 'waiting-tools', 'answered'])

/** The run's reason is its agent's reported summary, never a reason the server wrote. */
export const showsSummary = (run: Pick<RunRecord, 'state'>) => summaryStates.has(run.state)

/** A parked Enhanced run whose stall named the turn's phase: it may yet make progress. */
export function possiblyStalled(run: Pick<RunRecord, 'status' | 'state' | 'reason'>): boolean {
  return run.status === 'needs-attention' && !showsSummary(run) && run.reason?.startsWith(possibleStallPrefix) === true
}

const liveActivities = new Set<string>(['working', 'waiting-agents', 'waiting-ci', 'waiting-tools', 'answered', 'needs-you', 'failed', 'disconnected'])

/**
 * A live run's state from its wire status, activity and reason. A reported success reads Finished: review.
 * A parked run with no known state, or the `idle` older servers wrote, ended its turn without a
 * report; a running one this dashboard cannot read is shown as Running.
 */
export function liveStateOf(status: 'running' | 'needs-attention', state: string | undefined, reason?: string): LiveState {
  if (reason?.startsWith(agentNotRunningPrefix)) return 'not-running'
  if (state === 'finished') return 'ready'
  if (state === 'idle' || state === 'waiting' || (state === 'needs-you' && reason === 'turn interrupted')) return 'ended'
  if (state && liveActivities.has(state)) return state as LiveState
  return status === 'needs-attention' ? 'ended' : 'running'
}

/**
 * A reported success a member answered Not yet: the session reads idle until the agent reports success again.
 * The wire omits an empty review; its change time tells Not yet from an older server that sends neither.
 */
export function notFinishedYet(run: Pick<RunRecord, 'status' | 'state' | 'review' | 'review_changed_at'>): boolean {
  return !isTerminal(run.status) && run.state === 'finished' && !run.review && Boolean(run.review_changed_at)
}

const stateReasons: Record<LiveState, string> = {
  working: 'Agent working',
  'waiting-agents': 'Waiting for its agents to report',
  'waiting-ci': 'Waiting for CI',
  'waiting-tools': 'Waiting for a background process',
  ended: 'Turn ended without a report',
  waiting: 'Waiting',
  answered: 'Answered',
  'needs-you': 'The agent needs you',
  ready: 'Agent reported success',
  failed: 'Agent reported failure',
  disconnected: 'Agent disconnected',
  running: 'Running',
  'not-running': 'Agent not running',
}

const resumes = 'It resumes on its next message.'

/** What happens next. Only a state that asks something of the viewer says what to do. */
const stateNext: Partial<Record<PresentationState, string>> = {
  'waiting-agents': 'Mail from its agents can wake it.',
  'waiting-ci': resumes,
  'waiting-tools': resumes,
  ready: 'Mark it complete, or send a message to keep going.',
  stalled: "It returns to Working with the agent's next update.",
  'not-running': 'A message waits until the agent starts again.',
}

/** The words for a reported success that waits for its open subsessions. */
export function subsessionsWaited(open: number): string {
  return open === 1 ? 'Waiting for 1 subsession' : `Waiting for ${open} subsessions`
}

/**
 * Where a session's own page shows its state: `header` for a surface beside the header's checkout callout, `status`
 * for the header's and Details' own words, which leave the step the agent runs to the thread.
 */
export type StateSurface = 'header' | 'status'

function liveState(run: RunRecord, ctx: StateContext, surface?: StateSurface): Omit<RunPresentation, 'needsYou'> {
  if (run.status === 'queued') return { state: 'working', reason: 'Queued' }
  if (run.status === 'provisioning') return { state: 'working', reason: 'Starting' }
  // The first step, "Starting sandbox", only repeats the state's name.
  if (run.sandbox?.state === 'starting') return { state: 'working', reason: run.sandbox.step && run.sandbox.step !== 'Starting sandbox' ? run.sandbox.step : 'Starting', next: 'A message you send now is delivered once it is up.', cause: 'sandbox-start' }
  if (run.sandbox?.state === 'none' && run.sandbox.error) return { state: 'not-running', reason: `Sandbox did not start: ${run.sandbox.error}`, next: 'Resume the session to try again.' }
  if (run.status === 'running' && ctx.startingRuns[run.id]) return { state: 'working', reason: 'Starting', next: 'A message you send now is delivered when the agent is ready.', cause: 'agent-start' }
  const state = liveStateOf(run.status as 'running' | 'needs-attention', run.state, run.reason)
  if (state === 'not-running') return { state, reason: plainReason(run.reason!), next: stateNext[state] }
  const waiter = waitingOn(run, ctx)
  if (waiter !== undefined) {
    return { state: state === 'needs-you' || state === 'ended' ? 'waiting' : state, reason: `Waiting for ${memberName(waiter, ctx)}` }
  }
  if (state === 'needs-you' && ctx.ignoredItems?.[run.id]?.length) return { state: 'waiting', reason: 'Waiting: ignored on this device' }
  if (state === 'working' && run.toolActivity && surface !== 'status') {
    return { state, reason: `${run.toolActivity.verb} ${run.toolActivity.target}`.trimEnd() }
  }
  if (notFinishedYet(run)) return { state: 'answered', reason: 'Not finished yet' }
  const reason = run.reason && run.reason !== 'agent resumed' ? plainReason(run.reason) : stateReasons[state]
  if (possiblyStalled(run)) return { state: 'stalled', reason, next: stateNext.stalled }
  if (state === 'failed') return { state, reason: `${reason}. Session remains open for follow-up.` }
  // Only Claude Code reports held background tasks, and it starts a turn when one ends.
  if (run.reason?.startsWith('working in background: ')) return { state, reason, next: 'Claude Code resumes it when a background task ends.' }
  return { state, reason, next: stateNext[state] }
}

const outcomes: Partial<Record<RunStatus, PresentationState>> = {
  completed: 'completed',
  merged: 'merged',
  abandoned: 'closed',
  failed: 'failed',
  interrupted: 'interrupted',
}

/** A finished run's outcome; undefined while the run is live. */
export function outcomeState(status: RunStatus): PresentationState | undefined {
  return outcomes[status]
}

export function finishedReason(run: RunRecord): string {
  switch (run.status) {
    case 'merged':
      return 'Merged'
    case 'abandoned':
      return 'Closed without merging'
    case 'completed':
      return run.review === 'accepted' ? 'Marked complete' : 'Finished'
    case 'interrupted':
      return run.reason ? `Interrupted: ${plainReason(run.reason)}` : 'Interrupted'
    default:
      return run.reason ? `Failed: ${plainReason(run.reason)}` : 'Failed'
  }
}

export function presentRun(run: RunRecord, ctx: StateContext, surface?: StateSurface): RunPresentation {
  if (surface) ctx = sessionContext(run, ctx)
  const shown = presentation(run, ctx, surface)
  // The cause and the wait explain the server's state only: none where the dashboard shows another.
  // A request the viewer answers still shows the wait; one that waits on someone else names them instead.
  const served = !isTerminal(run.status) &&
    (shown.state === liveStateOf(run.status as 'running' | 'needs-attention', run.state, run.reason) || shown.state === 'stalled')
  const own = served && waitingOn(run, ctx) === undefined
  const wait = run.wait && (own || (served && shown.needsYou !== undefined)) ? run.wait : undefined
  const held = heldBeside(run, shown.state, wait, ctx)
  return { ...(own && run.cause && { cause: run.cause }), ...shown, ...((wait || held) && { wait: { ...wait, ...(held && { held }) } }) }
}

const wokenBy = new Set(['resolved', 'expired', 'error'])
const maxSessionName = 40

/** The wait a session's line names: none while its agent works, nor where the server's words name a broken wait or a wake on its way. */
function heldBeside(run: RunRecord, state: PresentationState, wait: RunWait | undefined, ctx: StateContext): HeldWait | undefined {
  if (isTerminal(run.status) || state === 'working' || state === 'running' || state === 'closing') return undefined
  if (wait?.kind === 'system_fault' || (wait && run.wait_conditions?.some((w) => wokenBy.has(w.state) && !w.delivered_at))) return undefined
  const session = (id: string) => {
    const label = ctx.runs[id] && runLabel(ctx.runs[id])
    return label ? `"${label.length > maxSessionName ? `${label.slice(0, maxSessionName).trimEnd()}…` : label}"` : `session ${id}`
  }
  const held = heldWait(run, session, isPaused(run, ctx), ctx.now)
  // A read can be late without failing; the server's words then say what is not known.
  return wait?.kind === 'source_unknown' && held?.unreadSince === undefined ? undefined : held
}

/** Where an ended session's work is once its sandbox is gone; nothing while the server keeps work its branch lacks. */
export function closedWork(run: Pick<RunRecord, 'status' | 'sandbox' | 'branch' | 'last_commit' | 'publish_refusals'>): string | undefined {
  if (!isTerminal(run.status) || run.sandbox?.state !== 'none' || !run.last_commit || run.publish_refusals?.length) return undefined
  return `Work is on ${run.branch} at ${run.last_commit.slice(0, 8)}.`
}

function presentation(run: RunRecord, ctx: StateContext, surface?: StateSurface): RunPresentation {
  // Nothing the session asks of anyone applies once its end has started.
  if (run.sandbox?.state === 'ending') return { state: 'closing', reason: run.sandbox.step || 'Saving work' }
  const condition = needsYou(run, ctx)
  if (condition) {
    const state = condition.state(run)
    return { state, reason: condition.reason(run, ctx), next: stateNext[state], needsYou: condition }
  }
  if (terminalInUse(run, ctx)) return { state: 'terminal', reason: 'Terminal in use', next: 'Cloudfield does not track programs you start here.' }
  if (waitsForSubsessions(run) && !isPaused(run, ctx)) {
    return { state: 'waiting-agents', reason: subsessionsWaited(run.open_subsessions!), next: 'It reported success with subsessions still open.' }
  }
  if (awaitsCompletion(run) && !isPaused(run, ctx)) {
    if (outcomeHeld(run)) return { state: 'reported', reason: stateLabel.reported }
    const reason = run.reason && !isTerminal(run.status) ? plainReason(run.reason) : stateReasons.ready
    return { state: 'ready', reason, next: stateNext.ready }
  }
  if (isTerminal(run.status)) {
    const next = closedWork(run)
    return { state: outcomeState(run.status)!, reason: finishedReason(run), ...(next && { next }) }
  }
  if (isPaused(run, ctx)) return { state: 'paused', reason: run.resume_waiting ? 'Paused, waiting for a free session' : 'Paused' }
  return liveState(run, ctx, surface)
}

/** The reason worth printing beside the state's label, without the words that restate it. */
export function stateDetail({ state, reason }: Pick<RunPresentation, 'state' | 'reason'>): string | undefined {
  const label = stateLabel[state]
  if (reason === label || reason === stateReasons[state as LiveState]) return undefined
  return reason.startsWith(`${label}: `) ? reason.slice(label.length + 2) : reason
}

/** A broken wait that needs the viewer already names what broke in its reason, so it adds only the error. */
export function waitLine(wait: ShownWait | undefined, state: PresentationState, now = Date.now()): string | undefined {
  if (!wait?.detail || wait.kind === 'unverified') return undefined
  const error = wait.error ? `: ${wait.error}` : ''
  if (wait.kind === 'system_fault') return state === 'needs-you' ? wait.error || undefined : `Wait fault: ${wait.detail}${error}`
  if (wait.held) return heldLine(wait.held, now)
  const at = wait.verified_at
  if (wait.kind === 'source_unknown') return `Waiting on ${wait.detail}${at ? ` since ${clockTime(at, now)}` : ''}${error}`
  const age = at && compactAge(at, now)
  return `Waiting on ${wait.detail}${age ? ` / checked ${age === 'now' ? 'just now' : `${age} ago`}` : ''}${error}`
}

/** What a session holds beside a state the server says nothing of a wait for: "Still" unless that state is itself a wait. */
function stillLine({ wait, state }: Pick<RunPresentation, 'wait' | 'state'>, now: number): string | undefined {
  return wait?.held && !wait.kind ? heldLine(wait.held, now, !state.startsWith('waiting-')) : undefined
}

const staleWait = /^No update for ([^\s:]+)(?:: (.*))?$/s

/**
 * A state's words: what the run waits on when the reason names it ("Waiting for 2 subsessions",
 * "Waiting for Ada") and no checked wait says more, else the state's label, and the detail after
 * it. Given `since`, a CI wait's detail starts with how long it has run, for a surface that prints
 * no age of its own, unless it went stale. `still` is what it waits on beside the state it reported.
 */
export function stateWords(
  shown: Pick<RunPresentation, 'state' | 'reason' | 'cause' | 'wait'>,
  since?: string,
  now = Date.now(),
): { label: string; detail?: string; still?: string } {
  let reason = stateDetail(shown)
  const line = stillLine(shown, now)
  const still = line && { still: line }
  const waited = waitLine(shown.wait, shown.state, now)
  if (!waited && (shown.state === 'waiting-agents' || shown.state === 'waiting') && reason?.startsWith('Waiting for ')) return { label: reason, ...still }
  const stale = shown.cause === 'wait-expired' ? staleWait.exec(shown.reason) : null
  if (stale) {
    const [, span, summary] = stale
    reason = `Reported waiting${summary ? ` on ${summary}` : ''}, no update for ${span}`
  }
  if (waited) reason = shown.state === 'needs-you' ? `${reason ?? shown.reason} / ${waited}` : waited
  const label = stateName(shown)
  // A stale wait's reason already says how long nothing happened.
  const ran = since && shown.state === 'waiting-ci' && !stale ? compactAge(since, now) : undefined
  return { label, detail: [ran, reason !== label && reason].filter(Boolean).join(' / ') || undefined, ...still }
}

export function stateName({ state, cause }: Pick<RunPresentation, 'state' | 'cause'>): string {
  if (cause === 'agent-start' || cause === 'sandbox-start') return 'Starting'
  return state === 'ended' && cause === 'wait-expired' ? 'Stale wait' : stateLabel[state]
}

/**
 * A session header's state name: an open session with no sandbox, or whose sandbox is being freed, says so, and an
 * Enhanced session's sandbox is fine when only the conversation is missing. `parks`: what the session's own member read
 * of its parked checkouts, so a release that waits on an unfinished park is named as its banner names it.
 */
export function headerStateName(run: Pick<RunRecord, 'mode' | 'status' | 'state' | 'review' | 'open_subsessions' | 'conversation_error' | 'sandbox'>, shown: Pick<RunPresentation, 'state' | 'cause'>, parks?: RunParks): string {
  if (!isTerminal(run.status) && run.sandbox?.state === 'releasing') return parks?.incomplete ? 'Checkout not parked yet' : 'Freeing the sandbox'
  if (!isTerminal(run.status) && run.sandbox?.state === 'none') {
    if (run.sandbox.error) return 'Sandbox did not start'
    return run.sandbox.released_at ? `No sandbox since ${clockTime(run.sandbox.released_at)}` : 'No sandbox'
  }
  if (shown.state === 'waiting-agents' && waitsForSubsessions(run)) return subsessionsWaited(run.open_subsessions!)
  return run.conversation_error && !agentNotRunning(run) && shown.state === 'disconnected' ? 'Conversation not restored' : stateName(shown)
}

export function toneOf({ state, wait }: Pick<RunPresentation, 'state' | 'wait'>): Tone {
  if (state !== 'needs-you' && wait?.kind === 'source_unknown') return 'wait-unknown'
  if (state !== 'needs-you' && wait?.kind === 'system_fault') return 'wait-fault'
  return stateTone[state]
}

// Mirrors events.RunStatusCause in internal/events/event.go.
const causeWords: Record<string, string> = {
  turn: 'a turn is running',
  report: 'the agent reported it',
  'turn-end': 'the turn ended',
  stall: 'the stall check found no progress',
  'wait-expired': 'its reported wait went stale',
  'wait-fault': 'a condition it waits on resolved or broke, and the agent was not woken',
  workers: 'its subsessions are live',
  'tasks-held': 'it holds background tasks',
  human: 'a request waits on a person',
  disconnect: 'the agent exited',
  'agent-start': 'the session opened before its agent started',
  'sandbox-start': 'its sandbox is starting',
}

/**
 * The tooltip every surface gives a run's state: the state, since when, the reason the server
 * gave, what Aether verified about a wait with the exact time of its last read, what happens
 * next, and what chose the state.
 */
export function stateTitle(shown: Pick<RunPresentation, 'state' | 'reason' | 'next' | 'cause' | 'wait'>, since: string, now = Date.now()): string {
  const { label, detail, still } = stateWords(shown, undefined, now)
  const ago = timeAgo(since, now)
  const head = ago ? `${label} since ${ago}` : label
  const said = detail ? `: ${detail.replace(/\.$/, '')}.` : '.'
  const { wait } = shown
  const read = wait?.held ? heldTimes(wait.held) : wait?.verified_at && wait.kind !== 'unverified' ? `Last read ${new Date(wait.verified_at).toLocaleString()}.` : undefined
  const summary = waitLine(wait, shown.state, now) && shown.state !== 'needs-you' ? stateDetail(shown) : undefined
  const reported = summary ? `The agent reported: ${summary.replace(/\.$/, '')}.` : undefined
  const unverified = wait?.kind === 'unverified' ? wait.detail ? 'Every condition it waited on has ended.' : 'Not verified: the wait names no condition Cloudfield can check.' : undefined
  const why = shown.cause ? `Why: ${causeWords[shown.cause] ?? shown.cause}.` : undefined
  return [`${head}${said}`, still && `${still}.`, read, reported, unverified, shown.next, why].filter(Boolean).join(' ')
}

/** A row lists in Needs you when a condition applies to the viewer, whatever its label. */
export function groupOf({ state, needsYou }: Pick<RunPresentation, 'state' | 'needsYou'>): RunGroup {
  if (needsYou) return 'needs-you'
  if (state === 'ready') return 'review'
  return finishedStates.has(state) ? 'finished' : 'working'
}

const finishedStates = new Set<PresentationState>(['completed', 'reported', 'merged', 'closed', 'interrupted', 'failed', 'closing'])

/** A run that ended without its work done, which counts and sorts as failed. */
export function endedBadly(state: PresentationState): boolean {
  return state === 'failed' || state === 'interrupted'
}

const fallbackLabelLength = 120

/**
 * Holds a label to the fallback's length, cut at a word when one is near. One already cut there, as
 * the server's provisional title is (internal/scheduler/runmeta_title.go), is returned as it is.
 */
export function clipLabel(line: string): string {
  const chars = Array.from(line)
  if (chars.length <= fallbackLabelLength || (chars.length === fallbackLabelLength + 1 && line.endsWith('…'))) return line
  const cut = chars.slice(0, fallbackLabelLength).join('')
  const space = cut.search(/\s\S*$/)
  return `${(space > fallbackLabelLength / 2 ? cut.slice(0, space) : cut).trimEnd()}…`
}

/** A child run's purpose is the label its parent chose for it. */
export function runLabel(run: { task: string; title?: string; child_purpose?: string }): string {
  const title = run.child_purpose?.trim() || run.title?.trim()
  if (title) return title
  const line = run.task.split('\n').find((l) => l.trim())?.trim() ?? ''
  return line ? clipLabel(line) : 'Untitled session'
}

export const stateLabel: Record<PresentationState, string> = {
  working: 'Working',
  'waiting-agents': 'Waiting for agents',
  'waiting-ci': 'Waiting for CI',
  'waiting-tools': 'Waiting for process',
  ended: 'Turn ended',
  waiting: 'Waiting',
  answered: 'Answered',
  'needs-you': 'Needs you',
  ready: 'Finished: review',
  failed: 'Failed',
  disconnected: 'Disconnected',
  completed: 'Completed',
  reported: 'Finished: reported to its parent',
  merged: 'Merged',
  closed: 'Closed',
  interrupted: 'Interrupted',
  paused: 'Paused',
  running: 'Running',
  stalled: 'Possibly stalled',
  'not-running': 'Agent not running',
  terminal: 'Terminal in use',
  closing: 'Closing',
}

/** Each state's colour. */
export const stateTone: Record<PresentationState, Tone> = {
  working: 'working',
  'waiting-agents': 'waiting',
  'waiting-ci': 'waiting',
  'waiting-tools': 'waiting',
  ended: 'ended',
  waiting: 'ended',
  answered: 'ended',
  'needs-you': 'needs-you',
  ready: 'review',
  failed: 'failed',
  disconnected: 'disconnected',
  completed: 'done',
  reported: 'held',
  merged: 'done',
  closed: 'closed',
  interrupted: 'interrupted',
  paused: 'paused',
  running: 'neutral',
  stalled: 'waiting',
  'not-running': 'disconnected',
  terminal: 'neutral',
  closing: 'closed',
}

/** Each state's mark; states that share a meaning share one, and their words tell them apart. */
export const stateMark: Record<PresentationState, Mark> = {
  working: 'slide',
  'waiting-agents': 'wait',
  'waiting-ci': 'wait',
  'waiting-tools': 'wait',
  ended: 'reply',
  waiting: 'wait',
  answered: 'reply',
  'needs-you': 'ask',
  ready: 'finish',
  failed: 'cross',
  disconnected: 'sleep',
  completed: 'check',
  reported: 'check',
  merged: 'merge',
  closed: 'finish',
  interrupted: 'cross',
  paused: 'pause',
  running: 'slide',
  stalled: 'stall',
  'not-running': 'sleep',
  terminal: 'slide',
  closing: 'finish',
}

/** The mark of the word `stateName` gives: Starting and Stale wait have their own. */
export function markOf({ state, cause }: Pick<RunPresentation, 'state' | 'cause'>): Mark {
  if (cause === 'agent-start' || cause === 'sandbox-start') return 'start'
  return state === 'ended' && cause === 'wait-expired' ? 'stall' : stateMark[state]
}

export const groupLabel: Record<RunGroup, string> = {
  'needs-you': 'Needs you',
  working: 'Working',
  review: 'Finished: review',
  finished: 'Finished',
}
