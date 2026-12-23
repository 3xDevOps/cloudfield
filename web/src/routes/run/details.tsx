import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type * as React from 'react'
import { flushSync } from 'react-dom'
import { CopyableCommand } from '@/components/copyable-command'
import { ArrowUp, CircleAlert, TriangleAlert } from '@/components/icons'
import { placementText, usePlacement } from '@/components/machine-label'
import { machineAway } from '@/routes/run/machine-callout'
import { MessageRow } from '@/components/messages/message-row'
import { Avatar } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { PerUseBadge } from '@/components/per-use-badge'
import { ReasonWarning } from '@/components/reason-warning'
import { Button } from '@/components/ui/button'
import { Code, CodeBlock } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { CopyButton } from '@/components/ui/copy-button'
import { CountBadge } from '@/components/ui/count-badge'
import { ServerText } from '@/components/ui/server-text'
import { runLoginName, useRunPayer } from '@/lib/run-account'
import { RequestCard } from '@/components/ui/request-card'
import { RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { RelativeTime } from '@/components/ui/relative-time'
import { StateBadge, StatusMark, type Tone } from '@/components/ui/status-dot'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { api, ApiError, codeMethodNotFound } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { useClock } from '@/lib/clock'
import { errorSentence, formatBytes, message, nearDiskLimit } from '@/lib/format'
import { useMoreBelow } from '@/lib/hooks'
import { memberName, resolveMember } from '@/lib/member-name'
import { agentNotRunning, keptCheckout, needsYou } from '@/lib/needs-you'
import { plainReason } from '@/lib/reasons'
import { shellQuote } from '@/lib/shell'
import { headerStateName, markOf, stateName, stateTone, stateWords, toneOf } from '@/lib/status'
import type { KnowledgeDelivery, KnowledgeDeliveryLine, KnowledgeDeliveryResult, RoomMessage, RunDisk, RunDiskParts, RunParks } from '@/lib/types'
import { modeLabel } from '@/routes/run/agent-name'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { AutoAllowStatus, autoAllowShown, useAutoAllowSupported } from '@/routes/run/auto-allow-status'
import { RunBranches } from '@/routes/run/branches'
import { ChildRuns } from '@/routes/run/child-runs'
import { RetryRead } from '@/routes/run/retry-read'
import { usePrimaryAction, type RunNavigation } from '@/routes/run/header'
import { useResumeAction } from '@/routes/run/resume-action'
import { RunLinearIssue } from '@/routes/run/linear-issue'
import { usePresenceSummary } from '@/routes/run/multiplayer-controls'
import type { NoteLanding } from '@/routes/run/note-landing'
import { NoteMessage, Notes } from '@/routes/run/note-thread'
import type { RunPullRequest } from '@/routes/run/pull-request'
import { NeedsYouCards, useRunRequests } from '@/routes/run/requests'
import type { RunRoom } from '@/routes/run/room'
import { sessionMeters, toneText, useSandboxReading } from '@/routes/run/session-meters'
import { useLastInterruption } from '@/routes/run/session-pull-requests'
import type { RunView } from '@/routes/run/views'
import { WaitConditions } from '@/routes/run/wait-conditions'
import { cn, focusRingInset } from '@/lib/utils'
import { useStore } from '@/store'
import { compareInstants, isDoneNote } from '@/store/collaboration'
import { useCapability, useCommandName, useRunPresentation, useRunSince } from '@/store/hooks'
import { useShallow } from 'zustand/react/shallow'
import { useParks } from '@/store/parks'
import { loadMessagePage, messageScopeKey, useMessageList, type MessageScope } from '@/store/messages'
import { isTerminal, type RunRecord } from '@/store/runs'
import { stateContextOf } from '@/store/selectors'

const emptyMessages: RoomMessage[] = []

/** `title` names the section; `bare` leaves its heading to screen readers, for the facts that open Details. */
export function Section({ id, title, count, inset, children, action, bare = false }: { id?: string; title: string; count?: number; inset: boolean; children: React.ReactNode; action?: React.ReactNode; bare?: boolean }) {
  return (
    <section id={id} tabIndex={id ? -1 : undefined} aria-label={title} className={cn('flex flex-col gap-2.5 border-b border-seam py-4 last:border-b-0', focusRingInset, inset && 'px-4')}>
      <h2 className={cn('flex min-h-6 items-center gap-1.5 text-ui font-medium text-text', bare && 'sr-only')}>
        {title}
        {count !== undefined && count > 0 && <span className="font-normal text-muted tabular-nums">{count}</span>}
        {action}
      </h2>
      {children}
    </section>
  )
}

/**
 * A section that can grow long: its title folds the body away, remembered on the device under `id`. `pinned` stays in
 * sight while it is folded, and `foldedBadge` shows after the count only then.
 */
export function FoldSection({ id, title, count, foldedBadge, inset, action, pinned, children }: { id: string; title: string; count?: number; foldedBadge?: React.ReactNode; inset: boolean; action?: React.ReactNode; pinned?: React.ReactNode; children: React.ReactNode }) {
  const folded = useStore((s) => s.detailsFolded[id] === true)
  const section = useRef<HTMLElement>(null)
  // Only a press scrolls: a jump does its own, and a remembered section opens with the panel.
  const pressed = useRef(false)
  useLayoutEffect(() => {
    if (pressed.current && !folded) section.current!.scrollIntoView({ block: 'nearest' })
    pressed.current = false
  }, [folded])
  const onPress = (open: boolean) => {
    pressed.current = true
    useStore.getState().setDetailsFolded(id, !open)
  }
  return (
    <Collapsible asChild open={!folded} onOpenChange={onPress}>
      <section ref={section} id={id} tabIndex={-1} aria-label={title} className={cn('flex flex-col gap-2 border-b border-seam py-2.5 last:border-b-0', focusRingInset, inset && 'px-4')}>
        <div className={cn('-ml-2.5 flex items-center gap-1.5', !action && '-mr-2.5')}>
          <h2 className="min-w-0 flex-1">
            <CollapsibleTrigger className="h-7.5 gap-2 px-2.5 coarse:h-11 [&>svg:first-child]:size-3.5 [&>svg:first-child]:text-icon-faint">
              <span className="min-w-0 truncate font-medium text-text">{title}</span>{' '}
              {count !== undefined && count > 0 && <span className="text-muted tabular-nums">{count}</span>}
              {folded && foldedBadge && <>{' '}{foldedBadge}</>}
            </CollapsibleTrigger>
          </h2>
          {action}
        </div>
        {pinned}
        {/* Fades, never glides: a list here can hold hundreds of rows, and a jump to a section needs its whole height at once. */}
        <CollapsibleContent className="flex flex-col gap-2.5 pb-1.5 motion-safe:data-[state=closed]:animate-none motion-safe:data-[state=open]:animate-fade-in">
          {children}
        </CollapsibleContent>
      </section>
    </Collapsible>
  )
}

function Person({ id }: { id: string }) {
  const member = useStore((s) => resolveMember(s, id).member)
  const name = useStore((s) => memberName(s, id))
  return (
    <span className="inline-flex max-w-full min-w-0 items-center gap-1.5">
      <Avatar name={name} member={member} />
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
    <FoldSection id="details-messages" title="Agent messages" count={messages.length} inset={inset}
      pinned={error && (
        <div role="alert" className="flex items-center gap-2 text-ui-sm text-state-failed">
          <span className="min-w-0 flex-1 break-words">{errorSentence(error)}</span>
          <RetryRead retrying={retrying} onRetry={() => void retry()} />
        </div>
      )}>
      <div role="status" className="sticky top-2 z-10 -mb-2 flex h-0 justify-center">
        {waiting > 0 && (
          <Button size="sm" variant="secondary" className="rounded-full bg-raised shadow-overlay hover:not-aria-disabled:bg-hover" onClick={showNew}>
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
            <li key={m.id} className="scroll-mt-10 coarse:scroll-mt-13.5">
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
    </FoldSection>
  )
}

const recentDone = 5

/** Completed comments: still viewable, per decision 3, however the Chat view shows open ones. */
export function DoneNotes({ run, inset, landing }: { run: RunRecord; inset: boolean; landing?: NoteLanding }) {
  const messages = useStore((s) => s.roomMessages[run.id] ?? emptyMessages)
  const [all, setAll] = useState(false)
  // Newest completed first, by the same time the card shows.
  const resolvedAt = (m: RoomMessage) => m.resolved_at ?? m.created_at
  const done = useMemo(
    () => messages.filter(isDoneNote).sort((a, b) => compareInstants(resolvedAt(b), resolvedAt(a))),
    [messages],
  )
  if (done.length === 0) return null
  if (!all && done.slice(recentDone).some((m) => m.id === landing?.id)) setAll(true)
  const shown = all ? done : done.slice(0, recentDone)
  return (
    <Section title="Done" count={done.length} inset={inset}>
      <ol className="flex flex-col gap-4">
        {shown.map((m) => (
          <li key={m.id}>
            <NoteMessage id={m.id} authorID={m.actor_id} authorName={m.actor_display_name} via={m.via} at={m.resolved_at ?? m.created_at} body={m.body} mentions={m.mentions} done land={m.id === landing?.id ? landing.land : undefined} />
          </li>
        ))}
      </ol>
      {!all && done.length > recentDone && (
        <Button size="sm" variant="quiet" className="self-start" onClick={() => setAll(true)}>Show all</Button>
      )}
    </Section>
  )
}

/** A label and its value: the label 124px wide, 84px in a Details panel under 300px. */
/** `below` spans the label's column too, for buttons and notes the value column is too narrow for. */
export function Row({ label, children, below }: { label: React.ReactNode; children: React.ReactNode; below?: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[84px_minmax(0,1fr)] gap-x-3 py-1.25 @min-[300px]/details:grid-cols-[124px_minmax(0,1fr)]">
      <dt className="text-muted">{label}</dt>
      <dd className="min-w-0 break-words text-text">{children}</dd>
      {below && <dd className="col-span-full mt-1.5 flex min-w-0 flex-col gap-1.5 break-words text-text empty:hidden">{below}</dd>}
    </div>
  )
}

/** The Sandbox row. `parks`: what the session's own member read of its parked checkouts, as in `headerStateName`. */
export function container(run: RunRecord, parks?: RunParks): string {
  if (run.machine?.state === 'unreachable') return 'Paused with its machine'
  if (run.machine?.state === 'lost') return 'Gone with its machine'
  if (run.status === 'queued' || run.status === 'provisioning') return 'Starting'
  if (run.sandbox?.state === 'ending') return 'Closing'
  if (run.sandbox?.state === 'releasing') return parks?.incomplete ? 'Checkout not parked yet' : 'Freeing'
  if (!isTerminal(run.status)) {
    if (run.sandbox?.state === 'starting') return 'Starting'
    if (run.sandbox?.state === 'none') return run.sandbox.error ? 'Did not start' : 'None'
  }
  if (run.asleep_since && !isTerminal(run.status)) {
    if (run.asleep_in_memory) return run.waking ? 'Waking from memory' : 'Kept in memory while asleep'
    if (run.asleep_saved) return run.waking ? 'Restoring (waking)' : 'Saved to disk while asleep'
    return run.waking ? 'Starting (waking)' : 'Stopped while asleep'
  }
  return isTerminal(run.status) ? 'Removed' : 'Running'
}

// Mirrors diskPartsText in internal/scheduler/disk_limit.go.
const diskParts: [keyof RunDiskParts, string][] = [
  ['root', 'root disk'],
  ['data', 'data disk with /tmp'],
  ['cache', 'build cache'],
  ['state', 'agent state'],
  ['checkouts', 'checkouts'],
  ['memory', 'saved memory'],
  ['base', 'checkout base'],
]

const notCounted = (key: keyof RunDiskParts) => key === 'memory' || key === 'base'

/** The sandbox's size at the server's last measure against its limit, what happens at the limit where writes fail at it, its parts largest first and those that do not count last, and when it was measured. */
export function SandboxSize({ disk }: { disk: RunDisk }) {
  const limit = disk.limit_bytes
  const parts = diskParts
    .filter(([key]) => disk.parts[key])
    .sort(([a], [b]) => Number(notCounted(a)) - Number(notCounted(b)) || disk.parts[b]! - disk.parts[a]!)
  const full = disk.bound_bytes !== undefined && disk.bytes >= disk.bound_bytes
  const near = !full && nearDiskLimit(disk.bytes, limit)
  const ahead = !disk.bound_bytes || full ? undefined
    : disk.allowance_bytes && limit !== undefined && disk.bytes >= limit ? 'Started over its limit and may keep that size: writes fail once it grows.'
    : near ? 'At the limit, writes fail until files are deleted.' : undefined
  return (
    <Row label="Sandbox size">
      <span className={cn('flex gap-1.5', full ? 'text-state-failed' : near && 'text-state-warning')}>
        {full ? <span className="flex h-lh shrink-0 items-center"><CircleAlert aria-hidden className="size-3.5 shrink-0" /></span> : near && <span className="flex h-lh shrink-0 items-center"><TriangleAlert aria-hidden className="size-3.5 shrink-0" /></span>}
        <span>{formatBytes(disk.bytes, true)}{limit !== undefined && ` of its ${formatBytes(limit, true)} limit`}</span>
      </span>
      {full && <span className="block">Writes fail with <span className="whitespace-nowrap">&quot;No space left on device&quot;</span> until files are deleted. The session keeps running.</span>}
      {ahead && <span className="block text-muted">{ahead}</span>}
      {parts.map(([key, name]) => notCounted(key)
        ? <span key={key} className="block"><span className="whitespace-nowrap">{name} {formatBytes(disk.parts[key]!, true)}</span> <span className="text-muted">not counted</span></span>
        : <span key={key} className="block">{name} <span className="whitespace-nowrap">{formatBytes(disk.parts[key]!, true)}</span></span>)}
      <span className="block text-muted">measured <RelativeTime at={disk.measured_at} /></span>
    </Row>
  )
}

/** Memory and CPU against their limits while the sandbox is awake, the figures the tray's meters hold in their tooltip. */
export function SandboxUse({ run, active }: { run: RunRecord; active: boolean }) {
  const { box, error } = useSandboxReading(run, active)
  const meters = sessionMeters(box, undefined)
  return meters.map((m, i) => (
    <Row key={m.label} label={m.label}>
      <span className={cn('tabular-nums', toneText[m.tone])}>{m.figures}</span>
      {error && i === meters.length - 1 && <span className="block text-state-failed">{error}</span>}
    </Row>
  ))
}

export const heldPollMs = 10_000

const heldLabel = (
  <span className="inline-flex items-center gap-1">
    Held back
    <TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" />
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

const contextGroups = [
  { key: 'authority', title: 'Authority', hint: 'Rules people approved. The agent must follow them.' },
  { key: 'reference', title: 'Reference', hint: 'Notes and sessions the agent may look up. Not instructions.' },
  { key: 'held', title: 'Not given in full', hint: 'Over the pack\'s size limit, or left out. Each line says what the pack held.' },
] as const

const withheldText: Record<string, string> = {
  made_for_another: 'The session changed hands, so only the member this pack was made for can read its text. Workspace admins can too when it holds no member\'s own rules, pins or decisions.',
  handed_off: 'The session changed hands, so only workspace admins can read this pack\'s text, when it holds no member\'s own rules, pins or decisions.',
  not_owner: 'Only the session\'s owner can read this pack\'s text. Workspace admins can too when it holds no member\'s own rules, pins or decisions.',
  unreadable: 'The text is withheld because it names something you cannot read.',
}

/** While a session that started this recently has no pack, Details reads again: an Enhanced pack is recorded at its first open, after it runs. */
export const contextFreshMs = 5 * 60_000
export const contextPollMs = 5_000

function plural(n: number, one: string, many: string) {
  return `${n} ${n === 1 ? one : many}`
}

function ContextLine({ line }: { line: KnowledgeDeliveryLine }) {
  const agent = [line.harness, line.model].filter(Boolean).join(', ')
  const meta = [
    line.version ? `v${line.version}` : '',
    line.why,
    line.approved_by ? `approved by ${line.approved_by}` : line.author ? `written by ${line.author}` : '',
    line.author_session ? `from session ${line.author_session}${agent ? ` (${agent})` : ''}` : '',
  ].filter(Boolean)
  return (
    <li className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-2 gap-y-0.5">
      <Badge>{line.session ? 'session' : (line.kind ?? 'item')}</Badge>
      <span className="min-w-0 break-words text-text">{line.title || <Code className="whitespace-nowrap">{line.id}</Code>}</span>
      {line.held_back && (
        <span className="col-start-2 text-muted">
          {line.title && !line.session && <><Code className="whitespace-nowrap">{line.id}</Code> / </>}{line.held_back}
        </span>
      )}
      <span className="col-start-2 break-words text-ui-xs text-muted">{meta.join(' / ')}</span>
      {line.removed && <span className="col-start-2 text-ui-xs text-muted">This version was removed since.</span>}
    </li>
  )
}

function ContextText({ text }: { text: string }) {
  const block = useRef<HTMLPreElement>(null)
  const more = useMoreBelow(block, text)
  return (
    <div className="relative">
      <CodeBlock
        ref={block}
        data-more={more || undefined}
        className="max-h-80 min-w-0 overflow-auto p-2 pr-10 coarse:pr-14 font-code text-ui-xs whitespace-pre-wrap [overflow-wrap:anywhere] data-more:[mask-image:linear-gradient(to_bottom,#000_calc(100%-2.5rem),transparent)]"
      >
        {text}
      </CodeBlock>
      <div className="absolute top-1 right-1"><CopyButton text={text} label="Copy the pack text" source={block} /></div>
    </div>
  )
}

/** One read of `knowledge.delivery`, applied whole: the delivery and, when it was asked for, its text. */
interface ContextRead {
  result?: KnowledgeDeliveryResult
  error?: string
  text?: string
  readingText?: boolean
  textError?: string
}

function ContextPack({ delivery, read, onShow, onHide }: { delivery: KnowledgeDelivery; read: ContextRead; onShow: () => void; onHide: () => void }) {
  const readable = !delivery.purged && !delivery.text_withheld
  const text = readable ? read.text : undefined
  const indexed = delivery.lines.filter((l) => l.block === 'authority' && l.shown === 'indexed')
  const overflow = delivery.overflow ?? 0
  const counted = delivery.counted_only ?? 0
  const groups = contextGroups
    .map((g) => ({ ...g, lines: delivery.lines.filter((l) => (g.key === 'held' ? !!l.held_back : l.block === g.key && !l.held_back)) }))
    .filter((g) => g.lines.length > 0)
  const unreadable = delivery.unreadable ?? 0
  const reached: Record<string, [Tone, string]> = {
    given: ['done', 'given'],
    first_message: ['working', 'waiting for the session\'s first message'],
    not_written: ['working', 'not yet given: the agent is still starting'],
    not_given: ['neutral', `not given: ${delivery.state_reason ?? ''}`],
    not_reached: ['neutral', 'not given: this open sent the running agent nothing'],
    failed: ['failed', `not given: ${delivery.file_error || `its write is ${delivery.file_state}`}`],
  }
  const [tone, outcome] = reached[delivery.state] ?? ['neutral', delivery.state]
  return (
    <>
      <dl className="text-ui-sm">
        <Row label="Version">
          <span className="flex flex-col">
            <span>
              v{delivery.seq} / {delivery.event === 'open' ? 'built when the session reopened' : `built at ${delivery.event}`}, <span className="whitespace-nowrap"><RelativeTime at={delivery.created_at} /></span>
            </span>
            <span className="text-ui-xs text-muted">Goes up when the pack&apos;s contents change.</span>
          </span>
        </Row>
        <Row label="Given">
          <span className="flex items-start gap-1.5">
            <StatusMark tone={tone} className="mt-px" />
            <span role={tone === 'failed' ? 'alert' : undefined}>{outcome}</span>
          </span>
        </Row>
        <Row label="Route">
          <span className="flex flex-col">
            <span>{delivery.channel}</span>
            <span className="text-ui-xs text-muted">The route that carries the pack to the agent.</span>
          </span>
        </Row>
      </dl>
      {readable && text === undefined && (
        <Button size="sm" variant="secondary" className="self-start" disabled={read.readingText} onClick={onShow}>
          {read.readingText ? 'Reading the pack text…' : 'Show the pack text'}
        </Button>
      )}
      {text !== undefined && (
        <>
          <Button size="sm" variant="secondary" className="self-start" aria-expanded onClick={onHide}>Hide the pack text</Button>
          <ContextText text={text} />
        </>
      )}
      {read.textError && <p role="alert" className="text-ui-sm break-words text-state-failed">{read.textError}</p>}
      {delivery.purged && <p className="text-ui-sm text-muted">The pack&apos;s text was deleted when a note or rule it held was removed.</p>}
      {delivery.text_withheld && <p className="text-ui-sm text-muted">{withheldText[delivery.text_withheld] ?? `The pack's text is withheld: ${delivery.text_withheld}.`}</p>}
      {overflow > 0 && (
        <p className="flex items-start gap-1.5 text-ui-sm text-muted">
          <span className="flex h-lh shrink-0 items-center"><CircleAlert aria-hidden className="size-3.5 shrink-0" /></span>
          <span className="min-w-0 break-words">
            {plural(overflow, 'authority item', 'authority items')} did not fit the pack&apos;s size limit.
            {indexed.length > 0 && <> The pack named only {indexed.length === 1 ? 'its id' : 'their ids'}: {indexed.map((l, i) => <span key={l.id}>{i > 0 && ', '}<Code className="bg-transparent px-0 whitespace-nowrap">{l.id}</Code></span>)}.</>}
            {counted > 0 && <> {plural(counted, 'was', 'were')} only counted.</>}
          </span>
        </p>
      )}
      {groups.length === 0 && unreadable === 0 && <p className="text-ui-sm text-muted">The pack names nothing you can read.</p>}
      {groups.map((g) => (
        <div key={g.key} className="mt-1 flex flex-col gap-2">
          <div>
            <h3 className="flex items-center gap-1.5 text-ui-sm font-medium text-text">{g.title} <CountBadge>{g.lines.length}</CountBadge></h3>
            <p className="text-ui-xs text-muted">{g.hint}</p>
          </div>
          <ul className="flex flex-col gap-3 text-ui-sm">
            {g.lines.map((l) => <ContextLine key={`${l.session ? 'session' : 'item'}:${l.id}`} line={l} />)}
          </ul>
        </div>
      ))}
      {unreadable > 0 && (
        <p className="text-ui-sm text-muted">{plural(unreadable, 'line', 'lines')} you cannot read: removed since, or from a workspace you cannot reach.</p>
      )}
    </>
  )
}

/** The newest context pack the session was given (`knowledge.delivery`), only where its workspace's knowledge switch is on. */
export function RunContext({ run, inset }: { run: RunRecord; inset: boolean }) {
  const starting = run.status === 'queued' || run.status === 'provisioning'
  const memoryChanges = useStore((s) => s.memoryChanges[run.workspace_id] ?? 0)
  const knowledgeChanges = useStore((s) => s.knowledgeChanges[run.workspace_id] ?? 0)
  const reachChanges = useStore((s) => s.reachChanges)
  const [read, setRead] = useState<ContextRead>()
  const [retrying, setRetrying] = useState(false)
  const folded = useStore((s) => s.detailsFolded['details-context'] === true)
  // Each read is numbered; only the newest one may land, so a reply a later read made stale is dropped.
  const reads = useRef(0)
  const load = useCallback(async (runID: string, text = false) => {
    const n = ++reads.current
    if (text) setRead((r) => r && { ...r, readingText: true, textError: undefined })
    try {
      const result = await api.knowledgeDelivery(runID, text)
      if (n === reads.current) setRead({ result, text: text ? result.delivery?.text : undefined })
    } catch (err) {
      if (n !== reads.current) return
      const shown = err instanceof ApiError ? message(err) : `knowledge.delivery: ${message(err)}`
      // A server or gateway from before the Context section refuses the method: there is nothing to show.
      if (err instanceof ApiError && err.code === codeMethodNotFound) setRead({ result: { switched_on: false } })
      else if (text) setRead((r) => r && { ...r, text: undefined, readingText: false, textError: shown })
      else setRead({ error: shown })
    }
  }, [])
  const textOpen = useRef(false)
  textOpen.current = read?.text !== undefined
  // A pack waiting for the first message is settled by that message (which titles a taskless session), a
  // pause, sleep or other open (which changes its status), a switch to Standard, or the session's end.
  const waiting = read?.result?.delivery?.state === 'first_message'
  const settles = waiting ? `${run.title}|${run.status}|${run.acp}` : ''
  // Read again whenever what the pack shows may have changed: a launch, a handoff, a note
  // removed, the switch, a session deleted or access changed, or what settles a waiting pack. Open text is read
  // again with it, and the reply replaces both, so the server's answer decides whether the text stays.
  useEffect(() => {
    void load(run.id, textOpen.current)
    return () => {
      reads.current++
    }
  }, [run.id, starting, run.member_id, memoryChanges, knowledgeChanges, reachChanges, settles, load])
  const switchedOn = read?.result?.switched_on === true
  const since = run.started_at ?? run.created_at
  const awaiting = switchedOn && !read?.result?.delivery && !starting && !isTerminal(run.status) &&
    Date.now() - Date.parse(since) < contextFreshMs
  useEffect(() => {
    if (!awaiting) return
    const timer = window.setTimeout(() => void load(run.id), contextPollMs)
    return () => window.clearTimeout(timer)
  }, [awaiting, read, run.id, load])
  if (!read || (read.result && !switchedOn)) return null
  const retry = async () => {
    setRetrying(true)
    await load(run.id)
    setRetrying(false)
  }
  const delivery = read.result?.delivery
  return (
    <FoldSection id="details-context" title="Context" inset={inset}
      pinned={(
        <>
          {read.error && (
            <div role="alert" className="flex items-center gap-2 text-ui-sm text-state-failed">
              <span className="min-w-0 flex-1 break-words">{read.error}</span>
              <RetryRead retrying={retrying} onRetry={() => void retry()} />
            </div>
          )}
          {folded && read.textError && <p role="alert" className="text-ui-sm break-words text-state-failed">{read.textError}</p>}
        </>
      )}>
      {read.result && (
        <p className="text-ui-sm text-muted">The context pack is what Cloudfield adds to the agent&apos;s instructions: the workspace&apos;s rules, and team memory notes to look up.</p>
      )}
      {read.result && !delivery && (
        <>
          <p className="text-ui-sm text-text">{starting ? 'No context pack yet: the session is still starting.' : 'No context pack is recorded for this session.'}</p>
          {!starting && (
            <p className="text-ui-sm text-muted">
              Sessions launched before the workspace&apos;s knowledge switch was on, or on agents with no route for the pack, get the team memory brief, a short list of pinned notes, instead (<ServerText text="docs/knowledge.md#how-a-session-gets-it" />).
            </p>
          )}
        </>
      )}
      {delivery && (
        <ContextPack delivery={delivery} read={read} onShow={() => void load(run.id, true)} onHide={() => setRead((r) => r && { result: r.result })} />
      )}
    </FoldSection>
  )
}

/** The state's badge and the sentence that says why, as the toolbar shows them. */
export function Status({ run }: { run: RunRecord }) {
  const presented = useRunPresentation(run, 'status')
  const since = useRunSince(run, presented.state)
  const words = stateWords(presented, since, useClock())
  const name = headerStateName(run, presented, useParks(run))
  const sentence = [words.label !== stateName(presented) && words.label !== name && words.label, words.detail].filter(Boolean).join(' / ')
  return (
    <span className="flex min-w-0 flex-col items-start gap-1">
      <StateBadge tone={toneOf(presented)} mark={markOf(presented)}>{name}</StateBadge>
      {sentence && <span>{sentence}</span>}
    </span>
  )
}

export function LastInterruption({ run, inset }: { run: RunRecord; inset: boolean }) {
  const last = useLastInterruption(run.id)
  const cli = useCommandName()
  const now = useClock()
  if (!last) return null
  return (
    <Section title="Last interruption" inset={inset} action={<RelativeTime at={last.at} className="ml-auto text-muted" />}>
      <p className="text-ui-sm break-words text-text">{run.reason?.includes(last.reason) ? plainReason(run.reason) : last.reason}</p>
      {last.evidence && <p className="font-code text-ui-sm whitespace-pre-wrap text-muted [overflow-wrap:anywhere]">{last.evidence}</p>}
      {last.console_until && Date.parse(last.console_until) > now && (
        <>
          <p className="text-ui-xs text-muted">VM console available until {new Date(last.console_until).toLocaleString()}</p>
          <CopyableCommand command={`${cli} logs ${shellQuote(run.id)} --console`} wrap />
        </>
      )}
    </Section>
  )
}

/** `cardReason`: the words the Needs you card above shows, which Last reason does not repeat. */
function Facts({ run, agent, agentName, inset, covered, cardReason }: { run: RunRecord; agent: AgentTerminal; agentName: string; inset: boolean; covered: boolean; cardReason?: string }) {
  const last = useLastInterruption(run.id)
  const reason = run.reason && plainReason(run.reason)
  const showReason = reason && reason !== cardReason && !(last && run.reason?.includes(last.reason))
  const status = useStore((s) => s.roomStatus[run.id])
  const selfID = useStore((s) => s.info?.member.id)
  const controllerID = agent.localControl ? selfID : agent.leaseHolder
  const presence = usePresenceSummary(run, agent)
  const parks = useParks(run)
  const watching = status?.watchers.filter((id) => id !== controllerID) ?? []
  const login = runLoginName(run)
  const payer = useRunPayer(run)
  const autoAllow = autoAllowShown(run, useAutoAllowSupported())
  const placement = usePlacement(run)
  return (
    <Section id="details-people" title="Details" inset={inset} bare>
      <dl className="text-ui">
        <Row label="Status"><Status run={run} /></Row>
        <Row label="Owner"><Person id={run.member_id} /></Row>
        <Row label="Agent">
          <span className="inline-flex min-w-0 items-center gap-1.5">
            <AgentGlyph agent={run.harness} colored className="size-3.5 shrink-0" />
            <span className="min-w-0">{agentName} / {modeLabel[run.mode] ?? run.mode}</span>
          </span>
        </Row>
        {autoAllow && <AutoAllowStatus run={run} />}
        <Row label="Sandbox">{container(run, parks)}</Row>
        {placement && <Row label="Machine">{placementText(placement)}</Row>}
        {!machineAway(run) && <><Held run={run} /><SandboxUse run={run} active={!covered} /></>}
        {!machineAway(run) && run.sandbox?.disk && (run.sandbox.state === 'awake' || run.sandbox.state === 'asleep') && <SandboxSize disk={run.sandbox.disk} />}
        {run.account_member_id && run.account_member_id !== run.member_id && <Row label="Agent account"><Person id={run.account_member_id} /></Row>}
        {(login || payer) && <Row label="Login">{login || 'default'}{payer && <PerUseBadge className="ml-1.5" title={payer.title} />}</Row>}
        <Row label="In control">
          {controllerID ? <Person id={controllerID} /> : presence.unknown ? presence.short.name : 'Nobody'}
          {presence.stale && <span className="text-muted"> (last known)</span>}
        </Row>
        <Row label="Watching">
          {watching.length > 0
            ? <span className="flex flex-wrap gap-2">{watching.map((id) => <Person key={id} id={id} />)}</span>
            : 'Nobody else'}
        </Row>
        {run.linear_issue && run.linear_issue_url && <Row label="Linear"><RunLinearIssue run={run} details /></Row>}
        <Row label="Created"><RelativeTime at={run.created_at} /></Row>
        <Row label="Changed"><RelativeTime at={run.stateChangedAt} /></Row>
        {run.archived_at && <Row label="Archived"><RelativeTime at={run.archived_at} /></Row>}
        {run.reason && (showReason || run.warning) && <Row label={showReason ? 'Last reason' : 'Warning'}>{showReason && reason}<ReasonWarning warning={run.warning} className="mt-1" /></Row>}
        {run.task.trim() && <Row label="Task"><p className="max-h-48 overflow-y-auto whitespace-pre-wrap">{run.task}</p></Row>}
      </dl>
    </Section>
  )
}

function ConditionCard({ run, shown, agent, nav }: { run: RunRecord; shown: RunView[]; agent: AgentTerminal; nav: RunNavigation }) {
  const now = useClock()
  const condition = useStore((s) => needsYou(run, stateContextOf(s, now))?.id)
  const presented = useRunPresentation(run)
  // A phone's Details sheet covers the header, and with it the header's Resume.
  const resume = useResumeAction(run, false).action
  const mobile = useIsMobile()
  const action = usePrimaryAction(run, shown, agent, nav) ?? (mobile && !keptCheckout(run) ? resume : null)
  if (!condition) return null
  const lost = condition === 'conversation'
  const shell = agentNotRunning(run)
  const tone = stateTone[presented.state]
  return (
    <RequestCard
      tone={tone}
      title={lost ? (shell ? 'Agent not running' : 'Conversation not restored') : presented.reason}
      description={lost && shell && run.conversation_error}
      footer={action && (
        <RequestFooter>
          <RequestActions><RequestAction label={action.label} disabled={action.disabled} onClick={action.act} /></RequestActions>
        </RequestFooter>
      )}
    >
      {lost && !shell && run.conversation_error && (
        <div className="px-3.5 pb-3.5"><CodeBlock className="break-words whitespace-pre-wrap">{run.conversation_error}</CodeBlock></div>
      )}
    </RequestCard>
  )
}

export function RunDetails({ run, covered, shown, agent, agentName, room, nav, inset, noteFocus, onNoteFocused, notesWide, pullRequest }: {
  run: RunRecord
  /** Another panel hides Details, so it reads no live figures. */
  covered: boolean
  /** The views on screen beside Details. */
  shown: RunView[]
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
  pullRequest: RunPullRequest
}) {
  const requests = useRunRequests(run, agent.localControl)
  const waiting = requests.inputs.length + requests.sudo.length + requests.sessionRequests.length + requests.steers.length + requests.questions.length
  const now = useClock()
  const condition = useStore((s) => needsYou(run, stateContextOf(s, now))?.id)
  const presented = useRunPresentation(run)
  const showNeeds = waiting > 0 || (condition && condition !== 'checkout-kept')
  const interrupted = run.status === 'failed' || run.status === 'interrupted' || run.state === 'disconnected' || agentNotRunning(run)
  return (
    <div className="@container/details flex flex-col">
      {room.error && !room.errorFromComposer && (
        <div role="alert" className={cn('flex items-start gap-2 border-b border-seam py-2.5 text-ui-sm text-state-failed', inset && 'px-4')}>
          <span className="flex h-lh shrink-0 items-center"><CircleAlert aria-hidden className="size-3.5 shrink-0" /></span>
          <span className="min-w-0 flex-1 break-words">{room.error}</span>
          <Button size="sm" variant="ghost" onClick={room.clearError}>Dismiss</Button>
        </div>
      )}
      {showNeeds && (
        <Section id="details-needs-you" title="Needs you" count={waiting} inset={inset}>
          {waiting > 0
            ? <NeedsYouCards run={run} agent={agent} room={room} nav={nav} docked={shown.includes('session')} />
            : <ConditionCard run={run} shown={shown} agent={agent} nav={nav} />}
        </Section>
      )}
      {interrupted && <LastInterruption run={run} inset={inset} />}
      <Facts run={run} agent={agent} agentName={agentName} inset={inset} covered={covered} cardReason={waiting === 0 && condition && condition !== 'conversation' ? presented.reason : undefined} />
      <Notes run={run} room={room} nav={nav} inset={inset} covered={covered} focus={noteFocus} onFocused={onNoteFocused} wide={notesWide} />
      <WaitConditions run={run} inset={inset} />
      <RunBranches run={run} pullRequest={pullRequest} nav={nav} inset={inset} />
      <ChildRuns run={run} inset={inset} />
      <AgentMessages run={run} inset={inset} />
      <RunContext run={run} inset={inset} />
      {!interrupted && <LastInterruption run={run} inset={inset} />}
    </div>
  )
}
