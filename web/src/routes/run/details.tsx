import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type * as React from 'react'
import { flushSync } from 'react-dom'
import { ArrowUp, Copy, TriangleAlert } from '@/components/icons'
import { MessageRow } from '@/components/messages/message-row'
import { Avatar } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { PerUseBadge } from '@/components/per-use-badge'
import { Button } from '@/components/ui/button'
import { Code, CodeBlock } from '@/components/ui/code'
import { copyText } from '@/lib/clipboard'
import { runLoginName, useRunPayer } from '@/lib/run-account'
import { RequestCard } from '@/components/ui/request-card'
import { RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { RelativeTime } from '@/components/ui/relative-time'
import { SectionLabel } from '@/components/ui/section-label'
import { api, ApiError, codeMethodNotFound } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { isRetainedRun } from '@/lib/commands'
import { errorSentence, formatBytes, message } from '@/lib/format'
import { memberName, resolveMember } from '@/lib/member-name'
import { needsYou } from '@/lib/needs-you'
import { plainReason } from '@/lib/reasons'
import { stateTone } from '@/lib/status'
import type { KnowledgeDelivery, KnowledgeDeliveryLine, KnowledgeDeliveryResult, RoomMessage } from '@/lib/types'
import { modeLabel } from '@/routes/run/agent-name'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { AutoAllowStatus, autoAllowShown, useAutoAllowSupported } from '@/routes/run/auto-allow-status'
import { ChildRuns } from '@/routes/run/child-runs'
import { RetryRead } from '@/routes/run/retry-read'
import { usePrimaryAction, type RunNavigation } from '@/routes/run/header'
import { RunLinearIssue } from '@/routes/run/linear-issue'
import { NoteComposer } from '@/routes/run/note-composer'
import { NoteMessage, NoteThread } from '@/routes/run/note-thread'
import { NeedsYouCards, useRunRequests } from '@/routes/run/requests'
import type { RunRoom } from '@/routes/run/room'
import type { RunView } from '@/routes/run/views'
import { WaitConditions } from '@/routes/run/wait-conditions'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { compareInstants, isDoneNote, isOpenNote } from '@/store/collaboration'
import { useCapability, useRunPresentation } from '@/store/hooks'
import { useShallow } from 'zustand/react/shallow'
import { loadMessagePage, messageScopeKey, useMessageList, type MessageScope } from '@/store/messages'
import { isTerminal, type RunRecord } from '@/store/runs'
import { stateContextOf } from '@/store/selectors'

const emptyMessages: RoomMessage[] = []

function Section({ id, title, count, inset, children }: { id?: string; title: string; count?: number; inset: boolean; children: React.ReactNode }) {
  return (
    <section id={id} tabIndex={id ? -1 : undefined} aria-label={title} className={cn('flex flex-col gap-2 border-b border-seam py-3 last:border-b-0', inset && 'px-4')}>
      <SectionLabel as="h2" className="flex items-center gap-1.5">
        {title}
        {count !== undefined && count > 0 && <span className="text-text tabular-nums">{count}</span>}
      </SectionLabel>
      {children}
    </section>
  )
}

function Person({ id }: { id: string }) {
  const member = useStore((s) => resolveMember(s, id).member)
  const name = useStore((s) => memberName(s, id))
  return (
    <span className="inline-flex min-w-0 items-center gap-1.5">
      <Avatar name={name} color={member?.color} />
      <span className="min-w-0 truncate">{name}</span>
    </span>
  )
}

const recentMessages = 5

function AgentMessages({ run, inset }: { run: RunRecord; inset: boolean }) {
  const scope: MessageScope = { kind: 'run', workspaceID: run.workspace_id, runID: run.id }
  const key = messageScopeKey(scope)
  const messages = useStore(useShallow((s) => (s.messageLists[key]?.ids ?? []).map((id) => s.runMessages[id]!).reverse()))
  const olderCursor = useStore((s) => s.messageLists[key]?.nextBefore)
  const error = useStore((s) => s.messageErrors[key])
  const [all, setAll] = useState(false)
  const [loading, setLoading] = useState(false)
  const [retrying, setRetrying] = useState(false)
  const readable = useCapability().hasMethod('coord.messages.list')
  const hidden = useStore((s) => s.hiddenAgentMessages[run.id] === true)
  const [aboveList, setAboveList] = useState<HTMLElement | null>(null)
  const list = useRef<HTMLOListElement>(null)
  // The messages listed when the reader scrolled past the top of the list.
  // Mail that arrives after that waits behind the cue, so the rows being
  // read stay where they are. Older pages, which go below them, do not wait.
  const [seen, setSeen] = useState<ReadonlySet<string>>()
  const lastSeen = seen ? messages.reduce((last, m, i) => (seen.has(m.id) ? i : last), -1) : -1
  const read = messages.filter((m, i) => i > lastSeen || seen!.has(m.id))
  const waiting = messages.length - read.length
  // What the last render listed: the store can already hold mail that is not on screen yet.
  const listed = useRef<string[]>([])
  useEffect(() => {
    listed.current = messages.map((m) => m.id)
  })
  useMessageList(useStore, api, scope)
  useEffect(() => {
    if (!aboveList) return
    const observer = new IntersectionObserver((entries) => {
      const atTop = entries.at(-1)!.isIntersecting
      setSeen((held) => (atTop ? undefined : (held ?? new Set(listed.current))))
    })
    observer.observe(aboveList)
    return () => observer.disconnect()
  }, [aboveList])
  // A gateway without the method has nothing to retry.
  if (messages.length === 0 && (!error || !readable)) return null
  const label = (id: string) => (id === run.id ? 'This session' : undefined)
  const shown = all ? read : read.slice(0, recentMessages)
  const showNew = () => {
    // Focus moves to the list before the cue is removed, so it never falls back to the page.
    list.current?.focus({ preventScroll: true })
    flushSync(() => setSeen(undefined))
    // 'nearest' moves only the scroller the list is in; 'start' would also shift every clipped ancestor.
    list.current?.firstElementChild?.scrollIntoView({ block: 'nearest' })
  }
  const older = async () => {
    setLoading(true)
    await loadMessagePage(useStore, api, scope, true)
    setLoading(false)
  }
  const retry = async () => {
    setRetrying(true)
    await loadMessagePage(useStore, api, scope)
    setRetrying(false)
  }
  return (
    <Section title="Agent messages" count={messages.length} inset={inset}>
      {error && (
        <div role="alert" className="flex items-center gap-2 text-ui-sm text-state-failed">
          <span className="min-w-0 flex-1 break-words">{errorSentence(error)}</span>
          <RetryRead retrying={retrying} onRetry={() => void retry()} />
        </div>
      )}
      <div role="status" className="sticky top-2 z-10 -mb-2 flex h-0 justify-center">
        {waiting > 0 && (
          <Button size="pill" variant="secondary" className="border-accent shadow-overlay hover:not-aria-disabled:shadow-overlay" onClick={showNew}>
            <ArrowUp className="text-accent" />
            {waiting === 1 ? '1 new message' : `${waiting} new messages`}
          </Button>
        )}
      </div>
      <div className="relative">
        {/* Reaches from the list's top up past any scroller's top edge, so it leaves the view only when the list's top does, upward. */}
        <span ref={setAboveList} aria-hidden className="pointer-events-none invisible absolute bottom-full h-[100000px] w-px" />
        <ol ref={list} tabIndex={-1} className="flex flex-col gap-3">
          {shown.map((m) => (
            <li key={m.id} className="scroll-mt-9">
              <MessageRow message={m} label={label} flush />
            </li>
          ))}
        </ol>
      </div>
      {all && olderCursor && (
        <Button size="sm" variant="ghost" disabled={loading} onClick={() => void older()}>{loading ? 'Loading…' : 'Show older'}</Button>
      )}
      {!all && (read.length > recentMessages || olderCursor) && (
        <Button size="sm" variant="ghost" onClick={() => setAll(true)}>Show all</Button>
      )}
      {messages.length > 0 && (
        <Button size="sm" variant="ghost" onClick={() => useStore.getState().toggleAgentMessages(run.id)}>
          {hidden ? 'Show in Chat' : 'Hide from Chat'}
        </Button>
      )}
    </Section>
  )
}

const recentDone = 5

/** Completed comments: still viewable, per decision 3, however the Chat view shows open ones. */
export function DoneNotes({ run, inset }: { run: RunRecord; inset: boolean }) {
  const messages = useStore((s) => s.roomMessages[run.id] ?? emptyMessages)
  const [all, setAll] = useState(false)
  // Newest completed first, by the same time the card shows.
  const resolvedAt = (m: RoomMessage) => m.resolved_at ?? m.created_at
  const done = useMemo(
    () => messages.filter(isDoneNote).sort((a, b) => compareInstants(resolvedAt(b), resolvedAt(a))),
    [messages],
  )
  if (done.length === 0) return null
  const shown = all ? done : done.slice(0, recentDone)
  return (
    <Section title="Done" count={done.length} inset={inset}>
      <ol className="flex flex-col gap-4">
        {shown.map((m) => (
          <li key={m.id}>
            <NoteMessage authorID={m.actor_id} authorName={m.actor_display_name} via={m.via} at={m.resolved_at ?? m.created_at} body={m.body} done />
          </li>
        ))}
      </ol>
      {!all && done.length > recentDone && (
        <Button size="sm" variant="quiet" className="self-start" onClick={() => setAll(true)}>Show all</Button>
      )}
    </Section>
  )
}

function Notes({ run, room, nav, inset, focus, onFocused, wide }: { run: RunRecord; room: RunRoom; nav: RunNavigation; inset: boolean; focus: boolean; onFocused: () => void; wide: boolean }) {
  const messages = useStore((s) => s.roomMessages[run.id] ?? emptyMessages)
  const count = messages.filter((m) => m.kind === 'question' || (!wide && isOpenNote(m))).length
  return (
    <Section title="Notes" count={count} inset={inset}>
      <NoteThread run={run} room={room} nav={nav} wide={wide} />
      <DoneNotes run={run} inset={false} />
      <NoteComposer runID={run.id} room={room} focus={focus} onFocused={onFocused} />
      <p className="text-ui-xs text-muted">Notes are for people. The agent never sees them.</p>
    </Section>
  )
}

function Row({ label, children }: { label: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[6.5rem_minmax(0,1fr)] gap-2 py-0.5">
      <dt className="text-muted">{label}</dt>
      <dd className="min-w-0 break-words text-text">{children}</dd>
    </div>
  )
}

function container(run: RunRecord): string {
  if (run.status === 'queued' || run.status === 'provisioning') return 'Starting'
  if (run.asleep_since && !isTerminal(run.status)) {
    if (run.asleep_in_memory) return run.waking ? 'Waking from memory' : 'Kept in memory while asleep'
    if (run.asleep_saved) return run.waking ? 'Restoring (waking)' : 'Saved to disk while asleep'
    return run.waking ? 'Starting (waking)' : 'Stopped while asleep'
  }
  if (!isTerminal(run.status)) return 'Running'
  if (!isRetainedRun(run)) return 'Removed'
  return run.asleep_saved ? 'Saved to disk, kept for reopening' : 'Stopped, kept for reopening'
}

export const heldPollMs = 10_000

const heldLabel = (
  <span className="inline-flex items-center gap-1">
    Held back
    <TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-needs-you" />
  </span>
)

// AbortSignal.any is missing on older Android WebViews; there a read is bounded by nothing but closing Details.
const heldSignal = (stop: AbortSignal) =>
  typeof AbortSignal.any === 'function' ? AbortSignal.any([stop, AbortSignal.timeout(heldPollMs)]) : stop

/** The server's own sentences on what held the session's VM back for CPU or memory, re-read while the session runs. */
export function Held({ run }: { run: RunRecord }) {
  const live = useCapability().hasMethod('run.held') && !isTerminal(run.status)
  // Mounted only while it may ask, so a finished session drops what it read.
  return live ? <HeldLines key={run.id} runID={run.id} /> : null
}

function HeldLines({ runID }: { runID: string }) {
  const [held, setHeld] = useState<{ lines: string[]; error?: string; absent?: boolean }>()
  useEffect(() => {
    const stop = new AbortController()
    let timer: number | undefined
    const read = () => {
      // A stalled call must not end the reads, so each is bounded by the interval.
      api.runHeld(runID, heldSignal(stop.signal)).then(
        (answer) => {
          if (stop.signal.aborted) return
          setHeld({ lines: answer.lines })
          timer = window.setTimeout(read, heldPollMs)
        },
        (err) => {
          if (stop.signal.aborted) return
          // The web gateway lists every method, so an older server is found out only by asking.
          if (err instanceof ApiError && err.code === codeMethodNotFound) {
            setHeld({ lines: [], absent: true })
            return
          }
          setHeld((last) => ({ lines: last?.lines ?? [], error: err instanceof ApiError ? message(err) : `run.held: ${message(err)}` }))
          timer = window.setTimeout(read, heldPollMs)
        },
      )
    }
    read()
    return () => {
      stop.abort()
      window.clearTimeout(timer)
    }
  }, [runID])
  if (!held || held.absent) return null
  if (held.lines.length === 0 && !held.error) return null
  return (
    <Row label={held.lines.length > 0 ? heldLabel : 'Held back'}>
      <span className="flex flex-col gap-1.5">
        {held.lines.map((line) => <span key={line}>{line}</span>)}
        {held.error && <span className="text-muted">{held.lines.length > 0 ? `Could not refresh: ${held.error}` : held.error}</span>}
      </span>
    </Row>
  )
}

const blockTitles: Record<string, string> = { authority: 'Authority', reference: 'Reference' }

function plural(n: number, one: string, many: string) {
  return `${n} ${n === 1 ? one : many}`
}

function ContextLine({ line }: { line: KnowledgeDeliveryLine }) {
  const source = [
    line.approved_by && `approved by ${line.approved_by}`,
    !line.approved_by && line.author && `written by ${line.author}`,
    line.author_session && `from session ${line.author_session}${line.harness ? ` (${line.harness})` : ''}`,
  ].filter(Boolean)
  return (
    <li className="flex flex-col gap-0.5">
      <span className="flex min-w-0 items-start gap-1.5">
        <Badge className="self-start">{line.session ? 'session' : (line.kind ?? 'item')}</Badge>
        <span className="min-w-0 break-words text-text">{line.title || <Code>{line.id}</Code>}</span>
        {line.version !== undefined && line.version > 0 && <span className="shrink-0 text-muted tabular-nums">v{line.version}</span>}
      </span>
      {line.held_back && <span className="text-state-needs-you">{line.held_back}</span>}
      <span className="break-words text-muted">{[line.why, ...source].join(' · ')}</span>
      {line.removed && <span className="text-muted">This version was removed since.</span>}
    </li>
  )
}

function ContextPack({ run, delivery }: { run: RunRecord; delivery: KnowledgeDelivery }) {
  const [open, setOpen] = useState(false)
  const groups = [
    ...Object.entries(blockTitles).map(([block, title]) => ({ title, lines: delivery.lines.filter((l) => l.block === block && !l.held_back) })),
    { title: 'Held back', lines: delivery.lines.filter((l) => l.held_back) },
  ].filter((g) => g.lines.length > 0)
  return (
    <>
      <dl className="text-ui-sm">
        <Row label="Version">v{delivery.seq} · given at {delivery.event} <span className="text-muted"><RelativeTime at={delivery.created_at} /></span></Row>
        <Row label="Route">{delivery.channel}</Row>
        {delivery.given_to !== run.member_id && (
          <Row label="Given to"><span className="inline-flex flex-wrap items-center gap-1"><Person id={delivery.given_to} /> before the handoff</span></Row>
        )}
      </dl>
      {(delivery.overflow ?? 0) > 0 && (
        <p className="flex items-start gap-1.5 text-ui-sm text-state-needs-you">
          <TriangleAlert aria-hidden className="mt-0.5 size-3.5 shrink-0" />
          {plural(delivery.overflow!, 'authority item', 'authority items')} over budget: named by id or counted, not given in full.
        </p>
      )}
      {groups.length === 0 && <p className="text-ui-sm text-muted">The pack named no rules, notes or sessions.</p>}
      {groups.map((g) => (
        <div key={g.title} className="flex flex-col gap-1.5">
          <SectionLabel as="h3">{g.title}</SectionLabel>
          <ul className="flex flex-col gap-2.5 text-ui-sm">
            {g.lines.map((l) => <ContextLine key={`${l.session ? 'session' : 'item'}:${l.id}`} line={l} />)}
          </ul>
        </div>
      ))}
      {(delivery.unreadable ?? 0) > 0 && (
        <p className="text-ui-sm text-muted">{plural(delivery.unreadable!, 'line', 'lines')} you cannot read: removed since, or outside the workspaces you reach.</p>
      )}
      {delivery.purged && <p className="text-ui-sm text-muted">The pack&apos;s text was deleted when a note or rule it held was removed.</p>}
      {delivery.text_withheld && (
        <p className="inline-flex flex-wrap items-center gap-1 text-ui-sm text-muted">The pack&apos;s text is shown to <Person id={delivery.given_to} /> and workspace admins.</p>
      )}
      {delivery.text && (
        <>
          <Button size="sm" variant="ghost" className="self-start" aria-expanded={open} onClick={() => setOpen(!open)}>
            {open ? 'Hide the pack text' : 'Show the pack text'}
          </Button>
          {open && (
            <CodeBlock className="max-h-80 min-w-0 overflow-auto p-2 text-ui-xs whitespace-pre-wrap [overflow-wrap:anywhere]">{delivery.text}</CodeBlock>
          )}
        </>
      )}
    </>
  )
}

/** The newest context pack the session was given (`knowledge.delivery`), only where its workspace's knowledge switch is on. */
export function RunContext({ run, inset }: { run: RunRecord; inset: boolean }) {
  const starting = run.status === 'queued' || run.status === 'provisioning'
  const [read, setRead] = useState<{ result?: KnowledgeDeliveryResult; error?: string }>()
  const [retrying, setRetrying] = useState(false)
  const load = useCallback(async (runID: string, stop?: AbortSignal) => {
    try {
      const result = await api.knowledgeDelivery(runID)
      if (!stop?.aborted) setRead({ result })
    } catch (err) {
      if (stop?.aborted) return
      // A server or gateway from before the Context section refuses the method: there is nothing to show.
      if (err instanceof ApiError && err.code === codeMethodNotFound) setRead({ result: { switched_on: false } })
      else setRead({ error: err instanceof ApiError ? message(err) : `knowledge.delivery: ${message(err)}` })
    }
  }, [])
  useEffect(() => {
    const stop = new AbortController()
    setRead(undefined)
    void load(run.id, stop.signal)
    return () => stop.abort()
  }, [run.id, starting, load])
  if (!read || (read.result && !read.result.switched_on)) return null
  const retry = async () => {
    setRetrying(true)
    await load(run.id)
    setRetrying(false)
  }
  const delivery = read.result?.delivery
  return (
    <Section id="details-context" title="Context" inset={inset}>
      {read.error && (
        <div role="alert" className="flex items-center gap-2 text-ui-sm text-state-failed">
          <span className="min-w-0 flex-1 break-words">{read.error}</span>
          <RetryRead retrying={retrying} onRetry={() => void retry()} />
        </div>
      )}
      {read.result && (
        <p className="text-ui-sm text-muted">The context pack: the workspace&apos;s rules and notes Cloudfield gave this session&apos;s agent.</p>
      )}
      {read.result && !delivery && (
        <p className="text-ui-sm text-text">
          {starting
            ? 'No context pack yet: the session is still starting.'
            : 'This session got the team memory brief, not a context pack. It launched before the knowledge switch was on, or its agent has no route for the pack.'}
        </p>
      )}
      {delivery && <ContextPack run={run} delivery={delivery} />}
    </Section>
  )
}

function Facts({ run, agent, agentName, inset }: { run: RunRecord; agent: AgentTerminal; agentName: string; inset: boolean }) {
  const status = useStore((s) => s.roomStatus[run.id])
  const selfID = useStore((s) => s.info?.member.id)
  const controllerID = agent.localControl ? selfID : status?.controller?.member_id
  const watching = status?.watchers.filter((id) => id !== controllerID) ?? []
  const containerBytes = useStore((s) => s.info?.disk?.containers?.find((c) => c.owner_kind === 'run' && c.owner_id === run.id)?.bytes)
  const login = runLoginName(run)
  const payer = useRunPayer(run)
  const autoAllow = autoAllowShown(run, useAutoAllowSupported())
  return (
    <Section id="details-people" title="Details" inset={inset}>
      {run.task.trim() && <p className="max-h-48 overflow-y-auto break-words whitespace-pre-wrap text-ui text-text">{run.task}</p>}
      <dl className="text-ui-sm">
        <Row label="Owner"><Person id={run.member_id} /></Row>
        {run.account_member_id && run.account_member_id !== run.member_id && <Row label="Agent account"><Person id={run.account_member_id} /></Row>}
        {(login || payer) && <Row label="Login">{login || 'default'}{payer && <PerUseBadge className="ml-1.5" title={payer.title} />}</Row>}
        <Row label="Agent">{agentName} · {modeLabel[run.mode] ?? run.mode}</Row>
        {autoAllow && <Row label="Permission prompts"><AutoAllowStatus run={run} /></Row>}
        <Row label="Branch">
          <Button variant="quiet" size="sm" hint="Copy branch name" aria-label={`Copy branch ${run.branch}`} className="max-w-full" onClick={(event) => void copyText(run.branch, event.currentTarget)}>
            <span className="min-w-0 truncate font-code">{run.branch}</span>
            <Copy aria-hidden />
          </Button>
        </Row>
        {run.linear_issue && run.linear_issue_url && <Row label="Linear"><RunLinearIssue run={run} details /></Row>}
        <Row label="Created"><RelativeTime at={run.created_at} /></Row>
        <Row label="Changed"><RelativeTime at={run.stateChangedAt} /></Row>
        {run.last_commit && run.last_commit_at && (
          <Row label="Last commit"><Code title={run.last_commit}>{run.last_commit.slice(0, 8)}</Code> <span className="text-muted"><RelativeTime at={run.last_commit_at} /></span></Row>
        )}
        <Row label="In control">{controllerID ? <Person id={controllerID} /> : 'Nobody'}</Row>
        <Row label="Watching">
          {watching.length > 0
            ? <span className="flex flex-wrap gap-2">{watching.map((id) => <Person key={id} id={id} />)}</span>
            : 'Nobody else'}
        </Row>
        <Row label="Sandbox">{container(run)}</Row>
        <Held run={run} />
        {containerBytes !== undefined && (
          <Row label="Sandbox size">{formatBytes(containerBytes)} <span className="text-muted">outside the mounted home, checkout and cache</span></Row>
        )}
        {run.archived_at && <Row label="Archived"><RelativeTime at={run.archived_at} /></Row>}
        {run.reason && <Row label="Last reason">{plainReason(run.reason)}</Row>}
      </dl>
    </Section>
  )
}

function ConditionCard({ run, view, agent, nav }: { run: RunRecord; view: RunView; agent: AgentTerminal; nav: RunNavigation }) {
  const now = useClock()
  const waiting = useStore((s) => needsYou(run, stateContextOf(s, now)) !== undefined)
  const presented = useRunPresentation(run)
  const primary = usePrimaryAction(run, view, agent, nav)
  if (!waiting) return <p className="text-ui-sm text-muted">Nothing is waiting on you.</p>
  return (
    <RequestCard
      tone={stateTone[presented.state]}
      title={presented.reason}
      footer={primary && (
        <RequestFooter>
          <RequestActions><RequestAction label={primary.label} onClick={primary.act} /></RequestActions>
        </RequestFooter>
      )}
    />
  )
}

export function RunDetails({ run, view, agent, agentName, room, nav, inset, noteFocus, onNoteFocused, notesWide }: {
  run: RunRecord
  view: RunView
  agentName: string
  agent: AgentTerminal
  room: RunRoom
  nav: RunNavigation
  inset: boolean
  /** A pending request to put the cursor in the note field, cleared once it is there. */
  noteFocus: boolean
  onNoteFocused: () => void
  /** Whether the Chat view shows the sticky rail instead of the notes strip. */
  notesWide: boolean
}) {
  const requests = useRunRequests(run)
  const waiting = requests.inputs.length + requests.sudo.length + requests.sessionRequests.length + requests.steers.length + requests.questions.length
  return (
    <div className="flex flex-col">
      {room.error && !room.errorFromComposer && (
        <div role="alert" className={cn('flex items-start gap-2 border-b border-seam py-2 text-ui-sm text-state-failed', inset && 'px-4')}>
          <span className="min-w-0 flex-1 break-words">{room.error}</span>
          <Button size="sm" variant="ghost" onClick={room.clearError}>Dismiss</Button>
        </div>
      )}
      <Section id="details-needs-you" title="Needs you" count={waiting} inset={inset}>
        {waiting > 0
          ? <NeedsYouCards run={run} agent={agent} room={room} nav={nav} docked={view === 'session'} />
          : <ConditionCard run={run} view={view} agent={agent} nav={nav} />}
      </Section>
      <WaitConditions run={run} inset={inset} />
      <ChildRuns run={run} inset={inset} />
      <AgentMessages run={run} inset={inset} />
      <Notes run={run} room={room} nav={nav} inset={inset} focus={noteFocus} onFocused={onNoteFocused} wide={notesWide} />
      <RunContext run={run} inset={inset} />
      <Facts run={run} agent={agent} agentName={agentName} inset={inset} />
    </div>
  )
}
