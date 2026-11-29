import { isAdminRole } from '@/lib/permissions'
import { memberName as storeMemberName } from '@/lib/member-name'
import { needsInputPrefix, plainReason } from '@/lib/reasons'
import { isSudo } from '@/lib/run-requests'
import type {
  Device,
  EdgeNotice,
  EdgePending,
  Member,
  RoomMessage,
  RoomStatusResult,
  Run,
  RunInputRequest,
  ServerEdge,
  Workspace,
} from '@/lib/types'
import { agentMailVia, heldFor, unansweredQuestions } from '@/store/collaboration'
import { isTerminal, openedAmong, type RequestOpened, type RunRecord } from '@/store/runs'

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
  /** By session, the request its attention.list item shows and when it opened. */
  requestOpened: Record<string, RequestOpened>
  /** This server dates requests (`requestTimesSent` in store/runs.ts). */
  requestTimesSent: boolean
  now: number
}

export type NeedsYouTarget = 'request' | 'run' | 'terminal' | 'changes' | 'notes'

export type NeedsYouID =
  | 'sudo'
  | 'permission'
  | 'question'
  | 'queued-message'
  | 'room-question'
  | 'disconnected'
  | 'blocked'
  | 'needs-input'
  | 'failed'

export interface PrimaryAction {
  kind: 'reply' | 'open'
  label: string
}

export const openAction: PrimaryAction = { kind: 'open', label: 'Open' }

/** How a row in Needs you is labelled: a request, or a run that needs intervention. */
export type AttentionState = 'needs-you' | 'failed' | 'disconnected'

export interface NeedsYouCondition {
  id: NeedsYouID
  state: AttentionState
  applies: (run: RunRecord, ctx: StateContext) => boolean
  waitsOn: (run: RunRecord, ctx: StateContext) => string | undefined
  reason: (run: RunRecord, ctx: StateContext) => string
  /** Absent while the server's time for what the row shows is not known. */
  since: (run: RunRecord, ctx: StateContext) => string | undefined
  target: NeedsYouTarget
  action: (run: RunRecord) => PrimaryAction
}

interface Spec {
  id: NeedsYouID
  state?: AttentionState
  holds: (run: RunRecord, ctx: StateContext) => boolean
  resolvers: (run: RunRecord, ctx: StateContext) => (string | undefined)[]
  admins?: boolean
  background?: boolean
  /** Holds for a completed run too. */
  completed?: boolean
  reason: (run: RunRecord, ctx: StateContext) => string
  /** Without it, the run's last status change. */
  since?: (run: RunRecord, ctx: StateContext) => string | undefined
  target: NeedsYouTarget
  action: (run: RunRecord) => PrimaryAction
}

const isLive = (run: Pick<Run, 'status'>) => run.status === 'running' || run.status === 'needs-attention'

function condition(spec: Spec): NeedsYouCondition {
  const holds = (run: RunRecord, ctx: StateContext) =>
    ((isLive(run) && !isPaused(run, ctx)) || (spec.completed && run.status === 'completed')) &&
    (spec.background || run.mode !== 'headless') &&
    spec.holds(run, ctx)
  return {
    id: spec.id,
    state: spec.state ?? 'needs-you',
    target: spec.target,
    action: spec.action,
    reason: spec.reason,
    since: spec.since ?? ((run) => run.stateChangedAt),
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

export const terminalAction: PrimaryAction = { kind: 'open', label: 'Open terminal' }

const answerIn = (run: RunRecord, enhancedLabel: string): PrimaryAction =>
  isEnhanced(run) ? { kind: 'open', label: enhancedLabel } : terminalAction

// `outcome_unseen` is owner-scoped on the server.
export function awaitingReview(run: Pick<Run, 'status' | 'outcome_unseen' | 'state'>): boolean {
  return run.outcome_unseen === true &&
    (run.status === 'completed' || run.status === 'failed' || run.state === 'finished' || run.state === 'failed')
}

/** A reported success the owner has not answered, or put off for later. */
export function awaitsCompletion(run: Pick<Run, 'status' | 'state' | 'review'>): boolean {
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

// A server that may predate request times ages a request from the status change, as before them. Otherwise
// the server's own time for what the row shows: its attention.list item's for the request it shows, which names
// no agent session, so a kind and id two listed requests share dates neither; else the snapshot's while its
// requests are the ones shown; else none.
function requestOpened(run: RunRecord, ctx: StateContext, requests: RunInputRequest[]): string | undefined {
  if (!ctx.requestTimesSent) return run.stateChangedAt
  return attentionOpened(run, ctx.requestOpened[run.id], requests) ?? openedAmong(run, requests)
}

/** The attention item's time when the one request it shows, by kind and id, is among `requests`. */
export function attentionOpened(run: RunRecord, opened: RequestOpened | undefined, requests: { id: string; kind: string }[]): string | undefined {
  if (!opened) return undefined
  const listed = (run.pending_inputs ?? []).filter((request) => request.id === opened.id && request.kind === opened.kind)
  return listed.length === 1 && requests.some((request) => request.id === opened.id && request.kind === opened.kind) ? opened.since : undefined
}
const sudoRequests = (run: RunRecord) => (run.pending_inputs ?? []).filter(isSudo)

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
// Mirrors acpInterruptedReason and acpStoppedReason in internal/scheduler/acp_turn.go.
const turnCutShort = (run: RunRecord) => run.reason === 'turn interrupted' || run.reason?.startsWith('turn ended: ') === true
// Mirrors waitBrokenReasonPrefix in internal/scheduler/wait.go.
const waitBrokenPrefix = 'wait broken: '
const waitBroken = (run: RunRecord) => run.reason?.startsWith(waitBrokenPrefix) === true
// The stalled rules a message answers (failure-handling.md#stalled); behind a turn with no progress it queues too, and an unknown rule may be another such.
const replyAnswers = (stalled: string) => stalled === 'owed-wake' || stalled === 'ready-not-queued'
export const replyAction: PrimaryAction = { kind: 'reply', label: 'Reply' }


// Mirrors domain.InterruptOrWait and stallReadyNotQueued: a reason that ends so names its rule even on a record read without `stalled`.
const stallSuffixes: [string, string][] = [[': interrupt the turn, or wait for it', 'message-behind-turn'], [': merge or queue it', 'ready-not-queued']]
/** The stalled rule a broken wait's reason ends with what to do for, as the server or attention.list words it. */
export const stallInReason = (reason: string) =>
  stallSuffixes.find(([suffix]) => reason.replace(/ · reply to continue$/, '').endsWith(suffix))?.[1]
const stallOf = (run: RunRecord) => run.stalled || (waitBroken(run) ? stallInReason(run.reason!) : undefined)
const withoutWaitBroken = (reason = '') => (reason.startsWith(waitBrokenPrefix) ? reason.slice(waitBrokenPrefix.length) : reason)

// Checked in order; the specific requests precede the agent's own `needs-you`.
export const needsYouConditions: NeedsYouCondition[] = [
  condition({
    id: 'sudo',
    target: 'request',
    background: true,
    admins: true,
    holds: (run) => sudoRequests(run).length > 0,
    resolvers: (run) => [run.member_id],
    reason: () => 'Permission requested',
    action: () => ({ kind: 'open', label: 'Answer' }),
    since: (run, ctx) => requestOpened(run, ctx, sudoRequests(run)),
  }),
  condition({
    id: 'permission',
    target: 'request',
    background: true,
    holds: (run) => nativeRequests(run, ['permission']).length > 0,
    resolvers: (run, ctx) => [run.member_id, controller(run, ctx)],
    reason: (run) => (isEnhanced(run) ? 'Permission requested' : 'Permission: answer in the terminal'),
    action: (run) => answerIn(run, 'Answer'),
    since: (run, ctx) => requestOpened(run, ctx, nativeRequests(run, ['permission'])),
  }),
  condition({
    id: 'question',
    target: 'request',
    holds: (run) => nativeRequests(run, questionKinds).length > 0,
    resolvers: (run, ctx) => [run.member_id, controller(run, ctx)],
    reason: (run) => (isEnhanced(run) ? 'Question from the agent' : 'Question: answer in the terminal'),
    action: (run) => answerIn(run, 'Answer'),
    since: (run, ctx) => requestOpened(run, ctx, nativeRequests(run, questionKinds)),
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
      return `${sender} sent a message, approve to deliver`
    },
    action: () => ({ kind: 'open', label: 'Review message' }),
    since: (run, ctx) => queuedMessages(run, ctx)[0]?.created_at ?? run.stateChangedAt,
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
      return `${question.actor_display_name ?? memberName(question.actor_id, ctx)} asked you: ${question.body}`
    },
    since: (run, ctx) => openRoomQuestions(run, ctx)[0]?.created_at ?? run.stateChangedAt,
  }),
  condition({
    id: 'disconnected',
    state: 'disconnected',
    target: 'terminal',
    background: true,
    holds: (run) => run.state === 'disconnected',
    resolvers: (run) => [run.member_id],
    reason: (run) => (run.reason ? plainReason(run.reason) : 'Agent disconnected'),
    action: () => terminalAction,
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
    // Any other needs-you is a request not loaded here yet, so it reads neutrally.
    holds: (run) => run.state === 'needs-you',
    resolvers: (run) => [run.member_id],
    reason: (run) => {
      if (turnCutShort(run)) return `${plainReason(run.reason!)} · reply to continue`
      const stalled = stallOf(run)
      // Only owed-wake's reason leaves out what to do.
      if (stalled) return `Stalled: ${withoutWaitBroken(run.reason)}${stalled === 'owed-wake' && run.mode !== 'headless' ? ' · reply to continue' : ''}`
      if (waitBroken(run)) return `Wait broken: ${withoutWaitBroken(run.reason)} · reply to continue`
      return asks(run) || leftAccount(run) ? plainReason(run.reason!) : 'Open the session to see its request'
    },
    // A Background run takes no input.
    action: (run) => {
      const stalled = stallOf(run)
      // A Background session takes no input.
      if (stalled) return replyAnswers(stalled) && run.mode !== 'headless' ? replyAction : openAction
      return (asks(run) || turnCutShort(run) || waitBroken(run)) && run.mode !== 'headless' ? replyAction : openAction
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

export interface DeviceNeed {
  device: Device
  reason: string
  admits: string
  waitingSince: string
}

/** Devices are not runs, so they sit beside the run table. A pending device
 * asks, and so does a registered one, admitted by signing in alone under
 * `account`, once the server is under `approved-devices`: it is refused
 * there until someone approves it. */
export function deviceNeeds(
  devices: Device[],
  viewer: Pick<StateContext, 'viewerID' | 'viewerRole'>,
  accessPolicy: ServerEdge['access_policy'] | undefined,
): DeviceNeed[] {
  const admin = isAdminRole(viewer.viewerRole)
  const waiting = (device: Device) =>
    admin
      ? device.status === 'pending' || (device.status === 'registered' && accessPolicy === 'approved-devices')
      // The server lists a non-admin's link devices (an invitation naming a member) only to that member.
      : device.status === 'pending' && (device.member_id === viewer.viewerID || (!device.member_id && Boolean(device.invitation_id && device.display_name)))
  return devices
    .filter(waiting)
    .map((device) => {
      const who = `${device.label} (${device.provider} ${device.account})`
      return {
        device,
        reason: !admin
          ? device.member_id ? `New device ${device.label} signed in as you` : `${who} is waiting on your account link`
          : device.status === 'registered'
          ? `${who} signed in as ${device.display_name} and is not approved`
          : device.display_name
            ? `${who} signed in as ${device.display_name}`
            : `${who} wants to join as ${device.role}`,
        admits: device.display_name ? `admits as: ${device.display_name} (${device.role})` : `new member, ${device.role}`,
        waitingSince: device.created_at,
      }
    })
    .sort((a, b) => a.waitingSince.localeCompare(b.waitingSince) || a.device.id.localeCompare(b.device.id))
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
