import { memo, useContext, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type * as React from 'react'
import { ScreenStep } from '@/components/assistant/screens/screen-step'
import { MessageRow as AgentMessage } from '@/components/messages/message-row'
import { MessageText } from '@/components/mentions/message-text'
import { MessageAttachments } from '@/components/messages/message-images'
import { DecisionButtons, type DecisionAnswers } from '@/components/decision-buttons'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { ChatImage, PictureMessage } from '@/components/ui/chat-image'
import { well } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { LinkedText, Markdown } from '@/components/ui/markdown'
import { RelativeTime } from '@/components/ui/relative-time'
import { RequestCard } from '@/components/ui/request-card'
import { RequestAction, RequestActions, RequestFooter, StaleReason } from '@/components/ui/request-choice'
import { ChartGantt, Info, Undo2 } from '@/components/icons'
import { AssistantRow, EventRow, LandedRow, LiveActivityRow, MessageRow, TurnAuthor, TurnOutcome } from '@/components/ui/timeline'
import { SenderLine, SenderName } from '@/components/via-mark'
import { api } from '@/lib/api'
import { clockTime, errorSentence } from '@/lib/format'
import { playEntrance, type Entrance } from '@/lib/motion'
import { memberColor, memberName, resolveMember } from '@/lib/member-name'
import { agentNotRunning } from '@/lib/needs-you'
import { allowed } from '@/lib/permissions'
import type { RoomMessage } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { inputHint } from '@/lib/run-requests'
import { RunAgentContext } from '@/routes/run/agent-context'
import { useImplicitControl, type AgentTerminal } from '@/routes/run/agent-terminal'
import { restoreDraft } from '@/routes/run/composer-state'
import type { RunNavigation } from '@/routes/run/header'
import { NoteMessage } from '@/routes/run/note-thread'
import { useLandOn } from '@/routes/run/note-landing'
import type { RunRoom } from '@/routes/run/room'
import { DeliveryCountdown, mailWakeAnswers, requestCardID } from '@/routes/run/requests'
import { hasDetail, MoreSteps, StepDetail, StepsBlockHeader, StepView } from '@/routes/run/session-steps'
import { isReportReminder } from '@/routes/run/stall-recovery'
import { SubagentGroup } from '@/routes/run/subagent-cards'
import { UnwoundRow, type RowUnwind } from '@/routes/run/unwind'
import { sameIdentity, useStore } from '@/store'
import { agentMailVia, assistantVia } from '@/store/collaboration'
import { useCapability, useSelf } from '@/store/hooks'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'
import type { RunRecord } from '@/store/runs'
import type { SessionRow } from '@/store/session-rows'
import { sessionLease } from '@/store/session-stream'
import { agentQueued } from '@/store/sessions'
import type { Step, StepsRow, WorkItem } from '@/store/session-steps'

export type FlatRow = (
  /** `author` marks the agent row that opens a turn, which names the agent. */
  | { kind: 'row'; key: string; row: SessionRow; open: boolean; author?: true | string }
  | { kind: 'step'; key: string; step: Step; live: boolean }
  | { kind: 'detail'; key: string; entry: WorkItem }
  | { kind: 'more'; key: string; hidden: number; open: boolean }
) & { unwound?: true }

/** The chat's column: 680px of text, 28px clear of each side, 14px when its card is under 560px. */
export const sessionColumn = 'mx-auto w-full max-w-[736px] px-7 @max-[560px]/chat:px-3.5'

/** Whether a block with no choice of the viewer's is open. */
export type OpenPolicy = (row: StepsRow) => boolean

const openWhileCurrent: OpenPolicy = (row) => row.current

const foldOver = 40
const foldHead = 5
const foldTail = 30

const foldAt = (row: StepsRow): number => (row.steps.length > foldOver ? row.steps.length - foldTail : 0)

/** A turn ends at a person's message, at its outcome, or at a reply that carries the outcome. */
const endsTurn = (row: SessionRow) => row.kind === 'user' || row.kind === 'finished' || (row.kind === 'assistant' && row.outcome !== undefined)

export function flattenRows(rows: SessionRow[], expanded: Record<string, boolean> | undefined, policy: OpenPolicy = openWhileCurrent, tailAt = foldAt): FlatRow[] {
  const out: FlatRow[] = []
  let turnStart = true
  let agentStart = 0
  for (const row of rows) {
    if (row.kind === 'event' && row.previousAgent) {
      for (let i = agentStart; i < out.length; i++) {
        const prior = out[i]!
        if (prior.kind === 'row' && prior.author) prior.author = row.previousAgent
      }
      agentStart = out.length
      turnStart = true
    }
    const author = turnStart && (row.kind === 'steps' || row.kind === 'assistant') ? { author: true as const } : {}
    const unwound = row.unwound && { unwound: row.unwound }
    if (author.author) turnStart = false
    if (endsTurn(row)) turnStart = true
    if (row.kind !== 'steps') {
      out.push({ kind: 'row', key: row.id, row, open: false, ...author, ...unwound })
      continue
    }
    const open = expanded?.[row.id] ?? policy(row)
    out.push({ kind: 'row', key: row.id, row, open, ...author, ...unwound })
    if (!open) continue
    const live = row.live !== undefined
    const moreKey = `${row.id}/more`
    const tail = tailAt(row)
    const fold = tail > foldHead
    const all = expanded?.[moreKey] ?? false
    row.steps.forEach((step, index) => {
      if (fold && index === foldHead) out.push({ kind: 'more', key: moreKey, hidden: tail - foldHead, open: all, ...unwound })
      if (fold && !all && index >= foldHead && index < tail) return
      const key = `${row.id}/${step.id}`
      out.push({ kind: 'step', key, step, live, ...unwound })
      if (step.kind === 'tool' && expanded?.[step.id] && hasDetail(step.entry)) out.push({ kind: 'detail', key: `${key}/detail`, entry: step.entry, ...unwound })
    })
  }
  return out
}

/** The flat key of the first step `match` finds, with its block and, when the step is folded away, the fold to open. */
export function stepTarget(rows: SessionRow[], match: (step: Step) => boolean): { key: string; expand: string[] } | undefined {
  for (const row of rows) {
    if (row.kind !== 'steps') continue
    const index = row.steps.findIndex(match)
    if (index === -1) continue
    const folded = index >= foldHead && index < foldAt(row)
    return { key: `${row.id}/${row.steps[index]!.id}`, expand: folded ? [row.id, `${row.id}/more`] : [row.id] }
  }
  return undefined
}

/**
 * The flat list with each block's default open state and fold. Defaults
 * change on their own (a block shuts when its turn ends, a growing block folds
 * more of its middle); while the reader is scrolled up, or focus is inside a
 * block, they hold, so nothing moves under them.
 */
export function useFlatRows(rows: SessionRow[], expanded: Record<string, boolean> | undefined, following: boolean, focused: string | null, policy: OpenPolicy = openWhileCurrent): FlatRow[] {
  const held = useRef(new Map<string, { open: boolean; tail: number }>())
  return useMemo(() => {
    const defaults = (row: StepsRow) => {
      const prior = held.current.get(row.id)
      const hold = !following || (focused?.startsWith(`${row.id}/`) ?? false)
      const next = prior && hold ? { open: prior.open, tail: Math.min(prior.tail, foldAt(row)) } : { open: policy(row), tail: foldAt(row) }
      held.current.set(row.id, next)
      return next
    }
    return flattenRows(rows, expanded, (row) => defaults(row).open, (row) => defaults(row).tail)
  }, [rows, expanded, following, focused, policy])
}

/** 24px between turns, 10px between the blocks of one. */
export function rowGap(flat: FlatRow): string {
  if (flat.kind !== 'row') return 'pt-0'
  if (flat.author) return 'pt-6'
  switch (flat.row.kind) {
    case 'user':
      return flat.row.via === agentMailVia ? 'pt-2.5' : 'pt-6'
    case 'note':
      return 'pt-4'
    default:
      return 'pt-2.5'
  }
}

export interface RowContext {
  runID: string
  task: string
  ownerID: string
  hasAgentTerminal: boolean
  openTerminal: () => void
  reveal: RunNavigation['reveal']
  /** How the viewer settles a message waiting for the controller. */
  steer?: { decide: (messageID: string, approve: boolean) => Promise<void> } | { takeControl: () => void }
  /** Sends a message queued behind the agent's turn into that turn, when the viewer may steer it now. */
  deliverNow?: (message: RoomMessage) => Promise<void>
  /** Withdraws the viewer's message the server holds for the agent and puts it back in the message box. */
  takeBack?: (message: RoomMessage) => Promise<void>
  /** The agent that writes the turns, named where each turn opens. */
  author?: { agent: string; name: string }
  openTrace?: () => void
  unwind?: RowUnwind
}

const leftQueued = 'The server left it queued.'

async function deliverQueued(runID: string, m: RoomMessage): Promise<void> {
  useStore.getState().setRoomActionError(m.id)
  try {
    const lease = sessionLease(useStore, runID)
    const own = m.actor_id === useStore.getState().info?.member.id
    const result = own
      ? await api.runInject(runID, m.body, m.idempotency_key!, { steer: true, lease, attachments: m.attachments })
      : await api.runRoomDecide({ message_id: m.id, decision: 'deliver', control_session_id: lease?.control_session_id ?? '', control_generation: lease?.control_generation ?? 0 })
    const queued = agentQueued(result.message)
    // With an outcome the turn ended as the steer arrived, so the turn the message waits behind may be another one.
    const since = result.message.behind_turn_since ?? (result.outcome ? undefined : m.behind_turn_since)
    useStore.getState().upsertRoomMessage(queued ? { ...result.message, behind_turn_since: since } : result.message)
    if (result.not_delivered) useStore.getState().setRoomActionError(m.id, `Not delivered now: ${result.not_delivered}`)
    // An outcome means the steer reached the agent as its turn ended; the room event then reports the delivery.
    else if (!result.outcome && queued) useStore.getState().setRoomActionError(m.id, leftQueued)
  } catch (err) {
    useStore.getState().setRoomActionError(m.id, errorSentence(err))
  }
}

async function takeBack(runID: string, m: RoomMessage, focusComposer: () => void): Promise<void> {
  const same = sameIdentity()
  useStore.getState().setRoomActionError(m.id)
  try {
    const taken = await api.runRoomTakeBack(m.id)
    if (!same()) return
    useStore.getState().upsertRoomMessage(taken)
    restoreDraft(runID, taken)
    focusComposer()
  } catch (err) {
    useStore.getState().setRoomActionError(m.id, errorSentence(err))
  }
}

export function useRowContext(run: RunRecord, agent: AgentTerminal, nav: RunNavigation, room?: RunRoom, unwind?: RowUnwind): RowContext {
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const maySteer = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const control = useImplicitControl(run, agent)
  const delivers = Boolean(room) && maySteer && control.canAct
  const takes = useCapability().hasMethod('run.room.take_back') && Boolean(room)
  const agentName = useContext(RunAgentContext)?.agentName
  const latest = useRef({ agent, nav, room })
  latest.current = { agent, nav, room }
  const steer = !room ? undefined
    : agent.localControl ? 'decide'
      : agent.takeForDecision && !agent.controlUnavailable && maySteer ? 'take-control'
        : undefined
  return useMemo(() => ({
    runID: run.id,
    task: run.task,
    ownerID: run.member_id,
    hasAgentTerminal: agent.hasAgentTerminal,
    openTerminal: () => {
      const { agent: current, nav: to } = latest.current
      to.go('terminal', { remember: false })
      if (!current.localControl && !current.controlUnavailable) current.session.takeControl()
    },
    reveal: (id) => latest.current.nav.reveal(id),
    steer: steer === 'decide' ? { decide: (id, approve) => latest.current.room!.decide(id, approve ? 'approve' : 'deny') }
      : steer === 'take-control' ? { takeControl: () => latest.current.agent.takeForDecision?.() }
        : undefined,
    deliverNow: delivers ? (m) => deliverQueued(run.id, m) : undefined,
    takeBack: takes ? (m) => takeBack(run.id, m, () => latest.current.nav.focusComposer()) : undefined,
    author: agentName ? { agent: run.harness, name: agentName } : undefined,
    openTrace: run.acp ? () => latest.current.nav.go('trace') : undefined,
    unwind,
  }), [run.id, run.task, run.member_id, run.harness, run.acp, agentName, agent.hasAgentTerminal, steer, delivers, takes, unwind])
}

function MailRow({ messageID, runID }: { messageID: string; runID: string }) {
  const m = useStore((s) => s.runMessages[messageID])
  if (!m) return null
  return <AgentMessage message={m} flush label={(id) => (id === runID ? 'This session' : undefined)} />
}

function SteerDecision({ steer, id, answers }: { steer: NonNullable<RowContext['steer']>; id: string; answers?: DecisionAnswers }) {
  return 'decide' in steer
    ? <DecisionButtons decide={(approve) => steer.decide(id, approve)} answers={answers} />
    : <><StaleReason /><RequestAction label="Take control to decide" onClick={steer.takeControl} /></>
}

/** A held mail wake is the server's notice, not a message to the agent: it reads as an event, and what it will do shows only while it waits. */
function MailWakeRow({ row, ctx }: { row: Extract<SessionRow, { kind: 'user' }>; ctx: RowContext }) {
  const refusal = useStore((s) => s.roomActionError[row.id])
  const waiting = row.deliverAfter !== undefined
  return (
    <EventRow
      tone={waiting ? 'needs-you' : 'neutral'}
      trailing={<RelativeTime at={row.at} />}
      full
      detail={waiting ? (
        <>
          {row.body}
          {ctx.steer && <div className="mt-2 flex flex-wrap items-center gap-2"><SteerDecision steer={ctx.steer} id={row.id} answers={mailWakeAnswers} /></div>}
          {refusal && <p role="alert" className="mt-2 text-state-failed">{refusal}</p>}
        </>
      ) : row.failure}
    >
      Agent mail / {waiting ? <DeliveryCountdown deliverAfter={row.deliverAfter} mail /> : row.delivery === 'Denied' ? 'Dismissed' : row.delivery}
    </EventRow>
  )
}

function HeldAction({ label, busyLabel, title, act }: { label: string; busyLabel: string; title: string; act: () => Promise<void> }) {
  const [busy, setBusy] = useState(false)
  const late = usePastDeadline(busy)
  const press = () => {
    setBusy(true)
    void act().finally(() => setBusy(false))
  }
  return (
    <RequestActions>
      <RequestAction label={busy ? (late ? stillWaiting : busyLabel) : label} title={title} disabled={busy} onClick={press} />
    </RequestActions>
  )
}

function UserRow({ row, ctx, name }: { row: Extract<SessionRow, { kind: 'user' }>; ctx: RowContext; name: (id: string) => string }) {
  const self = useStore((s) => s.info?.member.id)
  const body = row.body.startsWith(`${ctx.task}\n\n`) ? ctx.task : row.body
  const text = useRef<HTMLSpanElement>(null)
  const authorID = row.authorID ?? (row.images?.length || row.files?.length ? undefined : ctx.ownerID)
  const member = useStore((s) => (authorID ? resolveMember(s, authorID).member : undefined))
  const own = authorID === self
  const yours = own && row.via === assistantVia
  const sender = yours ? 'Your' : own && !row.via && !row.door ? undefined : `${authorID ? name(authorID) : 'User'}${row.door ? ` via ${row.door}` : ''}`
  const author = sender && <SenderLine name={sender} via={row.via} own={yours} />
  const other = authorID !== undefined && authorID !== self
  // The server cancelled it: the outline keeps the sender's colour off a failed row.
  const refused = row.delivery === 'Cancelled' && !!row.failure
  const asking = row.deliverAfter !== undefined
  const steer = asking ? ctx.steer : undefined
  const { deliverNow, takeBack } = ctx
  const held = useStore((s) => s.roomMessages[ctx.runID]?.find((m) => m.id === row.id && agentQueued(m)))
  const queued = deliverNow && held?.behind_turn_steerable && (!own || held.idempotency_key) ? held : undefined
  // The server takes back only a message it holds with a cause.
  const takable = own && takeBack && held?.cause ? held : undefined
  // An older server holds a message to a Standard session whose agent is not running without a cause to name it.
  const heldForAgent = useStore((s) => {
    const run = s.runs[ctx.runID]
    return !row.cause && run !== undefined && agentNotRunning(run) && s.roomMessages[ctx.runID]?.some((m) => m.id === row.id && agentQueued(m)) === true
  })
  const refusal = useStore((s) => s.roomActionError[row.id])
  // A repeat that sent nothing can also clear behind_turn_steerable, so its reason outlives the button.
  const shownRefusal = refusal && ((authorID && steer) || held) ? refusal : undefined
  return (
    <MessageRow
      author={author}
      border={other ? (refused ? {} : { color: memberColor(member), ...(asking && { from: row.at, until: row.deliverAfter }) }) : undefined}
      actions={((authorID && steer) || queued || takable || shownRefusal) && (
        <>
          {authorID && steer
            ? <><Avatar name={name(authorID)} member={member} size="header" /><SteerDecision steer={steer} id={row.id} /></>
            : queued
              ? <HeldAction label="Deliver now" busyLabel="Delivering…" title="Send this message into the running turn instead of after it" act={() => deliverNow!(queued)} />
              : takable && <HeldAction label="Take back" busyLabel="Taking back…" title="Withdraw this message and put it back in the message box to change it" act={() => takeBack!(takable)} />}
          {shownRefusal && <p role="alert" className="basis-full text-right text-ui-sm text-state-failed">{shownRefusal}</p>}
        </>
      )}
      attachments={row.images?.length || row.files?.length ? <MessageAttachments runID={ctx.runID} images={row.images} files={row.files} /> : undefined}
      copy={(
        <span className="flex">
          {ctx.unwind && row.seq !== undefined && row.seq > ctx.unwind.after && !row.unwound && (
            <Button variant="ghost" size="icon-sm" label="Unwind to here" onClick={() => ctx.unwind!.to(row)}><Undo2 /></Button>
          )}
          <CopyButton text={body} label="Copy the message" source={text} />
        </span>
      )}
      meta={
        <>
          {author && <span aria-hidden>/</span>}
          {row.delivery && (
            <>
              <span className={cn('shrink-0', (row.delivery === 'Not sent' || row.delivery === 'Denied' || refused) && 'text-state-failed')}>
                {row.delivery === 'Queued' && row.deliverAfter ? <DeliveryCountdown deliverAfter={row.deliverAfter} /> : row.delivery === 'Queued' && row.mentions?.length ? 'Queued for the agent' : row.delivery}
              </span>
              {row.delivery !== 'Sent' && <span aria-hidden>/</span>}
            </>
          )}
          <span className="shrink-0 whitespace-nowrap"><RelativeTime at={row.at} /></span>
        </>
      }
      status={row.behindTurnSince ? `Queued behind a turn running since ${clockTime(row.behindTurnSince)}` : heldForAgent && 'Sends when the agent runs again'}
    >
      {(body || row.failure) && (
        <>
          <span ref={text}><MessageText id={row.id} body={body} mentions={row.mentions} /></span>
          {row.failure && <span className="mt-1 block text-ui-sm text-muted">{row.failure}</span>}
        </>
      )}
    </MessageRow>
  )
}

/** Cloudfield's own prompt to the agent, not the person's: a quiet note whose text opens in a well. */
function ReminderNote({ row, runID }: { row: Extract<SessionRow, { kind: 'user' }>; runID: string }) {
  const open = useStore((s) => s.expandedRows[runID]?.[row.id] ?? false)
  return (
    <div className="flex flex-col gap-1">
      <Button
        variant="ghost"
        size="sm"
        aria-expanded={open}
        onClick={() => useStore.getState().setSessionRow(runID, row.id, !open)}
        className="-ml-2.25 max-w-[calc(100%+9px)] min-w-0 shrink self-start text-ui-sm font-normal text-icon-faint"
      >
        <Info aria-hidden />
        <span className="min-w-0 truncate">Cloudfield reminded the agent to report its state</span>
        <span className="font-medium text-muted">{open ? 'Hide' : 'Show'}</span>
      </Button>
      {open && <p className={cn(well, 'px-3 py-2 text-ui-sm break-words whitespace-pre-wrap text-muted')}>{row.body}</p>}
    </div>
  )
}

function OpenInTrace({ open }: { open: () => void }) {
  return (
    <Button variant="ghost" size="card" onClick={open}>
      <ChartGantt />
      <span className="@max-[460px]/chat:sr-only">Open in Trace</span>
    </Button>
  )
}

function AnswerRow({ row, ctx }: { row: Extract<SessionRow, { kind: 'assistant' }>; ctx: RowContext }) {
  const body = useRef<HTMLDivElement>(null)
  return (
    <AssistantRow
      streaming={row.streaming}
      outcome={row.outcome && (
        <TurnOutcome
          tone={row.outcome.tone}
          text={row.outcome.text}
          at={row.outcome.at}
          actions={<>{row.text && <CopyButton text={row.text} variant="ghost" size="card" source={body}>Copy</CopyButton>}{ctx.openTrace && <OpenInTrace open={ctx.openTrace} />}</>}
        />
      )}
      actions={!row.streaming && !row.outcome && (
        <>
          <RelativeTime at={row.at} />
          {row.text && <CopyButton text={row.text} label="Copy the reply" source={body} />}
        </>
      )}
    >
      <div ref={body} className="space-y-2.5">
        {row.pictures?.map(({ offset, uri, error }, i, pictures) => {
          const text = row.text.slice(pictures[i - 1]?.offset ?? 0, offset)
          return (
            <div key={i} className="space-y-2.5">
              {text && <Markdown text={text} />}
              {error ? <span className="text-ui-sm text-muted">Image unavailable: {error}</span> : <ChatImage src={uri} alt="Agent image" />}
            </div>
          )
        })}
        <Markdown text={row.text.slice(row.pictures?.at(-1)?.offset ?? 0)} live={row.streaming} />
      </div>
    </AssistantRow>
  )
}

/** An agent row that opens a turn carries the agent's name above it. */
function Row({ row, open, author, ctx }: { row: SessionRow; open: boolean; author?: true | string; ctx: RowContext }) {
  const body = <RowBody row={row} open={open} ctx={ctx} />
  if (!author || !ctx.author) return body
  const { agent, name } = author === true ? ctx.author : { agent: author, name: author }
  return (
    <div className="flex flex-col gap-2.5">
      <TurnAuthor agent={agent} name={name} at={row.at} />
      {body}
    </div>
  )
}

function RowBody({ row, open, ctx }: { row: SessionRow; open: boolean; ctx: RowContext }) {
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const name = (id: string) => memberName({ members, mergedInto }, id)
  switch (row.kind) {
    case 'user':
      if (row.via === agentMailVia) return <MailWakeRow row={row} ctx={ctx} />
      return !row.authorID && isReportReminder(row.body) ? <ReminderNote row={row} runID={ctx.runID} /> : <UserRow row={row} ctx={ctx} name={name} />
    case 'note':
      return (
        <NoteMessage id={row.id} authorID={row.authorID} authorName={row.authorName} via={row.via} question={row.question} at={row.at} body={row.body} mentions={row.mentions} status={row.pending ? 'Sending…' : undefined} />
      )
    case 'assistant':
      return <AnswerRow row={row} ctx={ctx} />
    case 'steps':
      return <StepsBlockHeader row={row} open={open} runID={ctx.runID} />
    case 'subagents':
      return <SubagentGroup runID={ctx.runID} rowID={row.id} ids={row.ids} />
    case 'live':
      return <LiveActivityRow tone={row.tone}>{row.label}</LiveActivityRow>
    case 'terminal-note':
      return (
        <p className="flex min-h-7 items-center gap-1 text-ui-sm text-muted">
          Live detail is in the Terminal.
          {ctx.hasAgentTerminal && <Button variant="link" size="sm" onClick={ctx.openTerminal}>Open terminal</Button>}
        </p>
      )
    case 'request': {
      const title = row.via && row.authorID ? <><SenderName via={row.via}>{name(row.authorID)}</SenderName> asked</> : row.title
      if (row.reply) {
        return (
          <EventRow trailing={<RelativeTime at={row.at} />}>
            {title}: <MessageText id={row.id} body={row.body ?? ''} mentions={row.mentions} /> / <SenderName via={row.reply.via}>{name(row.reply.authorID)}</SenderName> replied: <MessageText id={row.reply.id} body={row.reply.body} mentions={row.reply.mentions} />
          </EventRow>
        )
      }
      return (
        <RequestCard
          title={title}
          meta={<RelativeTime at={row.at} />}
          description={row.answer === 'input' ? inputHint(ctx.hasAgentTerminal) : row.body && <MessageText id={row.id} body={row.body} mentions={row.mentions} />}
          footer={(row.answer !== 'input' || ctx.hasAgentTerminal) && (
            <RequestFooter>
              <RequestActions>
                {row.answer === 'input'
                  ? <RequestAction label="Open terminal" onClick={ctx.openTerminal} />
                  : <RequestAction label="Reply" onClick={() => ctx.reveal(requestCardID.question(row.id))} />}
              </RequestActions>
            </RequestFooter>
          )}
        />
      )
    }
    case 'event':
      return <EventRow tone={row.tone} still full={row.full} detail={row.detail && <span className="whitespace-pre-wrap">{row.plain ? row.detail : <LinkedText text={row.detail} />}</span>} trailing={<RelativeTime at={row.at} />}>{row.text}</EventRow>
    case 'finished':
      return <TurnOutcome tone={row.tone} text={row.text} at={row.at} actions={ctx.openTrace && <OpenInTrace open={ctx.openTrace} />} />
    case 'agent-message':
      return <MailRow messageID={row.messageID} runID={ctx.runID} />
    case 'screen':
      return <ScreenStep screen={row.screen} />
    case 'unwound':
      return <UnwoundRow row={row} runID={ctx.runID} undo={ctx.unwind?.undo} />
  }
}

function sameFields(a: FlatRow, b: FlatRow): boolean {
  const x = a as Record<string, unknown>
  const y = b as Record<string, unknown>
  const keys = Object.keys(x)
  return keys.length === Object.keys(y).length && keys.every((key) => x[key] === y[key])
}

function Item({ item, ctx }: { item: FlatRow; ctx: RowContext }) {
  switch (item.kind) {
    case 'row':
      return <Row row={item.row} open={item.open} author={item.author} ctx={ctx} />
    case 'step':
      return <StepView step={item.step} live={item.live} runID={ctx.runID} />
    case 'detail':
      return <StepDetail entry={item.entry} runID={ctx.runID} />
    case 'more':
      return <MoreSteps id={item.key} hidden={item.hidden} open={item.open} runID={ctx.runID} />
  }
}

/** A flat item is rebuilt on every flatten; it renders again only when one of its fields changed. */
export const TimelineRow = memo(function TimelineRow({ item, ctx }: { item: FlatRow; ctx: RowContext }) {
  // A message keeps its step id when it moves between the answer and a block.
  return <PictureMessage value={item.kind === 'step' ? item.step.id : item.key}><Item item={item} ctx={ctx} /></PictureMessage>
}, (a, b) => a.ctx === b.ctx && sameFields(a.item, b.item))

const rowEnter: Entrance = { motion: { duration: '--duration-300', easing: '--ease-enter' }, rise: 6 }

/** Rows new since the last list, by key and their place in the burst, and when they were found. */
interface Arrivals {
  at: number
  keys: Map<string, number>
}

/** A row only enters soon after it arrived: one mounted later by scrolling, or after history paged in, does not. */
const arrivalWindow = 600

/**
 * The list's row box. A row that arrived since the last list plays its
 * entrance once, on the mount that shows it. `land` is set while a jump ends at it.
 */
export function EnteringRow({ arrivals, itemKey, land, className, children, ...props }: React.ComponentProps<'div'> & { arrivals: Arrivals; itemKey: string; land?: (row: HTMLElement) => void }) {
  const node = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const index = arrivals.keys.get(itemKey)
    if (index === undefined) return
    arrivals.keys.delete(itemKey)
    if (node.current && performance.now() - arrivals.at < arrivalWindow) playEntrance(node.current, { ...rowEnter, index })
  }, [])
  useLandOn(node, land)
  return <div ref={node} className={cn(focusRingInset, className)} {...props}><LandedRow value={land !== undefined}>{children}</LandedRow></div>
}

const burstCap = 8
/** The most first rows of a conversation that rise in; more is its history loading. */
const firstCap = 3

/**
 * The rows new since the last list. A person opening a block shows every
 * step it holds; a stream adds a few rows at a time, so a larger burst is a
 * first load or a replay, and a new first row is a history page: neither
 * enters with motion. `fromEmpty` says an empty list before was a
 * conversation with nothing in it yet, or one opened new, whose first rows
 * rise in.
 */
export function useArrivals(flat: FlatRow[], expanded: Record<string, boolean> | undefined, fromEmpty = false): Arrivals {
  const seen = useRef<{ flat: FlatRow[] | null; expanded: typeof expanded }>({ flat: null, expanded })
  return useMemo(() => {
    const prior = seen.current
    seen.current = { flat, expanded }
    const keys = new Map<string, number>()
    const first = fromEmpty && prior.flat?.length === 0 && flat.length <= firstCap
    if (prior.flat && (first || (prior.flat.length > 0 && prior.flat[0]!.key === flat[0]?.key))) {
      // A message moves between the answer and a block under a new key, keyed by its step id in both places; it is already on screen.
      const held = new Set(prior.flat.flatMap((item) => (item.kind === 'step' ? [item.key, item.step.id] : [item.key])))
      for (const item of flat) if (!held.has(item.key) && !(item.kind === 'step' && held.has(item.step.id))) keys.set(item.key, keys.size)
      if (expanded === prior.expanded && keys.size > burstCap) keys.clear()
    }
    return { at: performance.now(), keys }
  }, [flat])
}
