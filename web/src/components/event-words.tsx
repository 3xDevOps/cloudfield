import type { ReactNode } from 'react'
import { Participants } from '@/components/messages/message-row'
import { PerUseBadge } from '@/components/per-use-badge'
import { SenderName } from '@/components/via-mark'
import type { EventType } from '@/lib/events'
import { budgetStateLabel, formatBytes, money } from '@/lib/format'
import { memberName, resolveMember } from '@/lib/member-name'
import { plainReason } from '@/lib/reasons'
import { liveStateOf, stateLabel } from '@/lib/status'
import type { BudgetState, Event, NotCurrent, RoomMessageKind, RoomMessageState, RunActivity, RunStatus } from '@/lib/types'
import { modeLabel } from '@/routes/run/agent-name'
import { useStore } from '@/store'
import { agentMailVia, assistantVia } from '@/store/collaboration'
import { notCurrentLine } from '@/store/diff'

type Payload = Record<string, unknown>

function text(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

function capitalized(value: string): string {
  return value.charAt(0).toUpperCase() + value.slice(1)
}

function bounded(value: unknown, max: number): string {
  const line = text(value)
  return line.length > max ? `${line.slice(0, max)}…` : line
}

export function Who({ id, fallback = 'Someone', object = false }: { id: unknown; fallback?: string; object?: boolean }) {
  const memberID = text(id)
  const self = useStore((s) => s.info?.member.id)
  const name = useStore((s) => (resolveMember(s, memberID).member ? memberName(s, memberID) : undefined))
  if (memberID && memberID === self) return object ? 'you' : 'You'
  return name ?? fallback
}

/** A message's sender with its ViaMark; your own assistant's message is "Your" and the badge. */
function Sender({ id, via, object = false }: { id: unknown; via: unknown; object?: boolean }) {
  const self = useStore((s) => s.info?.member.id)
  const through = text(via)
  if (through === assistantVia && text(id) === self) return <SenderName via={through} own>{object ? 'your' : 'Your'}</SenderName>
  return <SenderName via={through}><Who id={id} object={object} /></SenderName>
}

function MemberRenamed({ member, actor, name }: { member: unknown; actor: unknown; name: unknown }) {
  const self = useStore((s) => s.info?.member.id)
  const whom = text(member) === text(actor) ? 'themselves' : text(member) === self ? 'you' : 'a teammate'
  return <><Who id={actor} /> renamed {whom}{text(name) && <> to <Quote>{bounded(name, 80)}</Quote></>}</>
}

function AccountOf({ id }: { id: unknown }) {
  const self = useStore((s) => s.info?.member.id)
  const name = useStore((s) => (resolveMember(s, text(id)).member ? memberName(s, text(id)) : undefined))
  return text(id) === self ? 'your account' : `${name ?? 'another member'}'s account`
}

/** The badge of a move onto a login billed per use, naming the account it charges as a session's header does. */
function PerUseOf({ id, login }: { id: unknown; login: string }) {
  const self = useStore((s) => s.info?.member.id)
  const name = useStore((s) => (resolveMember(s, text(id)).member ? memberName(s, text(id)) : undefined))
  const own = text(id) === self
  const whose = `${name ?? 'another member'}'s`
  return <PerUseBadge className="ml-1.5 align-middle" payer={own ? 'yours' : whose} title={`Billed per use to ${own ? 'your' : whose} account, ${login}`} />
}

const statusWords: Record<Exclude<RunStatus, 'running' | 'needs-attention'>, string> = {
  queued: 'Session queued',
  provisioning: 'Session starting',
  completed: 'Completed',
  merged: 'Merged',
  abandoned: 'Closed without merging',
  failed: 'Failed',
  interrupted: 'Interrupted',
}

function statusLine(p: Payload): string {
  const to = text(p.to) as RunStatus
  const reason = text(p.reason)
  if (to === 'abandoned' && reason === 'killed') return 'Stopped'
  const live = to === 'running' || to === 'needs-attention'
  const word = live ? stateLabel[liveStateOf(to, text(p.state) as RunActivity, reason)] : statusWords[to] ?? 'Session changed state'
  if (!reason || (to === 'running' && reason === 'agent resumed')) return word
  const plain = plainReason(reason)
  if (plain.startsWith(`${word}: `)) return plain
  return `${word}: ${live ? plain.charAt(0).toLowerCase() + plain.slice(1) : plain}`
}

const steerStates: Record<RoomMessageState, string> = {
  queued: 'is waiting for the member in control',
  sent: 'reached the agent',
  not_sent: 'was not sent',
  uncertain: 'may not have reached the agent',
  denied: 'was declined',
  cancelled: 'was cancelled',
}

function roomLine(p: Payload, actor: string): ReactNode {
  const who = <Sender id={p.actor_id} via={p.via} />
  switch (text(p.kind) as RoomMessageKind) {
    case 'comment':
      if (p.resolution === 'done') return <><Who id={actor} /> completed a note</>
      if (p.resolution === 'deleted') return <><Who id={actor} /> deleted a note</>
      return <>{who} added a note</>
    case 'question':
      return <>{who} asked a question</>
    case 'reply':
      return <>{who} answered a question</>
    case 'system':
      return 'Cloudfield added a note'
    case 'steer_request': {
      const state = steerStates[text(p.state) as RoomMessageState]
      if (p.via === agentMailVia) return `A line telling the agent to read its inbox ${p.state === 'denied' ? 'was dismissed' : state ?? 'was held'}`
      return state ? <>A message from <Sender id={p.actor_id} via={p.via} object /> {state}</> : <>{who} messaged the agent</>
    }
    default:
      return <>{who} posted on the session</>
  }
}

function timelineLine(p: Payload, actor: string): ReactNode {
  const who = <Who id={actor} />
  const message = text(p.message)
  switch (text(p.kind)) {
    case 'steer':
      return <><Sender id={actor} via={p.via} /> messaged the agent{message && <>: <Quote>{bounded(message, 240)}</Quote></>}</>
    case 'pause':
      return <>{who} paused the session</>
    case 'resume':
      return <>{who} resumed the session</>
    case 'kill':
      return <>{who} stopped the session</>
    case 'handoff':
      return <>{who} handed the session to <Who id={message} fallback="another member" object /></>
    case 'co-author':
      return <>{who} steered the session and is now a co-author</>
    case 'report':
      return reportLine(p)
    case 'note':
      return capitalized(message) || 'Note'
    default:
      return message ? capitalized(message) : 'Timeline entry'
  }
}

function Quote({ children }: { children: ReactNode }) {
  return <span className="text-muted">“{children}”</span>
}

function reportLine(p: Payload): ReactNode {
  const outcome = bounded(p.outcome, 64)
  const summary = bounded(p.summary, 512)
  const next = text(p.next_action)
  return (
    <span className="inline-flex max-w-full flex-wrap gap-x-2 gap-y-1">
      <span>The agent reported {outcome ? outcome.toLowerCase() : 'its outcome'}{summary && ':'}</span>
      {summary && <span>{summary}</span>}
      {next && <span className="text-muted">Next: {bounded(plainReason(next), 512)}</span>}
    </span>
  )
}

function agentLine(p: Payload): string {
  const detail = bounded(p.detail, 160)
  switch (text(p.kind)) {
    case 'tool_call':
      return text(p.verb) ? [text(p.verb), detail].filter(Boolean).join(' ') : `Used ${text(p.tool) || 'a tool'}${detail ? `: ${detail}` : ''}`
    case 'tool_result':
      return p.is_error ? 'A tool call failed' : 'A tool call finished'
    case 'subagent':
      return `Started a subagent${detail ? `: ${detail}` : ''}`
    case 'session':
      return 'The agent started'
    default:
      return detail || 'Agent activity'
  }
}

const presenceWords: Record<string, string> = {
  online: 'came online',
  offline: 'went offline',
  watching: 'opened the session',
}

const updateWords: Record<string, (version: string) => string> = {
  available: (v) => `Server update${v} is available`,
  scheduled: (v) => `Server update${v} scheduled for when no session is active`,
  applied: (v) => `Server updated${v}`,
  rolled_back: (v) => `Server update${v} rolled back`,
  applying: (v) => `Downloading the server update${v}`,
  restarting: (v) => `Server restarting${v}`,
  failed: (v) => `Server update${v} failed`,
  cancelled: (v) => `Server update${v} cancelled`,
}

const updateRule: Record<string, string> = {
  off: 'automatic updates are off',
  idle: 'automatic updates: when idle',
  available: 'automatic updates: as soon as released',
}

function updateLine(p: Payload): string {
  const version = text(p.version) ? ` to ${text(p.version)}` : ''
  const immediate = text(p.phase) === 'scheduled' && text(p.rule) === 'available'
  const words = immediate ? (v: string) => `Server update${v} scheduled for as soon as no session is starting` : updateWords[text(p.phase)]
  const rule = updateRule[text(p.rule)]
  const line = `${(words ?? ((v: string) => `Server update${v}`))(version)}${rule ? ` (${rule})` : ''}`
  return text(p.detail) ? `${line}: ${text(p.detail)}` : line
}

const captureWords: Record<string, string> = {
  finish: "Saved the session's results",
  handoff: 'Saved the session for a handoff',
  report: "Saved evidence for the agent's report",
}

const memberAccessWords: Record<string, string> = {
  granted: 'You were granted a workspace',
  revoked: 'Your access to a workspace was revoked',
  owner: 'You became a workspace owner',
}

const deviceWords: Record<string, string> = {
  pending: 'A device is waiting for approval',
  registered: 'A device signed in for the first time',
  approved: 'A device was approved',
  revoked: 'A device was revoked',
}

// An absent or empty `with` means the run's overlaps cleared.
function overlapLine(peers: unknown): string {
  if (!Array.isArray(peers) || peers.length === 0) return 'No longer edits the same files as another session'
  return `Edits the same files as ${peers.length} other ${peers.length === 1 ? 'session' : 'sessions'}`
}

function budgetLine(p: Payload): string {
  const spend = money.format(Number(p.spend_usd ?? 0))
  const cap = Number(p.limit_usd ?? 0)
  const spent = `${Number(p.unmetered_runs ?? 0) > 0 ? 'at least ' : ''}${spend} spent${cap > 0 ? ` of ${money.format(cap)}` : ''}`
  const state = budgetStateLabel[p.state as BudgetState]
  const line = `Budget ${state ? `${state}, ` : ''}${spent}`
  return text(p.reason) ? `${line}: ${text(p.reason)}` : line
}

function files(value: unknown): string {
  const count = Array.isArray(value) ? value.length : 0
  return `${count} ${count === 1 ? 'file' : 'files'}`
}

/** A sleep row whose sandbox is being built, removed by the session's end or a release, or gone; nothing for one that is up. */
function sandboxLine(p: Payload): string | undefined {
  const sandbox = (p.sandbox ?? {}) as Payload
  const step = text(sandbox.step)
  const lowered = (line: string) => line.charAt(0).toLowerCase() + line.slice(1)
  switch (text(sandbox.state)) {
    case 'ending':
      return `Closing: ${lowered(step || 'Saving work')}`
    case 'releasing':
      return `Freeing the sandbox: ${lowered(step || 'Saving work')}`
    case 'starting':
      return step && step !== 'Starting sandbox' ? `Starting sandbox: ${lowered(step)}` : 'Starting sandbox'
    case 'none':
      // Only an older server's stored event carries released_for: it removed the sandbox at its disk limit.
      if (text(sandbox.released_for) === 'disk') return `Sandbox removed at its disk limit: ${bounded(sandbox.error, 160)}`
      if (sandbox.waits_for_room) return `Sandbox waits for room: ${bounded(sandbox.error, 160)}`
      return text(sandbox.error) ? `Sandbox did not start: ${bounded(sandbox.error, 160)}` : 'Sandbox removed'
    default:
      return undefined
  }
}

/** A `run.sleep` asked for by type with no change of sleep: a new measure of the sandbox, or a launch's end, which has no measure yet. */
function rereadLine(p: Payload): string {
  const disk = (p.sandbox as Payload | undefined)?.disk as Payload | undefined
  if (!disk) return 'Sandbox up'
  const limit = Number(disk.limit_bytes ?? 0)
  return `Sandbox measured: ${formatBytes(Number(disk.bytes ?? 0), true)}${limit > 0 ? ` of its ${formatBytes(limit, true)} limit` : ''}`
}

function retentionLine(p: Payload): ReactNode {
  const deadline = text(p.container_retained_until)
  const error = text(p.cleanup_error)
  const pending = p.cleanup_pending === true
  return (
    <>
      {deadline
        ? <>Runtime grace ends <time dateTime={deadline}>{new Date(deadline).toLocaleString()}</time>{pending && ', cleanup pending'}</>
        : pending || error ? 'Runtime cleanup pending' : 'Runtime retention cleared'}
      {error && <> / {error}</>}
    </>
  )
}

const memoryWords: Record<string, string> = {
  add: 'added a team memory note',
  rewrite: 'rewrote a team memory note',
  answer: 'recorded an answer in team memory',
  supersede: 'replaced a team memory note',
  pin: 'pinned a team memory note',
  unpin: 'unpinned a team memory note',
  rm: 'removed a team memory note',
}

// An agent's write names the run's owner as the actor and carries the run.
// An answer carries the run that asked, but a member wrote it.
function memoryLine(p: Payload, event: Event): ReactNode {
  const action = text(p.action)
  const words = memoryWords[action] ?? 'changed team memory'
  return event.run_id && action !== 'answer' ? `The agent ${words}` : <><Who id={p.actor_id ?? event.actor_id} /> {words}</>
}

const tokens = new Intl.NumberFormat()

// Keyed by `EventType` so a type without words is a compile error.
const describers: Record<EventType, (p: Payload, event: Event) => ReactNode> = {
  'run.status': (p) => statusLine(p),
  'run.retention': retentionLine,
  'run.input': (p) => Array.isArray(p.pending_inputs) && p.pending_inputs.length > 0
    ? `The agent is waiting on ${p.pending_inputs.length === 1 ? 'an answer' : `${p.pending_inputs.length} answers`}`
    : 'The agent is not waiting on an answer',
  'run.deleted': () => 'Session deleted',
  'workspace.deleted': () => 'Workspace deleted',
  'workspace.access': () => 'Workspace access changed',
  'member.access': (p) => memberAccessWords[text(p.action)] ?? 'Your workspace access changed',
  'run.children': (p, e) => {
    if (p.detached) return 'Detached from its parent session'
    // The server's own event, with no actor, tells how many of the session's subsessions are open.
    if (!e.actor_id && typeof p.open_subsessions === 'number') return p.open_subsessions === 1 ? '1 open subsession' : `${p.open_subsessions} open subsessions`
    if (p.children === 'on') return <><Who id={e.actor_id} /> allowed subsessions for this session</>
    if (p.children === 'off') return <><Who id={e.actor_id} /> turned subsessions off for this session</>
    return 'Subsessions follow the owner’s setting'
  },
  'run.resume.waiting': (p) => (p.waiting ? 'Waiting to resume' : 'No longer waiting to resume'),
  'run.wait.changed': (p) => `A wait condition is now ${typeof p.state === 'string' ? p.state : 'changed'}`,
  'run.question': (p) => `A question to the owner is now ${typeof p.state === 'string' ? p.state.replaceAll('_', ' ') : 'changed'}`,
  'run.side_question': (p) => (p.state === 'answered' ? 'A side question was answered' : p.state === 'failed' ? 'A side question failed' : 'A side question was asked'),
  'run.protected': (p, e) => <><Who id={e.actor_id} /> {p.protected ? 'protected the session' : 'removed the session’s protection'}</>,
  'run.controller': (p, e) => {
    if (p.member_id) return <><Who id={p.member_id} /> took control</>
    return e.actor_id ? <><Who id={e.actor_id} /> released control</> : 'Control released'
  },
  'run.mode': (p) => modeLine(p),
  'run.account': (p) => {
    // Both logins are named once either is an added one; an empty or `default` id is the default login.
    const added = (id: unknown) => text(id) !== '' && text(id) !== 'default'
    const logins = added(p.login) || added(p.previous_login)
    const login = (id: unknown, name: unknown) => `login ${text(name) || (added(id) ? text(id) : 'default')}`
    const perUse = p.per_use === true && <PerUseOf id={p.account_member_id} login={login(p.login, p.login_name)} />
    if (logins && text(p.account_member_id) === text(p.previous_account_member_id)) {
      return <>Moved from {login(p.previous_login, p.previous_login_name)} to {login(p.login, p.login_name)}{perUse}</>
    }
    return (
      <>
        Moved from <AccountOf id={p.previous_account_member_id} />{logins && `, ${login(p.previous_login, p.previous_login_name)}`} to <AccountOf id={p.account_member_id} />{logins && `, ${login(p.login, p.login_name)}`}
        {perUse}
      </>
    )
  },
  'run.usage_limit': (p) => (text(p.message) ? `Usage limit reached: ${bounded(p.message, 160)}` : 'Usage limit reached'),
  'run.model': (p) => (text(p.model) ? <>Model set to <Quote>{bounded(p.model, 160)}</Quote></> : "Model refused, so the agent's default runs"),
  'run.effort': (p) => <>Effort set to <Quote>{bounded(p.effort, 160)}</Quote></>,
  // The event also says when an awake session has no conversation open, and when one opens again: it carries the state, not what changed.
  // agent is set for a Standard session's agent only, so a row keeps its words after the session changes mode.
  'run.sleep': (p) => sandboxLine(p) ?? (p.reread ? rereadLine(p) : p.waking ? 'Waking' : p.wake_error ? <>Wake failed: {bounded(p.wake_error, 160)}</> : p.asleep_since ? (p.asleep_in_memory ? 'Fell asleep: kept in memory with every process' : p.asleep_saved ? 'Asleep: saved to disk with every process' : 'Fell asleep: its container stopped') : p.conversation_error ? <>{p.agent === 'stopped' ? 'Agent not running' : 'Conversation not restored'}: {bounded(p.conversation_error, 160)}</> : p.agent === 'running' ? 'Agent running' : 'Awake'),
  'run.archived': (p, e) => <><Who id={e.actor_id} fallback="Cloudfield" /> {p.archived_at ? 'archived the session' : 'restored the session'}</>,
  'run.outcome_seen': (_, e) => <><Who id={e.actor_id} fallback="The owner" /> opened the finished session</>,
  'run.finish_opened': (_, e) => <><Who id={e.actor_id} fallback="A member" /> opened the finished session</>,
  'run.review': (p, e) => (
    <><Who id={e.actor_id} fallback="The owner" /> {text(p.review) === 'later' ? 'chose Review later' : text(p.review) === '' ? 'said the task is not finished yet' : 'marked the session complete'}</>
  ),
  'run.title': (p) => <>Agent set the title to <Quote>{bounded(p.title, 160)}</Quote></>,
  'run.agent': (p) => agentLine(p),
  'run.diff': (p) => (p.not_current ? notCurrentLine(p.not_current as NotCurrent) : `${files(p.files)} changed`),
  'run.cost': (p) => {
    const used = `Used ${tokens.format(Number(p.input_tokens ?? 0))} input and ${tokens.format(Number(p.output_tokens ?? 0))} output tokens`
    return p.metered && Number(p.cost_usd) > 0 ? `${used}, ${money.format(Number(p.cost_usd))}` : used
  },
  'run.overlap': (p) => overlapLine(p.with),
  'workspace.timeline': (p, e) => timelineLine(p, e.actor_id),
  'workspace.presence': (p, e) => <><Who id={e.actor_id} /> {presenceWords[text(p.state)] ?? 'changed presence'}</>,
  'workspace.budget': (p) => budgetLine(p),
  'git.branch': (p) => `Branch ${text(p.branch) || 'of the session'} moved${text(p.commit) ? ` to ${text(p.commit).slice(0, 7)}` : ''}`,
  'git.branch.renamed': (p) => <>Branch <Quote>{text(p.from)}</Quote> renamed to <Quote>{text(p.to)}</Quote></>,
  'run.pr': (p) => `Pull request${typeof p.number === 'number' ? ` #${p.number}` : ''} ${p.merged_at ? 'merged' : text(p.state).toLowerCase() || 'changed'}`,
  'sync.conflict': (p) => `Live sync paused: ${files(p.files)} changed on both sides`,
  'server.update': (p) => updateLine(p),
  'workspace.room_message': (p, e) => roomLine(p, e.actor_id),
  'workspace.evidence_packet': (p) => captureWords[text(p.trigger)] ?? 'Saved evidence for the session',
  'coord.message': (p) => (
    <span className="inline-flex max-w-full flex-wrap items-center gap-x-1.5">
      <Participants from={text(p.from_run_id)} to={text(p.to_run_id)} />
      <span className="text-muted">/ {messageKinds[text(p.kind)] ?? 'Message'}</span>
    </span>
  ),
  'coord.message.acked': () => 'An agent read its message',
  'workspace.icon.changed': (p) => (p.icon ? 'The workspace icon changed' : 'The workspace icon was removed'),
  'member.changed': (p, e) => <MemberRenamed member={p.member_id} actor={e.actor_id} name={p.display_name} />,
  'member.merged': (p) => <>Merged a member into <Who id={p.survivor_id} object /></>,
  'member.device': (p) => deviceWords[text(p.status)] ?? 'A device changed',
  'memory.change': memoryLine,
  'watch.changed': (p) => (p.notification_id ? 'A watch sent you a notice' : 'A watch changed'),
}

const messageKinds: Record<string, string> = {
  message: 'Message',
  question: 'Question',
  reply: 'Reply',
  report: 'Report',
}

function modeLine(p: Payload): string {
  if (p.mode === 'acp' && p.previous === 'acp') {
    if (p.switching) return 'Switching agents'
    return p.reason ? `Agent switch failed: ${text(p.reason)}` : 'Switched agents in Enhanced mode'
  }
  const mode = modeLabel[text(p.mode)] ?? 'another mode'
  if (p.switching) return `Switching to ${mode}`
  return p.reason ? `Stayed ${mode}: ${text(p.reason)}` : `Now ${mode}`
}

export function describeEvent(event: Event): ReactNode {
  const describe = Object.hasOwn(describers, event.type) ? describers[event.type as EventType] : undefined
  return describe ? describe((event.payload ?? {}) as Payload, event) : 'Something changed'
}
