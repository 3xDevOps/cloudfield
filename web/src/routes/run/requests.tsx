import { useState } from 'react'
import { DecisionButtons, type DecisionAnswers } from '@/components/decision-buttons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { Clamped, RequestCard, RequestTimeBar } from '@/components/ui/request-card'
import { RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { useSecondsUntil } from '@/lib/hooks'
import { attentionOpened } from '@/lib/needs-you'
import { allowed } from '@/lib/permissions'
import { memberNameOr, resolveMember } from '@/lib/member-name'
import { inputHint, inputTitle, isSudo, sudoOption } from '@/lib/run-requests'
import type { SessionRequest } from '@/lib/session-types'
import type { RoomMessage, RunInputRequest } from '@/lib/types'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import type { RunNavigation } from '@/routes/run/header'
import type { RunRoom } from '@/routes/run/room'
import { SessionRequestCard } from '@/routes/run/session-requests'
import { useStore } from '@/store'
import { agentMailVia, heldFor, unansweredQuestions } from '@/store/collaboration'
import { useSelf, useStale } from '@/store/hooks'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'
import { openedAmong, type RequestOpened, type RunRecord } from '@/store/runs'

export const requestCardID = {
  input: (id: string) => `request-input-${id}`,
  steer: (id: string) => `request-steer-${id}`,
  question: (id: string) => `request-question-${id}`,
}

const emptyMessages: RoomMessage[] = []
const emptyRequests: SessionRequest[] = []

const deliveryText = (remaining: number, mail: boolean) => mail
  ? (remaining ? `Types in ${remaining}s` : 'Waiting')
  : (remaining ? `Delivers in ${remaining}s` : 'Ready to deliver')

export function DeliveryCountdown({ deliverAfter, mail = false }: { deliverAfter?: string; mail?: boolean }) {
  return <>{deliveryText(useSecondsUntil(deliverAfter), mail)}</>
}

/** A held mail wake is typed or dismissed, not approved or denied. */
export const mailWakeAnswers: DecisionAnswers = { approve: ['Type it now', 'Typing…'], deny: ['Dismiss', 'Dismissing…'], denyVariant: 'secondary' }

export function useRunRequests(run: RunRecord) {
  const room = useStore((s) => s.roomMessages[run.id] ?? emptyMessages)
  const selfID = useStore((s) => s.info?.member.id)
  const sessionRequests = useStore((s) => (run.acp ? s.acpSessions[run.id]?.pending : undefined)) ?? emptyRequests
  const inputs = run.pending_inputs ?? []
  return {
    inputs: run.acp ? [] : inputs.filter((input) => !isSudo(input)),
    sudo: inputs.filter(isSudo),
    sessionRequests,
    steers: heldFor(room, selfID),
    questions: unansweredQuestions(room).filter((m) => m.actor_id !== run.member_id),
  }
}

function ReplyForm({ question, room }: { question: RoomMessage; room: RunRoom }) {
  const [body, setBody] = useState('')
  const [sending, setSending] = useState<object | null>(null)
  const late = usePastDeadline(sending !== null)
  const stale = useStale()
  const send = async () => {
    const text = body.trim()
    if (!text || sending || stale) return
    const mine = {}
    setSending(mine)
    const posted = await room.post({ kind: 'reply', body: text, correlationID: question.id })
    setSending((current) => (current === mine ? null : current))
    if (posted) setBody((current) => (current.trim() === text ? '' : current))
  }
  return (
    <RequestFooter>
      <Textarea
        aria-label={`Reply to ${question.actor_display_name ?? 'the question'}`}
        rows={2}
        value={body}
        placeholder="Write a reply…"
        onChange={(event) => setBody(event.target.value)}
        onKeyDown={(event) => {
          if (!event.nativeEvent.isComposing && (event.metaKey || event.ctrlKey) && event.key === 'Enter') {
            event.preventDefault()
            void send()
          }
        }}
      />
      <RequestActions>
        {late && <Button variant="ghost" onClick={() => setSending(null)}>Cancel</Button>}
        <RequestAction label={late ? stillWaiting : sending ? 'Replying…' : 'Reply'} variant="primary" disabled={!body.trim() || sending !== null} onClick={() => void send()} />
      </RequestActions>
    </RequestFooter>
  )
}

function SteerCard({ steer, name, harness, agent, room, openTerminal }: {
  steer: RoomMessage
  name: string
  harness: string
  agent: AgentTerminal
  room: RunRoom
  openTerminal: () => void
}) {
  const remaining = useSecondsUntil(steer.deliver_after)
  const total = steer.deliver_after ? Date.parse(steer.deliver_after) - Date.parse(steer.created_at) : 0
  const mail = steer.via === agentMailVia
  const refusal = useStore((s) => s.roomActionError[steer.id])
  return (
    <RequestCard
      id={requestCardID.steer(steer.id)}
      avatar={mail ? <IconTile aria-hidden><AgentGlyph agent={harness} className="size-4" /></IconTile> : <MemberAvatar id={steer.actor_id} name={name} />}
      title={mail ? 'Unread agent mail' : `${name} sent the agent a message${steer.via ? ` via ${steer.via}` : ''}`}
      meta={deliveryText(remaining, mail)}
      description={<Clamped className="max-h-[6lh]">{steer.body}</Clamped>}
      timeBar={remaining > 0 && total > 0 && <RequestTimeBar left={remaining * 1000} total={total} />}
      footer={(agent.localControl || (agent.steerable && agent.hasAgentTerminal)) && (
        <RequestFooter>
          {mail && agent.localControl && <p className="text-ui-sm text-muted">Dismiss types nothing. The agent still finds this mail the next time it reads its inbox.</p>}
          <RequestActions>
            {agent.localControl
              ? <DecisionButtons decide={(approve) => room.decide(steer.id, approve ? 'approve' : 'deny')} answers={mail ? mailWakeAnswers : undefined} />
              : <RequestAction label="Take control to decide" onClick={openTerminal} />}
          </RequestActions>
          {refusal && <p role="alert" className="text-ui-sm text-state-failed">{refusal}</p>}
        </RequestFooter>
      )}
    />
  )
}

function SudoCard({ run, request, meta }: { run: RunRecord; request: RunInputRequest; meta?: React.ReactNode }) {
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const mayAllow = allowed('sudo', self, { owner: run.member_id })
  const mayDeny = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const [error, setError] = useState<string>()
  const stale = useStale()
  const decide = async (allow: boolean) => {
    if (stale) return
    setError(undefined)
    try {
      await api.runInputRespond(run.id, request.id, allow ? sudoOption.allow : sudoOption.deny)
    } catch (err) {
      setError(message(err))
    }
  }
  return (
    <RequestCard
      id={requestCardID.input(request.id)}
      avatar={<IconTile aria-hidden><AgentGlyph agent={run.harness} className="size-4" /></IconTile>}
      title="The agent asks to run a command as root"
      meta={meta}
      description={<Clamped className="max-h-[6lh]">{request.title}</Clamped>}
      footer={(
        <RequestFooter>
          {mayAllow
            ? <RequestActions><DecisionButtons decide={decide} /></RequestActions>
            : (
                <>
                  <p className="text-ui-sm text-muted">Only the session&apos;s owner or an admin can allow it.</p>
                  {mayDeny && <RequestActions><RequestAction label="Deny" variant="danger" onClick={() => void decide(false)} /></RequestActions>}
                </>
              )}
          {error && <p role="alert" className="text-ui-sm text-state-failed">{error}</p>}
        </RequestFooter>
      )}
    />
  )
}

function MemberAvatar({ id, name }: { id: string; name: string }) {
  const member = useStore((s) => resolveMember(s, id).member)
  return <Avatar name={name} color={member?.color} size="header" />
}

/**
 * A request's age, on a server that dates requests: its attention.list item's time when the item shows it,
 * else the snapshot's when it dated this request alone. Chat's requests and the record's come on two streams,
 * so a request is matched by kind and id, and an id and kind two listed requests share date neither.
 */
export function requestAge(run: RunRecord, request: { id: string; kind: string }, opened: RequestOpened | undefined, dated: boolean): React.ReactNode {
  if (!dated) return undefined
  const listed = (run.pending_inputs ?? []).filter((input) => input.id === request.id && input.kind === request.kind)
  const at = attentionOpened(run, opened, [request]) ?? (listed.length === 1 ? openedAmong(run, listed) : undefined)
  return at ? <RelativeTime at={at} compact /> : undefined
}

export function NeedsYouCards({ run, agent, room, nav, docked }: {
  run: RunRecord
  agent: AgentTerminal
  room: RunRoom
  nav: RunNavigation
  docked: boolean
}) {
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const { inputs, sudo, sessionRequests, steers, questions } = useRunRequests(run)
  const name = (id: string, snapshot?: string) => memberNameOr({ members, mergedInto }, id, snapshot)
  const opened = useStore((s) => s.requestOpened[run.id])
  const dated = useStore((s) => s.requestTimesSent)
  const age = (request: { id: string; kind: string }) => requestAge(run, request, opened, dated)
  const openTerminal = () => {
    nav.go('terminal', { remember: false })
    if (!agent.localControl && !agent.controlUnavailable) agent.session.takeControl()
  }

  return (
    <div className="flex flex-col gap-2">
      {sudo.map((request) => <SudoCard key={request.id} run={run} request={request} meta={age(request)} />)}
      {docked && sessionRequests.length > 0 ? (
        <Button variant="link" size="sm" className="self-start" onClick={nav.focusRequest}>
          {sessionRequests.length === 1 ? '1 request' : `${sessionRequests.length} requests`}, shown below the timeline
        </Button>
      ) : sessionRequests.map((request) => (
        <SessionRequestCard key={request.id} id={requestCardID.input(request.id)} run={run} request={request} agent={agent} meta={age(request)} />
      ))}
      {inputs.map((input) => (
        <RequestCard
          key={input.id}
          id={requestCardID.input(input.id)}
          avatar={<IconTile aria-hidden><AgentGlyph agent={run.harness} className="size-4" /></IconTile>}
          title={inputTitle[input.kind]}
          meta={age(input)}
          description={inputHint(agent.hasAgentTerminal)}
          footer={agent.hasAgentTerminal && (
            <RequestFooter>
              <RequestActions><RequestAction label="Open terminal" onClick={openTerminal} /></RequestActions>
            </RequestFooter>
          )}
        />
      ))}
      {steers.map((steer) => (
        <SteerCard key={steer.id} steer={steer} name={name(steer.actor_id, steer.actor_display_name)} harness={run.harness} agent={agent} room={room} openTerminal={openTerminal} />
      ))}
      {questions.map((question) => {
        const asker = name(question.actor_id, question.actor_display_name)
        return (
          <RequestCard
            key={question.id}
            id={requestCardID.question(question.id)}
            avatar={<MemberAvatar id={question.actor_id} name={asker} />}
            title={`${asker} asked`}
            description={question.body}
            footer={<ReplyForm question={question} room={room} />}
          />
        )
      })}
    </div>
  )
}
