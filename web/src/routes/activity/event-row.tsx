import { memo, type ReactNode } from 'react'
import { describeEvent, Who } from '@/components/event-words'
import { Server } from '@/components/icons'
import { deliveryWord, MessageKindGlyph, Participants } from '@/components/messages/message-row'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { StatusMark } from '@/components/ui/status-dot'
import { resolveMember } from '@/lib/member-name'
import { liveStateOf, outcomeState, runLabel, stateMark, stateTone, type PresentationState } from '@/lib/status'
import type { CoordMessageAckedPayload, CoordMessagePayload, Event, RunStatusPayload } from '@/lib/types'
import type { Visit } from '@/routes/activity/visits'
import { useStore } from '@/store'
import { cn } from '@/lib/utils'
import { agentMailVia } from '@/store/collaboration'

function statusState({ to, state, reason }: Partial<RunStatusPayload>): PresentationState | undefined {
  if (!to) return undefined
  if (to === 'running' || to === 'needs-attention') return liveStateOf(to, state, reason)
  return outcomeState(to) ?? 'working'
}

function MessageEvent({ payload }: { payload: CoordMessagePayload }) {
  const stored = useStore((s) => s.runMessages[payload.message_id])
  return (
    <span className="inline-flex max-w-full min-w-0 flex-wrap items-center gap-x-1.5 align-top">
      <Participants from={payload.from_run_id} to={payload.to_run_id} />
      {stored && <span className="text-muted">/ {deliveryWord(stored)}</span>}
    </span>
  )
}

function AckEvent({ payload }: { payload: CoordMessageAckedPayload }) {
  const stored = useStore((s) => s.runMessages[payload.message_id])
  return stored ? (
    <span className="inline-flex max-w-full min-w-0 flex-wrap items-center gap-x-1.5 align-top">
      <Participants from={stored.from_run_id} to={stored.to_run_id} />
      <span className="text-muted">/ Acknowledged</span>
    </span>
  ) : (
    <span>An agent read its message</span>
  )
}

function body(event: Event): ReactNode {
  if (event.type === 'coord.message') return <MessageEvent payload={event.payload as CoordMessagePayload} />
  if (event.type === 'coord.message.acked') return <AckEvent payload={event.payload as CoordMessageAckedPayload} />
  return describeEvent(event)
}

function RunLink({ runID }: { runID: string }) {
  const run = useStore((s) => s.runs[runID])
  const navigate = useStore((s) => s.navigate)
  if (!run) return null
  return (
    <Button variant="quiet" size="sm" className="block max-w-full min-w-0 justify-self-start truncate [grid-area:meta]" title={runLabel(run)} onClick={() => navigate('run', { runId: run.id })}>
      {runLabel(run)}
    </Button>
  )
}

export const rowGrid = cn(
  "grid min-w-0 grid-cols-[1.5rem_minmax(0,1fr)_auto] items-start gap-x-3 gap-y-0.5 px-3 py-2 text-ui [grid-template-areas:'tile_text_time'_'._meta_meta']",
  "sm:grid-cols-[6rem_1.5rem_minmax(0,1fr)] sm:[grid-template-areas:'time_tile_text'_'._._meta']",
)

function Row({ time, state, who, children, runID }: { time: string; state?: PresentationState; who: ReactNode; children: ReactNode; runID?: string }) {
  return (
    <div className={cn(rowGrid, 'transition-colors hover:bg-hover motion-reduce:transition-none')}>
      <span className="pt-0.5 text-ui-sm text-muted tabular-nums [grid-area:time] max-sm:text-right">
        <RelativeTime at={time} />
      </span>
      <span className="flex size-6 items-center justify-center [grid-area:tile]">{who}</span>
      <div className="flex min-w-0 items-start gap-1.5 pt-0.5 break-words text-text select-text [grid-area:text]">
        {state && <span className="flex h-5 shrink-0 items-center"><StatusMark tone={stateTone[state]} mark={stateMark[state]} still /></span>}
        <div className="min-w-0">{children}</div>
      </div>
      {runID && <RunLink runID={runID} />}
    </div>
  )
}

function RunAgent({ runID }: { runID?: string }) {
  const harness = useStore((s) => s.runs[runID ?? '']?.harness)
  return <IconTile className="size-6 rounded-control-sm">{harness ? <AgentGlyph agent={harness} /> : <Server />}</IconTile>
}

/** The member who acted; otherwise the session's agent, or the server for an event of neither. */
function MemberAvatar({ id, runID }: { id: string; runID?: string }) {
  const member = useStore((s) => resolveMember(s, id).member)
  return member ? <Avatar name={member.display_name} color={member.color} size="header" /> : <RunAgent runID={runID} />
}

export const VisitRow = memo(function VisitRow({ visit }: { visit: Visit }) {
  const self = useStore((s) => s.info?.member.id === visit.memberID)
  return (
    <Row time={visit.time} who={<MemberAvatar id={visit.memberID} runID={visit.runID} />} runID={visit.runID}>
      <Who id={visit.memberID} /> {visit.open ? `${self ? 'are' : 'is'} viewing the session` : 'viewed the session'}
    </Row>
  )
})

/** Agent-message rows name both runs in their words and carry no session link unless shown raw. */
export function isAgentMessage(type: string): boolean {
  return type === 'coord.message' || type === 'coord.message.acked'
}

export const EventRow = memo(function EventRow({ event, raw }: { event: Event; raw: boolean }) {
  const status = event.type === 'run.status' ? statusState((event.payload ?? {}) as Partial<RunStatusPayload>) : undefined
  const message = isAgentMessage(event.type)
  const kind = message ? ((event.payload as Partial<CoordMessagePayload>)?.kind ?? 'message') : ''
  // The server writes a held mail wake as the session's owner, who did nothing.
  const mailWake = event.type === 'workspace.room_message' && (event.payload as { via?: string } | undefined)?.via === agentMailVia
  if (raw) {
    return (
      <Row time={event.time} who={null} runID={event.run_id}>
        <code className="mr-2 font-code text-ui-sm text-text">{event.type}</code>
        <code className="font-code text-ui-sm break-all text-muted">{JSON.stringify(event.payload ?? {})}</code>
      </Row>
    )
  }
  return (
    <Row
      time={event.time}
      state={status}
      who={message ? <IconTile className="size-6 rounded-control-sm"><MessageKindGlyph kind={kind} /></IconTile> : mailWake ? <RunAgent runID={event.run_id} /> : <MemberAvatar id={event.actor_id} runID={event.run_id} />}
      runID={message ? undefined : event.run_id}
    >
      {body(event)}
    </Row>
  )
})
