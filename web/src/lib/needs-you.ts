import { isAdminRole } from '@/lib/permissions'
import { memberName as storeMemberName } from '@/lib/member-name'
import { diskLimitPrefix, guestStoppedPrefix, needsInputPrefix, plainReason, sandboxNotStartedPrefix } from '@/lib/reasons'
import { isSudo } from '@/lib/run-requests'
import type {
  EdgeNotice,
  EdgePending,
  Member,
  RoomMessage,
  RoomStatusResult,
  Run,
  ServerEdge,
  Workspace,
} from '@/lib/types'
import { agentMailVia, heldFor, sentVia, unansweredQuestions } from '@/store/collaboration'
import { isTerminal, type RunRecord } from '@/store/runs'

export interface StateContext {
  viewerID: string | null
  viewerRole: Member['role'] | null
  members: Record<string, Member>
  mergedInto: Record<string, string>
  runs: Record<string, RunRecord>
  workspaces: Record<string, Workspace>
  roomMessages: Record<string, RoomMessage[]>
  roomStatus: Record<string, RoomStatusResult | undefined>
  pausedRuns: Record<string, boolean>
  /** Runs whose open session's agent has not started yet. */
  startingRuns: Record<string, true>
  /** The server's ended items, by run ID, with its words; null or absent until attention.list is read. */
  endedItems?: Record<string, string> | null
  /** The sessions with a question to the viewer, by run ID, with the server's words for the oldest; absent until attention.list is read. */
  askItems?: Record<string, AskItem> | null
  /** The server's checkout-kept items, by run ID, with its words; null or absent until attention.list is read. */
  keptItems?: Record<string, string> | null
  /** Server time minus this device's, in ms. */
  serverOffset?: number
  now: number
}

export type NeedsYouTarget = 'request' | 'run' | 'chat' | 'terminal' | 'changes' | 'notes' | 'question'

/** A session's question to the viewer as Needs you lists it: the server's words, and the question's id. */
export interface AskItem {
  reason: string
  question: string
}

export type NeedsYouID =
  | 'sudo'
  | 'permission'
  | 'question'
  | 'ask'
  | 'queued-message'
  | 'room-question'
  | 'conversation'
  | 'disconnected'
  | 'machine-gone'
  | 'blocked'
  | 'needs-input'
  | 'checkout-refused'
  | 'failed'
  | 'checkout-kept'
  | 'ended'

export interface PrimaryAction {
  kind: 'reply' | 'open'
  label: string
}

export const openAction: PrimaryAction = { kind: 'open', label: 'Open' }

/** How a row in Needs you is labelled: a request, or a run that needs intervention. */
export type AttentionState = 'needs-you' | 'failed' | 'disconnected' | 'interrupted' | 'not-running'

export interface NeedsYouCondition {
  id: NeedsYouID
  state: (run: RunRecord) => AttentionState
  applies: (run: RunRecord, ctx: StateContext) => boolean
  waitsOn: (run: RunRecord, ctx: StateContext) => string | undefined
  reason: (run: RunRecord, ctx: StateContext) => string
  since: (run: RunRecord, ctx: StateContext) => string
  /** Where the row opens; `run` is undefined until its record loads. */
  target: (run: RunRecord | undefined) => NeedsYouTarget
  action: (run: RunRecord) => PrimaryAction
}

interface Spec {
  id: NeedsYouID
  state?: AttentionState | ((run: RunRecord) => AttentionState)
  holds: (run: RunRecord, ctx: StateContext) => boolean
  resolvers: (run: RunRecord, ctx: StateContext) => (string | undefined)[]
  admins?: boolean
  background?: boolean
  /** Holds for a completed run too. */
  completed?: boolean
  /** Holds for a failed or interrupted run too. */
  ended?: boolean
  /** Holds whatever the run's status: the server decides. */
  always?: boolean
  reason: (run: RunRecord, ctx: StateContext) => string
  since?: (run: RunRecord, ctx: StateContext) => string | undefined
  target: NeedsYouTarget | ((run: RunRecord | undefined) => NeedsYouTarget)
  action: (run: RunRecord) => PrimaryAction
}

const isLive = (run: Pick<Run, 'status'>) => run.status === 'running' || run.status === 'needs-attention'
const endedStatus = (run: Pick<Run, 'status'>) => run.status === 'failed' || run.status === 'interrupted'

function condition(spec: Spec): NeedsYouCondition {
  const holds = (run: RunRecord, ctx: StateContext) =>
    (spec.always || (isLive(run) && !isPaused(run, ctx)) || (spec.completed && run.status === 'completed') || (spec.ended && endedStatus(run))) &&
    (spec.background || run.mode !== 'headless') &&
    spec.holds(run, ctx)
  return {
    id: spec.id,
    state: (run) => (typeof spec.state === 'function' ? spec.state(run) : spec.state ?? 'needs-you'),
    target: (run) => (typeof spec.target === 'function' ? spec.target(run) : spec.target),
    action: spec.action,
    reason: spec.reason,
    since: (run, ctx) => spec.since?.(run, ctx) ?? run.stateChangedAt,
    applies: (run, ctx) => {
      if (!ctx.viewerID || !holds(run, ctx)) return false
      if (spec.admins && isAdminRole(ctx.workspaces[run.workspace_id]?.role ?? ctx.viewerRole)) return true
      return spec.resolvers(run, ctx).includes(ctx.viewerID)
    },
    waitsOn: (run, ctx) =>
      holds(run, ctx) ? spec.resolvers(run, ctx).find((id) => id) : undefined,
  }
}

function isEnhanced(run: Pick<Run, 'acp'>): boolean {
  return run.acp === true
}

/** A Standard session whose terminal runs a login shell, not the agent Cloudfield started. */
export function agentNotRunning(run: Pick<Run, 'mode' | 'conversation_error'>): boolean {
  return run.mode === 'tui' && Boolean(run.conversation_error)
}

export const terminalAction: PrimaryAction = { kind: 'open', label: 'Open terminal' }

const answerIn = (run: RunRecord, enhancedLabel: string): PrimaryAction =>
  isEnhanced(run) ? { kind: 'open', label: enhancedLabel } : terminalAction

// `outcome_unseen` is owner-scoped on the server.
export function awaitingReview(run: Pick<Run, 'status' | 'outcome_unseen' | 'state'>): boolean {
  return run.outcome_unseen === true &&
    (run.status === 'completed' || run.status === 'failed' || run.state === 'finished' || run.state === 'failed')
}

/** A reported success the owner has not answered, or put off for later, with no open subsession. Mirrors domain.Run.AwaitsReview. */
export function awaitsCompletion(run: Pick<Run, 'status' | 'state' | 'review' | 'open_subsessions'>): boolean {
  return !run.open_subsessions && reportedForReview(run)
}

/** A reported success that waits for its open subsessions to end before it reads Finished: review. Mirrors domain.Run.WaitsForSubsessions. */
export function waitsForSubsessions(run: Pick<Run, 'status' | 'state' | 'review' | 'open_subsessions'>): boolean {
  return Boolean(run.open_subsessions) && reportedForReview(run)
}

function reportedForReview(run: Pick<Run, 'status' | 'state' | 'review'>): boolean {
  return (run.review === 'ready' || run.review === 'later') &&
    (run.status === 'completed' || (isLive(run) && run.state === 'finished'))
}

export function isPaused(run: RunRecord, ctx: Pick<StateContext, 'pausedRuns'>): boolean {
  return !isTerminal(run.status) && (ctx.pausedRuns[run.id] ?? run.paused) === true
}

/** A subsession's reported outcome is for its parent agent only, never a person; a detached one is a session of its own. Mirrors domain.Run.OutcomeHeld. */
export function outcomeHeld(run: Pick<Run, 'parent_run_id' | 'detached'>): boolean {
  return Boolean(run.parent_run_id) && run.detached !== true
}

// Room status loads only while the run is open; an older gateway's snapshot has no controller.
function controller(run: RunRecord, ctx: StateContext): string | undefined {
  if (run.controller_member_id !== undefined) return run.controller_member_id || undefined
  return ctx.roomStatus[run.id]?.controller?.member_id
}

export function memberName(memberID: string, ctx: Pick<StateContext, 'members' | 'mergedInto'>): string {
  return storeMemberName(ctx, memberID)
}

const nativeRequests = (run: RunRecord, kinds: string[]) =>
  (run.pending_inputs ?? []).filter((request) => !isSudo(request) && kinds.includes(request.kind))

const questionKinds = ['question', 'form', 'extension_ui']

function openRoomQuestions(run: RunRecord, ctx: StateContext): RoomMessage[] {
  return unansweredQuestions(ctx.roomMessages[run.id] ?? []).filter(
    (message) => message.actor_id !== run.member_id,
  )
}

function queuedMessages(run: RunRecord, ctx: StateContext): RoomMessage[] {
  return heldFor(ctx.roomMessages[run.id] ?? [], controller(run, ctx))
}

const blockedPrefix = 'blocked: '
// Mirrors usageLimitReason in internal/scheduler/usage_fallback.go, and
// revokedReason and loginRevokedReason in internal/scheduler/account_revoke.go.
const usageLimitPrefix = 'Usage limit reached on '
const revokedPrefixes = ['account share revoked: ', 'login share revoked: ']

const asks = (run: RunRecord) => run.reason?.startsWith(needsInputPrefix) === true
const leftAccount = (run: RunRecord) => run.reason?.startsWith(usageLimitPrefix) === true || revokedPrefixes.some((prefix) => run.reason?.startsWith(prefix))
const diskLimited = (run: RunRecord) => run.reason?.startsWith(diskLimitPrefix) === true
const guestStopped = (run: RunRecord) => run.reason?.startsWith(guestStoppedPrefix) === true
const sandboxNotStarted = (run: RunRecord) => run.reason?.startsWith(sandboxNotStartedPrefix) === true
// Mirrors acpInterruptedReason and acpStoppedReason in internal/scheduler/acp_turn.go.
const turnCutShort = (run: RunRecord) => run.reason === 'turn interrupted' || run.reason?.startsWith('turn ended: ') === true
// Mirrors waitBrokenReasonPrefix in internal/scheduler/wait.go.
const waitBrokenPrefix = 'wait broken: '
const waitBroken = (run: RunRecord) => run.reason?.startsWith(waitBrokenPrefix) === true
const behindTurn = (run: RunRecord) => run.reason !== undefined && stallInReason(run.reason) === 'message-behind-turn'
// Mirrors endedShownFor in internal/sshd/attention.go.
const endedShownForMs = 7 * 24 * 60 * 60 * 1000
// Only a parent the store holds says it ended: the server reads the parent, so a guess could list one the server does not.
const parentEnded = (run: RunRecord, ctx: StateContext) => {
  const parent = ctx.runs[run.parent_run_id!]
  return parent !== undefined && isTerminal(parent.status)
}
// Mirrors domain.InterruptOrWait, domain.LegacyInterruptOrWait and stallReadyNotQueued: these reasons end with what to do.
const stallSuffixes: [string, string][] = [['. Interrupt the turn, or wait for it.', 'message-behind-turn'], [': interrupt the turn, or wait for it', 'message-behind-turn'], [': merge or queue it', 'ready-not-queued']]

/** The stalled rule a broken wait's reason names by what to do; attention.list words it "Stalled: " or "Wait broken: ". */
export function stallInReason(reason: string): string | undefined {
  if (!/^(wait broken|Wait broken|Stalled): /.test(reason)) return undefined
  const words = reason.replace(/ · reply to continue$/, '')
  return stallSuffixes.find(([suffix]) => words.endsWith(suffix))?.[1]
}

/** Whether a message answers a stalled rule (failure-handling.md#stalled): behind a turn with no progress it queues too, and an unknown rule may be another such. */
export const replyAnswers = (stalled: string) => stalled === 'owed-wake' || stalled === 'ready-not-queued'
export const stallOf = (run: RunRecord) => run.stalled || (run.reason ? stallInReason(run.reason) : undefined)

/** The run waits in Needs you on a stalled rule a message does not answer. */
export function replyRefused(run: RunRecord): boolean {
  const stalled = run.state === 'needs-you' ? stallOf(run) : undefined
  return stalled !== undefined && !replyAnswers(stalled)
}

/** A needs-input run's action as it is without a stall. */
export function plainNeedsInputAction(run: RunRecord): PrimaryAction {
  return (asks(run) || turnCutShort(run) || waitBroken(run) || behindTurn(run) || guestStopped(run)) && run.mode !== 'headless' ? { kind: 'reply', label: 'Reply' } : openAction
}

/** The branch whose checkout the server keeps for the session, which Resume takes up and Discard deletes. */
export const keptCheckout = (run: Pick<Run, 'publish_refusals'>) => run.publish_refusals?.find((refusal) => refusal.kept)

// An unpublished branch can also keep the checkout, but it isn't a checkout-kept attention item.
const checkoutAttention = (run: RunRecord) => run.publish_refusals?.find((refusal) => refusal.outcome === 'checkout-kept' && refusal.kept)

// A request can open in a running turn, which moves no status.
const requestOpened = (run: RunRecord) => run.needs_you_since

// Checked in order; the specific requests precede the agent's own `needs-you`.
export const needsYouConditions: NeedsYouCondition[] = [
  // Mirrors the machine-gone row in internal/sshd/attention.go: nothing else the session asked for can be answered.
  condition({
    id: 'machine-gone',
    // Not failed, which the status pill would count beside Needs you.
    state: 'disconnected',
    target: 'run',
    background: true,
    always: true,
    holds: (run) => run.machine?.state === 'lost' && isLive(run),
    resolvers: (run) => [run.member_id],
    reason: (run) => `${run.machine!.name} is gone. Start again to go on from the last save.`,
    since: (run) => run.machine?.since,
    action: () => openAction,
  }),
  condition({
    id: 'sudo',
    target: 'request',
    background: true,
    admins: true,
    holds: (run) => (run.pending_inputs ?? []).some(isSudo),
    resolvers: (run) => [run.member_id],
    reason: () => 'Permission requested',
    action: () => ({ kind: 'open', label: 'Answer' }),
    since: requestOpened,
  }),
  condition({
    id: 'permission',
    target: 'request',
    background: true,
    holds: (run) => nativeRequests(run, ['permission']).length > 0,
    resolvers: (run, ctx) => [run.member_id, controller(run, ctx)],
    reason: (run) => (isEnhanced(run) ? 'Permission requested' : 'Permission: answer in the terminal'),
    action: (run) => answerIn(run, 'Answer'),
    since: requestOpened,
  }),
  condition({
    id: 'question',
    target: 'request',
    holds: (run) => nativeRequests(run, questionKinds).length > 0,
    resolvers: (run, ctx) => [run.member_id, controller(run, ctx)],
    reason: (run) => (isEnhanced(run) ? 'Question from the agent' : 'Question: answer in the terminal'),
    action: (run) => answerIn(run, 'Answer'),
    since: requestOpened,
  }),
  // Mirrors workspaceAsks in internal/sshd/attention_ask.go: questions a session asked its owner,
  // which only the server reads. Their items stand beside the session's own row; here, where a
  // session has one row, they come after its agent's own requests.
  condition({
    id: 'ask',
    target: 'question',
    background: true,
    always: true,
    holds: (run, ctx) => ctx.askItems?.[run.id] !== undefined,
    resolvers: (run, ctx) => [run.member_id, controller(run, ctx)],
    reason: (run, ctx) => ctx.askItems?.[run.id]?.reason ?? '',
    action: () => ({ kind: 'open', label: 'Answer' }),
  }),
  condition({
    id: 'queued-message',
    target: 'request',
    holds: (run, ctx) =>
      controller(run, ctx) !== undefined &&
      (queuedMessages(run, ctx).length > 0 ||
        (ctx.roomMessages[run.id] === undefined && (ctx.roomStatus[run.id]?.queued_steers ?? 0) > 0)),
    resolvers: (run, ctx) => [controller(run, ctx)],
    reason: (run, ctx) => {
      const message = queuedMessages(run, ctx)[0]
      // Mirrors domain.AgentMailReason.
      if (message?.via === agentMailVia) return 'The agent has unread mail. Cloudfield will type a line telling it to read its inbox.'
      const sender = message ? message.actor_display_name ?? memberName(message.actor_id, ctx) : 'A teammate'
      return `${sentVia(sender, message?.via)} sent a message, approve to deliver`
    },
    action: () => ({ kind: 'open', label: 'Review message' }),
    since: (run, ctx) => queuedMessages(run, ctx)[0]?.created_at,
  }),
  condition({
    id: 'room-question',
    target: 'notes',
    // The snapshot count is authoritative; room history, loaded only with
    // the room and possibly stale, names the asker.
    holds: (run, ctx) =>
      run.unanswered_questions !== 0 &&
      (ctx.roomMessages[run.id] === undefined
        ? (run.unanswered_questions ?? 0) > 0
        : openRoomQuestions(run, ctx).length > 0),
    resolvers: (run) => [run.member_id],
    action: () => ({ kind: 'open', label: 'Answer' }),
    reason: (run, ctx) => {
      const question = openRoomQuestions(run, ctx)[0]
      if (!question) return 'A teammate asked a question'
      return `${sentVia(question.actor_display_name ?? memberName(question.actor_id, ctx), question.via)} asked you: ${question.body}`
    },
    since: (run, ctx) => openRoomQuestions(run, ctx)[0]?.created_at,
  }),
  // Mirrors the conversation row in internal/sshd/attention.go.
  condition({
    id: 'conversation',
    state: (run) => (agentNotRunning(run) ? 'not-running' : 'disconnected'),
    // A Standard session's page offers Resume and Start a new conversation in its header.
    target: (run) => (run && agentNotRunning(run) ? 'run' : 'chat'),
    holds: (run) => Boolean(run.conversation_error),
    resolvers: (run) => [run.member_id],
    reason: (run) => `${agentNotRunning(run) ? 'Agent not running' : 'Conversation not restored'}: ${run.conversation_error}`,
    action: (run) => (agentNotRunning(run) ? openAction : { kind: 'open', label: 'Open chat' }),
  }),
  condition({
    id: 'disconnected',
    state: 'disconnected',
    target: (run) => (run && isEnhanced(run) ? 'chat' : 'terminal'),
    background: true,
    // One on a machine out of reach goes on by itself, so it asks nothing.
    holds: (run) => run.state === 'disconnected' && run.machine?.state !== 'unreachable',
    resolvers: (run) => [run.member_id],
    reason: (run) => (run.reason ? plainReason(run.reason) : 'Agent disconnected'),
    action: (run) => answerIn(run, 'Open chat'),
  }),
  condition({
    id: 'blocked',
    target: 'terminal',
    background: true,
    holds: (run) => run.state === 'needs-you' && run.reason?.startsWith(blockedPrefix) === true,
    resolvers: (run) => [run.member_id],
    reason: (run) => `Blocked: ${run.reason?.slice(blockedPrefix.length)}`,
    action: () => terminalAction,
  }),
  condition({
    id: 'needs-input',
    target: 'run',
    background: true,
    // Any other needs-you is a request not loaded here yet, so it reads neutrally. With questions on, a
    // needs-input report is a question for whoever answers it: the member in control, else the owner.
    holds: (run) => run.state === 'needs-you',
    resolvers: (run, ctx) => [asks(run) && ctx.workspaces[run.workspace_id]?.questions === true ? controller(run, ctx) ?? run.member_id : run.member_id],
    reason: (run) => {
      if (turnCutShort(run)) return `${plainReason(run.reason!)} · reply to continue`
      const stalled = stallOf(run)
      // Only owed-wake's reason leaves out what to do, and a Background session takes no reply.
      if (stalled) return `Stalled: ${(run.reason ?? '').replace(/^(wait broken|Stalled): /, '')}${stalled === 'owed-wake' && run.mode !== 'headless' ? ' · reply to continue' : ''}`
      if (waitBroken(run)) return `Wait broken: ${run.reason!.slice(waitBrokenPrefix.length)} · reply to continue`
      return asks(run) || leftAccount(run) || diskLimited(run) || guestStopped(run) || sandboxNotStarted(run) ? plainReason(run.reason!) : 'Open the session to see its request'
    },
    // A Background run takes no input.
    action: (run) => {
      const stalled = stallOf(run)
      if (!stalled) return plainNeedsInputAction(run)
      return replyAnswers(stalled) && run.mode !== 'headless' ? { kind: 'reply', label: 'Reply' } : openAction
    },
  }),
  condition({
    id: 'failed',
    state: 'failed',
    target: 'changes',
    background: true,
    holds: (run) => run.state === 'failed' && run.outcome_unseen === true && !outcomeHeld(run),
    resolvers: (run) => [run.member_id],
    action: () => ({ kind: 'open', label: 'Review' }),
    reason: (run) =>
      run.reason && run.reason !== 'agent reported failure'
        ? plainReason(run.reason)
        : 'Agent reported failure; review the result. Session remains open for follow-up.',
  }),
  // Mirrors the checkout-refused row in internal/sshd/attention.go and push.RefusedReason: after the
  // failed row, and not while a success awaits review, which the server lists as ready.
  condition({
    id: 'checkout-refused',
    target: 'changes',
    background: true,
    holds: (run) => run.checkout_refused !== undefined && !(run.review === 'ready' && run.state === 'finished' && !run.open_subsessions && !outcomeHeld(run)),
    resolvers: (run) => [run.member_id],
    reason: (run) => {
      const refused = run.checkout_refused!
      return `Diff not current: ${refused.error}${refused.reported ? ` Reported by the session: ${refused.reported}` : ''}`
    },
    since: (run) => run.checkout_refused?.since,
    action: () => openAction,
  }),
  // Mirrors keptItems in internal/sshd/attention_checkout.go: it stands in for the session's ended or finished row.
  condition({
    id: 'checkout-kept',
    target: 'run',
    background: true,
    always: true,
    // An item lists an ended parent for its subsessions' checkouts, which no record of its own says.
    holds: (run, ctx) =>
      isTerminal(run.status) &&
      !run.archived_at &&
      (ctx.keptItems?.[run.id] !== undefined ||
        (checkoutAttention(run) !== undefined && (!outcomeHeld(run) || (!ctx.keptItems && parentEnded(run, ctx))))),
    resolvers: (run) => [run.member_id],
    reason: (run, ctx) => {
      const item = ctx.keptItems?.[run.id]
      if (item !== undefined) return item
      const kept = checkoutAttention(run)!
      return `Checkout kept for branch ${kept.branch}${kept.error ? `: ${kept.error}` : ''}`
    },
    since: (run) => run.stateChangedAt,
    action: () => openAction,
  }),
  // Mirrors endedItem in internal/sshd/attention.go, which alone can tell
  // unmerged work on the branch apart.
  condition({
    id: 'ended',
    state: (run) => (run.status === 'failed' ? 'failed' : 'interrupted'),
    target: 'run',
    background: true,
    ended: true,
    // A server item decides; without one the rule stands in, on the server's clock. An open or an
    // archive this dashboard has heard of is newer than the list.
    holds: (run, ctx) =>
      endedStatus(run) &&
      run.finish_unopened === true &&
      !run.archived_at &&
      (ctx.endedItems?.[run.id] !== undefined ||
        (!(run.status === 'failed' && run.outcome_unseen === true) &&
          ctx.now + (ctx.serverOffset ?? 0) - Date.parse(run.stateChangedAt) <= endedShownForMs &&
          (!outcomeHeld(run) || (!ctx.endedItems && parentEnded(run, ctx))))),
    resolvers: (run) => [run.member_id],
    reason: (run, ctx) =>
      ctx.endedItems?.[run.id] ??
      `${run.status === 'failed' ? `Ended: ${(run.reason && plainReason(run.reason)) || 'failed'}` : 'Ended by a server restart'} before it finished · open it to see where it stopped`,
    since: (run) => run.stateChangedAt,
    action: () => openAction,
  }),
]

export function needsYou(run: RunRecord, ctx: StateContext): NeedsYouCondition | undefined {
  return needsYouConditions.find((entry) => entry.applies(run, ctx))
}

export function waitingOn(run: RunRecord, ctx: StateContext): string | undefined {
  if (!ctx.viewerID) return undefined
  for (const entry of needsYouConditions) {
    const member = entry.waitsOn(run, ctx)
    if (member !== undefined) return member
  }
  return undefined
}

export interface EdgeNeed {
  /** The address the server is enrolled at. */
  edgeURL: string
  /** What the edge signed about edgeURL, if anything. */
  notice?: EdgeNotice
  /** What it signed about the address a restart applies, when that one is leaving too; this need is then about it. */
  pending?: EdgePending
  state: 'retiring' | 'retired'
  reason: string
  /** What notice says of edgeURL, for the members' row. */
  noticeReason?: string
  /** Run on the server's host, then restart; no command when the replacement is not a bare https origin. */
  move?: string
  /** The same for pending's replacement. */
  moveOn?: string
  restart: string
}

const dnsLabel = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/
const octet = '(?:25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])'
const ipv4 = new RegExp(`^${octet}(?:\\.${octet}){3}$`)
const trailingIPv4 = new RegExp(`^(.*:)${octet}(?:\\.${octet}){3}$`)

function dnsName(host: string): boolean {
  return host.length <= 253 && host.split('.').every((l) => dnsLabel.test(l))
}

/** Lowercase IPv6 without a zone: eight groups, or fewer around one `::`; the last two may be an IPv4 address. */
function ipv6(host: string): boolean {
  const v4 = trailingIPv4.exec(host)
  const halves = (v4 ? `${v4[1]}0:0` : host).split('::')
  if (halves.length > 2) return false
  const groups = halves.flatMap((h) => (h === '' ? [] : h.split(':')))
  return groups.every((g) => /^[0-9a-f]{1,4}$/.test(g)) && (halves.length === 2 ? groups.length <= 7 : groups.length === 8)
}

/** `value` is `https://` with a lowercase DNS name, an IPv4 address or a bracketed IPv6 address, and an optional port from 1 to 65535 without a leading zero, as the server writes an origin: nothing a shell or a reader could take for more. */
export function bareOrigin(value: string): boolean {
  const match = /^https:\/\/(\[([^\]]*)\]|[^:/[\]]+)(?::([1-9][0-9]{0,4}))?$/.exec(value)
  if (!match || (match[3] !== undefined && Number(match[3]) > 65535)) return false
  return match[2] !== undefined ? ipv6(match[2]) : ipv4.test(match[1]) || dnsName(match[1])
}

/** Brackets are shell glob characters, so an IPv6 address is quoted. */
function moveCommand(origin: string): string {
  return `sudo cloudfield-server edge move ${origin.includes('[') ? `'${origin}'` : origin}`
}

function leaving(state: 'retiring' | 'retired', date?: string): string {
  return state === 'retired' ? 'is retired' : date ? `is retiring on ${date}` : 'is retiring'
}

/** What the server's pinned edge key signed about the address the server is enrolled at, or about the one a restart applies. */
export function edgeNotice(edge: ServerEdge | null): EdgeNeed | undefined {
  const notice = edge?.notice
  const pending = edge?.pending
  if (!edge?.edge_url || (!notice && !pending)) return undefined
  const noticeReason = notice && `${edge.edge_url} ${leaving(notice.state, notice.date)}`
  const pendingReason = pending && (pending.edge_url
    ? `${pending.edge_url}, which edge-url names for the next restart, ${leaving(pending.state, pending.date)}`
    : `The address edge-url names for the next restart ${leaving(pending.state, pending.date)}`)
  return {
    edgeURL: edge.edge_url,
    ...(notice && { notice, noticeReason }),
    ...(pending && { pending }),
    state: pending?.state ?? notice!.state,
    reason: pendingReason ?? noticeReason!,
    ...(notice && bareOrigin(notice.replacement) && { move: moveCommand(notice.replacement) }),
    ...(pending?.replacement && bareOrigin(pending.replacement) && { moveOn: moveCommand(pending.replacement) }),
    restart: 'sudo systemctl restart aether-server',
  }
}
