import { useShallow } from 'zustand/react/shallow'
import { ControlLight } from '@/components/control-light'
import { Eye, Shield, Users } from '@/components/icons'
import { ProtectedMark } from '@/components/protected-mark'
import { connectionLabel } from '@/components/shell/connection'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { FadeStrip } from '@/components/ui/fade-strip'
import { clockTime } from '@/lib/format'
import { memberName, resolveMember } from '@/lib/member-name'
import { allowed } from '@/lib/permissions'
import type { RoomController } from '@/lib/types'
import { cn } from '@/lib/utils'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { ControlButton } from '@/routes/terminal/control-button'
import { takeoverDenied } from '@/routes/terminal/use-takeover'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

function heldElsewhere(controller: Pick<RoomController, 'member_id' | 'control_session_id'> | undefined, selfID: string | null, agent: AgentTerminal): boolean {
  return !agent.localControl && controller?.member_id === selfID && controller.control_session_id !== agent.controlSessionID
}

const otherTab = 'Your other tab'

/** The other side of this tab's takeover, as a sentence starts it: who asks this tab for control, or the controller this tab asks. */
export function useTakeoverParty(agent: AgentTerminal): { asker?: string; asked?: string } {
  const self = useSelf()
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const name = (id: string | undefined) => !id ? undefined : id === self.id ? otherTab : memberName({ members, mergedInto }, id)
  const { asker, interaction } = agent.takeover
  return { asker: name(asker), asked: interaction.phase && !asker ? name(agent.leaseHolder) : undefined }
}

/** `asked` inside a sentence. */
export const askedInline = (asked: string) => asked === otherTab ? 'your other tab' : asked

/** The words a tight row keeps; `count` stays once the rest go. */
type ShortWords = { before?: string; name: string; after?: string; count?: string }

/** Who controls: `text` alone, `summary` as every surface says it, `title` in full, `short` for a tight header row; `yours` when this tab holds the lease, live or last known. */
export function usePresenceSummary(run: RunRecord, agent: AgentTerminal, maySteer = true) {
  const self = useSelf()
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const status = useStore((s) => s.roomStatus[run.id])
  const statusControl = useStore((s) => s.roomStatusControl[run.id])
  const statusError = useStore((s) => s.roomStatusError[run.id])
  const stream = useStore((s) => s.acpSessions[run.id]?.stream)
  const { asker, asked } = useTakeoverParty(agent)
  const { phase, seconds } = agent.takeover.interaction
  const words = (text: string, short: ShortWords, { stale = false, unknown = false, yours = false, since }: { stale?: boolean; unknown?: boolean; yours?: boolean; since?: string } = {}) => ({
    text,
    short,
    stale,
    unknown,
    yours,
    summary: stale ? `${text} (last known)` : text,
    title: `${text}${since ? ` since ${since}` : ''}${stale ? ' (last known)' : ''}`,
  })
  if (agent.localControl) return asker ? words(`${asker} asks for control`, { name: asker, after: ' asks' }, { yours: true }) : words('You control', { name: 'You' }, { yours: true })
  // Only a gateway older than run.controller_member_id leaves the holder to presence.
  if (!status && run.controller_member_id === undefined) {
    return statusError ? words('Control unknown', { name: 'Unknown' }, { unknown: true }) : words('Checking control…', { name: 'Checking…' }, { unknown: true })
  }
  if (asked) {
    if (phase === 'holding') return words(`Asking ${askedInline(asked)} for control`, { before: 'Asking ', name: askedInline(asked) })
    return seconds > 0 ? words(`${asked} has ${seconds}s to answer`, { name: asked, count: `has ${seconds}s` })
      : words('Waiting for the server’s decision…', { name: 'Waiting…' })
  }
  const listed = agent.leaseHolder === status?.controller?.member_id ? status?.controller : undefined
  const holder = listed ?? (agent.leaseHolder ? { member_id: agent.leaseHolder } : undefined)
  const elsewhere = heldElsewhere(holder, self.id, agent)
  const [name, verb] = !holder ? ['Nobody', 'controls']
    : holder.member_id !== self.id ? [memberName({ members, mergedInto }, holder.member_id), 'controls']
      : elsewhere ? [otherTab, 'controls'] : ['You', 'control']
  const connection = run.acp ? stream : agent.session.state.connection
  const stale = connection !== 'live' || Boolean(status) && statusControl !== agent.roomControl || Boolean(statusError)
  // Beside the connection word or View only, a bare name would read as the one reconnecting or the one who is view only.
  const short = connection === 'live' && maySteer ? { name } : { name, after: ` ${verb}` }
  return words(`${name} ${verb}`, short, { stale, yours: holder?.member_id === self.id && !elsewhere, since: elsewhere && listed ? clockTime(listed.acquired_at) : undefined })
}

/** When the multiplayer controls show: someone else watches, another member or tab holds control or asks for it, this member is not the owner, the stream dropped, or control or presence failed. */
export function useSharedPresence(run: RunRecord, agent: AgentTerminal): boolean {
  const self = useSelf()
  const status = useStore((s) => s.roomStatus[run.id])
  const presenceError = useStore((s) => s.roomStatusError[run.id])
  const sessionError = useStore((s) => {
    const session = s.acpSessions[run.id]
    return Boolean(session?.controlError || session?.takeoverError || session?.streamError)
  })
  const dropped = useStore((s) => ['reconnecting', 'offline'].includes(s.acpSessions[run.id]?.stream ?? ''))
  if (presenceError || sessionError || agent.takeover.interaction.phase || agent.steerable && dropped) return true
  // Only the owner takes free control implicitly; anyone else needs the button, to take or to release.
  if (run.member_id !== self.id || !agent.localControl && agent.leaseHolder) return true
  return status?.watchers.some((id) => id !== self.id) ?? false
}

function usePresence(run: RunRecord, agent: AgentTerminal) {
  const self = useSelf(run.workspace_id)
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const maySteer = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const summary = usePresenceSummary(run, agent, maySteer)
  const status = useStore((s) => s.roomStatus[run.id])
  const presenceError = useStore((s) => s.roomStatusError[run.id])
  const session = useStore(useShallow((s) => {
    const held = s.acpSessions[run.id]
    return { stream: held?.stream, controlError: held?.controlError, takeoverError: held?.takeoverError, streamError: held?.streamError }
  }))
  const stream = session.stream ?? 'connecting'
  const controllerID = agent.localControl ? self.id : agent.leaseHolder
  return {
    self,
    summary,
    status,
    presenceError,
    stream,
    streamError: session.streamError,
    controlError: session.controlError ?? session.takeoverError,
    connection: stream === 'refused' ? 'Offline' : connectionLabel[stream],
    maySteer,
    /** Why a member who may not steer cannot, unless protection, which its lock names, is the reason. */
    viewOnly: self.role === 'viewer' ? 'Viewers can watch but not steer.'
      : run.protected ? undefined : 'Only admins steer other members’ sessions in this workspace.',
    controllerID,
    person: (id: string) => ({ name: memberName({ members, mergedInto }, id), member: resolveMember({ members, mergedInto }, id).member }),
  }
}

/** The full-width strip a phone keeps under its header. */
export function MultiplayerControls({ run, agent, onPeople }: {
  run: RunRecord
  agent: AgentTerminal
  onPeople: () => void
}) {
  const { summary, status, presenceError, stream, streamError, controlError, connection, maySteer, controllerID, person } = usePresence(run, agent)
  const controller = controllerID ? person(controllerID) : undefined
  // The connection word beside the words already says they may be stale.
  const said = stream !== 'live' ? summary.text : summary.summary
  const controllerSummary = controller && summary.text === 'You control' ? <><bdi>{controller.name}</bdi> / {said}</> : said
  // The short form the terminal's own line uses on a phone, so Take control keeps its place.
  const shortSummary = typeof controllerSummary === 'string' && controllerSummary.startsWith('Nobody controls') ? controllerSummary.replace(/^Nobody controls/, 'No one') : undefined
  const staleWatchers = stream !== 'live' || Boolean(presenceError)

  return (
    <div
      role="group"
      aria-label="Multiplayer controls"
      className="@container/multiplayer relative isolate shrink-0 touch-pan-y overflow-clip border-b border-seam bg-chrome px-2 py-1">
      <ControlLight
        appearance={agent.localControl ? 'active'
          : agent.controlUnavailable ? 'hidden' : agent.roomControl?.loss ?? 'hidden'}
        takeoverProgress={agent.takeover.holderProgress}
      />
      <div className="flex min-w-0 items-center gap-x-2">
        <Button size="sm" variant="ghost" className="shrink-0" hint="See people and notes for this session" onClick={onPeople}>
          <Users />
          <span className="@max-[30rem]/multiplayer:sr-only">Multiplayer</span>
        </Button>
        <div className="flex min-w-24 flex-1">
          <div className="flex min-w-0 items-center gap-2 px-1 text-ui-sm">
            <span className="flex shrink-0 items-center text-muted">
              <Eye aria-hidden className="hidden size-3.5 @max-[26rem]/multiplayer:block" />
              <span className="@max-[26rem]/multiplayer:sr-only">Watching{status && staleWatchers && ' (last known)'}</span>
            </span>
            <FadeStrip role="group" aria-label="Session watchers" tabIndex={status?.watchers.length ? 0 : undefined} className="touch-pan-x">
              <div className="flex w-max items-center gap-3">
                {status ? status.watchers.length > 0 ? status.watchers.map((id) => {
                  const { name, member } = person(id)
                  return (
                    <span key={id} className="inline-flex shrink-0 items-center gap-1.5">
                      <Avatar name={name} member={member} />
                      <span className="@max-[34rem]/multiplayer:sr-only">{name}</span>
                    </span>
                  )
                }) : <span className="text-muted">Nobody</span> : <span className="text-muted">{presenceError ? 'Unavailable' : 'Checking…'}</span>}
              </div>
            </FadeStrip>
          </div>
        </div>
        <div className="ml-auto flex min-w-0 items-center justify-end gap-2">
          {run.protected && <span className="inline-flex shrink-0 items-center gap-1 text-ui-sm text-muted"><Shield />Protected</span>}
          <div role="group" aria-label="Session controller" className="flex min-w-0 items-center gap-1.5 text-ui-sm text-muted tabular-nums">
            {agent.steerable && controller && <Avatar name={controller.name} member={controller.member} />}
            <span className="min-w-0 max-w-48 truncate" title={agent.steerable ? summary.title : undefined}>
              {!agent.steerable ? (agent.starting ? 'Starting…' : 'Session finished / read-only') : shortSummary ? (
                <>
                  <span className="@max-[26rem]/multiplayer:hidden">{controllerSummary}</span>
                  <span className="hidden @max-[26rem]/multiplayer:inline">{shortSummary}</span>
                </>
              ) : controllerSummary}
            </span>
          </div>
          {agent.steerable && stream !== 'live' && <><span aria-hidden className="text-ui-sm text-icon-faint">/</span><span className="shrink-0 text-ui-sm text-state-warning">{connection}</span></>}
          {agent.steerable && maySteer && (
            <ControlButton
              ownsControl={summary.yours}
              unavailable={agent.controlUnavailable || Boolean(run.switching)}
              onTakeControl={agent.session.takeControl}
              onReleaseControl={agent.session.releaseControl}
              takeover={agent.takeover.interaction}
            />
          )}
          {agent.steerable && !maySteer && <><span aria-hidden className="text-ui-sm text-icon-faint">/</span><span className="shrink-0 text-ui-sm text-muted">View only</span></>}
        </div>
      </div>
      {controlError && <ControlError error={controlError} className="w-fit px-1 py-1 text-ui-sm" />}
      {streamError && <p role="status" className="w-fit px-1 py-1 text-ui-sm text-state-failed">{streamError}</p>}
      {presenceError && <p role="status" className="w-fit px-1 py-1 text-ui-sm text-muted">Presence unavailable: {presenceError}</p>}
    </div>
  )
}

/**
 * The strip folded into a desktop tile's header row, read as a sentence: the
 * controller's ringed avatar, who controls, the one action, then the watchers,
 * whose pile opens Details' people card. `level` counts the steps the row has
 * folded it: the pile, then the words to their short form, then the words, then
 * the countdown.
 */
export function PresenceControls({ run, agent, level, onPeople }: { run: RunRecord; agent: AgentTerminal; level: number; onPeople: () => void }) {
  const { self, summary, status, stream, connection, maySteer, viewOnly, controllerID, person } = usePresence(run, agent)
  const controller = controllerID ? person(controllerID) : undefined
  const watchers = status?.watchers.filter((id) => id !== self.id && id !== controllerID) ?? []
  const offline = agent.steerable && stream !== 'live'
  const action = offline && level > 0 ? 'hidden' : undefined
  const bare = (offline || !maySteer) && level >= 3
  const pile = watchers.length > 0 && !offline && (level === 0 || !agent.steerable)
  const { before, name, after, count } = summary.short
  // The font has no tabular figures, so each digit of a countdown keeps the widest one's width and a tick never changes what the row folds.
  const steady = (text: string) => count ? text.split(/(\d)/).map((part, i) => i % 2 ? <span key={i} className="inline-block w-[1ch] text-center">{part}</span> : part) : text
  if (!agent.steerable && !pile) return null
  return (
    <>
      {/* Never narrower than its words, so the header row, which folds them, sees all it needs. */}
      <div role="group" aria-label="Multiplayer controls" className="flex items-center gap-1.5 whitespace-nowrap text-ui-sm text-muted">
        {agent.steerable && (
          <>
            <span
              role="group"
              aria-label="Session controller"
              title={summary.title}
              className={bare ? 'sr-only' : cn('flex items-center gap-1.5', agent.localControl && agent.takeover.asker && 'text-text')}
            >
              {controller && !bare && <Avatar size="header" {...controller} className="ring-1 ring-accent ring-offset-1 ring-offset-canvas" />}
              {/* The connection word beside the words already says they may be stale. */}
              {level < 2 ? <span>{steady(offline ? summary.text : summary.summary)}</span> : (
                <>
                  <span className="sr-only">{summary.summary}</span>
                  {level === 2 ? <span aria-hidden>{before}{name}{after}{count && <> {steady(count)}</>}</span>
                    : !bare && level === 3 && count && <span aria-hidden>{steady(count)}</span>}
                </>
              )}
            </span>
            {offline && <>{!bare && <span aria-hidden className="text-icon-faint">/</span>}<span className="shrink-0 text-state-warning">{connection}</span></>}
            {maySteer ? (
              <ControlButton
                ownsControl={summary.yours}
                unavailable={agent.controlUnavailable || Boolean(run.switching)}
                onTakeControl={agent.session.takeControl}
                onReleaseControl={agent.session.releaseControl}
                takeover={agent.takeover.interaction}
                className={action}
              />
            ) : (
              <span className={cn('flex shrink-0 items-center gap-1', action)} title={viewOnly}>
                {run.protected ? <ProtectedMark /> : !bare && <span aria-hidden className="text-icon-faint">/</span>}
                View only
                {viewOnly && <span className="sr-only">{viewOnly}</span>}
              </span>
            )}
          </>
        )}
        {pile && (
          <Button
            variant="ghost"
            size="sm"
            aria-label={`Watching: ${watchers.map((id) => person(id).name).join(', ')}`}
            hint={`${watchers.length} ${watchers.length === 1 ? 'other' : 'others'} watching. Show everyone in Details`}
            className="gap-1 px-1"
            onClick={onPeople}
          >
            <Eye aria-hidden />
            <span className="flex items-center gap-1 @max-[52rem]/views:hidden">
              <span className="flex -space-x-1">
                {watchers.slice(0, 3).map((id) => <Avatar key={id} size="header" {...person(id)} className="ring-1 ring-canvas" />)}
              </span>
              {watchers.length > 3 && `+${watchers.length - 3}`}
            </span>
            <span className="hidden @max-[52rem]/views:inline">{watchers.length}</span>
          </Button>
        )}
      </div>
      <span aria-hidden className="ml-1 h-4 w-px shrink-0 bg-seam" />
    </>
  )
}

/** A denial is the controller's answer, not a failure; anything else is the server's refusal, verbatim. */
function ControlError({ error, className }: { error: string; className: string }) {
  return error === takeoverDenied
    ? <p role="status" className={cn(className, 'text-muted')}>{error}</p>
    : <p role="alert" className={cn(className, 'text-state-failed')}>Control request failed: {error}</p>
}

/** What the strip says under itself when control, the stream or presence failed, as lines under a desktop tile's header row. */
export function PresenceErrors({ run, agent }: { run: RunRecord; agent: AgentTerminal }) {
  const { controlError, streamError, presenceError } = usePresence(run, agent)
  const line = 'border-b border-seam px-4 py-1 text-ui-sm'
  return (
    <>
      {controlError && <ControlError error={controlError} className={line} />}
      {streamError && <p role="status" className={cn(line, 'text-state-failed')}>{streamError}</p>}
      {presenceError && <p role="status" className={cn(line, 'text-muted')}>Presence unavailable: {presenceError}</p>}
    </>
  )
}
