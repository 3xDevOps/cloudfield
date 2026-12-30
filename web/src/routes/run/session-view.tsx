import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type * as React from 'react'
import { useShallow } from 'zustand/react/shallow'
import { VList, type CacheSnapshot, type VListHandle } from 'virtua'
import { ArrowDown } from '@/components/icons'
import { StreamField } from '@/components/stream-field'
import { useLanding } from '@/components/launch/launch-leave'
import { LaunchTrack, useCheckpoint } from '@/components/launch/launch-track'
import type { Tone } from '@/components/ui/status-dot'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Skeleton } from '@/components/ui/skeleton'
import { RelativeTime } from '@/components/ui/relative-time'
import { api } from '@/lib/api'
import { useRefuseStrayFileDrops } from '@/lib/file-drag'
import { prefersReducedMotion, useDelayed } from '@/lib/hooks'
import { memberName } from '@/lib/member-name'
import { flash } from '@/lib/motion'
import { backgroundReason, liveStateOf, runLabel, stateTone } from '@/lib/status'
import { RunFileLinks } from '@/routes/files/path-link'
import { branchLabel } from '@/lib/repos'
import type { RoomMessage } from '@/lib/types'
import { modeLabel } from '@/routes/run/agent-name'
import { FrameFocusContext } from '@/routes/run/agent-context'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { FinishBox } from '@/routes/run/finish-box'
import { ChangesNote } from '@/routes/run/changes-bar'
import { Composer } from '@/routes/run/composer'
import { useDraftTyped } from '@/routes/run/composer-state'
import { useComposerDrop } from '@/routes/run/composer-dropzone'
import type { RunNavigation } from '@/routes/run/header'
import { useMessageLanding } from '@/routes/run/note-landing'
import { GoneLine } from '@/routes/run/note-thread'
import type { RunRoom } from '@/routes/run/room'
import { RefusedCallout } from '@/routes/run/refused-callout'
import { SessionFailureCallout } from '@/routes/run/session-failure'
import { MachineCallout, machineAway } from '@/routes/run/machine-callout'
import { SleepNotice, useWake } from '@/routes/run/sleep-callout'
import { StallCallout } from '@/routes/run/stall-recovery'
import { RequestDock } from '@/routes/run/request-dock'
import { SessionShelf, SessionTray } from '@/routes/run/session-tray'
import { requestAnnouncement } from '@/routes/run/session-requests'
import { EnteringRow, rowGap, sessionColumn, TimelineRow, useArrivals, useFlatRows, useRowContext, type FlatRow, type OpenPolicy } from '@/routes/run/session-rows'
import { NotesRail, NotesStrip } from '@/routes/run/session-notes'
import type { RunShells } from '@/routes/run/shells'
import { useLiveLaunches } from '@/routes/run/subagent-cards'
import { TypingIndicator } from '@/routes/run/typing'
import { useUnwind } from '@/routes/run/unwind'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { agentMailVia } from '@/store/collaboration'
import { CoveredRoute } from '@/store/hooks'
import { messageScopeKey, useMessageList } from '@/store/messages'
import type { RunRecord } from '@/store/runs'
import { liveActivity, type SessionRow, type Turn } from '@/store/session-rows'
import { agentQueued, backgroundWait, deliveryOf, readSessionLog, roomFiles, roomImages, rowsForRun, type AcpSession } from '@/store/sessions'
import { loadOlderItems } from '@/store/session-stream'
import { foldUnwound, rowsWithUnwinds, unwindHiding, unwindsOf } from '@/store/session-unwind'
import { agentState, extrasSig, noAgents, turnExtras, withAgentRows, type AgentIndex } from '@/store/subagents'

const emptyRoom: RoomMessage[] = []
/** Sessions whose field has left, at the first keystroke or message: it does not come back. */
const fieldGone = new Set<string>()
const noRows: SessionRow[] = []
const emptyIDs: string[] = []
const bottomSlack = 24

/** Row heights each session's Chat last measured, with the rows they belong to: virtua matches a snapshot by index. */
const measured = new Map<string, { rows: string; cache: CacheSnapshot }>()

function rowSignature(flat: readonly { key: string }[], older: boolean): string {
  return `${older}\n${flat.map((item) => item.key).join('\n')}`
}

useStore.subscribe((state, previous) => {
  if (state.runs === previous.runs) return
  for (const runID of measured.keys()) if (!(runID in state.runs)) measured.delete(runID)
})
const historyViewports = 3
/** Pixels of rows mounted ahead of a scroll, so their pictures are read and take their height before they show. */
const readAhead = 2000
const userScrollWindow = 600
const scrollKeys = new Set(['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', 'Tab'])
const onControl = (target: EventTarget) => target instanceof Element && target.closest('button, input, textarea, select, [role="button"]') !== null
const sameMessageWindow = 120_000

function byTime(rows: SessionRow[], extra: SessionRow[]): SessionRow[] {
  if (extra.length === 0) return rows
  const out: SessionRow[] = []
  const sorted = [...extra].sort((a, b) => Date.parse(a.at) - Date.parse(b.at))
  let next = 0
  for (const row of rows) {
    while (next < sorted.length && Date.parse(sorted[next]!.at) < Date.parse(row.at)) out.push(sorted[next++]!)
    out.push(row)
  }
  return [...out, ...sorted.slice(next)]
}

/** The time before which a session's items are not loaded yet. A turn can
 * open with a late snapshot after a trim, so every held start counts. */
function historyFloor(turns: Turn[] | undefined, agentsFloor: number, more: boolean): number {
  if (!more) return -Infinity
  let floor = agentsFloor
  for (const turn of turns ?? []) {
    const first = turn.items[0]
    if (first) floor = Math.min(floor, Date.parse(first.time))
  }
  return floor
}

function agentsFloor(agents: AgentIndex): number {
  let floor = Infinity
  for (const agent of Object.values(agents.agents)) {
    const first = agent.items[0]
    if (first) floor = Math.min(floor, Date.parse(first.time))
  }
  return floor
}

function withSteers(rows: SessionRow[], room: RoomMessage[], floor: number): SessionRow[] {
  const steers = room.filter((m) => m.kind === 'steer_request')
  const partial = floor > -Infinity
  const used = new Set<string>()
  const matched = rows.map((row) => {
    if (row.kind !== 'user') return row
    const imageMessageID = row.images?.[0]?.messageID
    const sameImageMessage = imageMessageID !== undefined && row.images!.every((image) => image.messageID === imageMessageID)
    // A cancelled message never reached the agent, so no prompt of its is this row.
    const sameText = (m: RoomMessage) => !used.has(m.id) && m.state !== 'cancelled' && (m.attachments ?? []).join('\n') === (row.files ?? []).join('\n') && m.body.trim() === row.body.trim() &&
      Date.parse(m.created_at) <= Date.parse(row.at) + sameMessageWindow
    // The oldest copy of a repeated prompt may belong to a row that is not loaded,
    // so a delivered copy sent within the loaded items, before this row, comes first.
    const loadedCopy = (m: RoomMessage) => sameText(m) && deliveryOf(m).delivery === 'Sent' &&
      Date.parse(m.created_at) >= floor && Date.parse(m.created_at) <= Date.parse(row.at)
    const steer = imageMessageID
      ? sameImageMessage && steers.find((m) => m.id === imageMessageID)
      : (partial ? steers.find(loadedCopy) : undefined) ?? steers.find(sameText)
    const messageID = steer ? steer.id : sameImageMessage ? imageMessageID : undefined
    if (messageID) {
      if (used.has(messageID)) return null
      used.add(messageID)
    }
    if (!steer) return messageID ? { ...row, id: messageID, itemID: row.id } : row
    return { ...row, id: steer.id, itemID: row.id, body: steer.body, mentions: steer.mentions, images: roomImages(steer) ?? row.images, files: roomFiles(steer) ?? row.files, authorID: steer.actor_id, via: steer.via, ...deliveryOf(steer) }
  }).filter((row): row is SessionRow => row !== null)
  // A message its author took back leaves; one the server cancelled stays, with why.
  const cancelledWithWhy = (m: RoomMessage) => m.state === 'cancelled' && !!m.failure && m.via !== agentMailVia
  const waiting = steers
    .filter((m) => !used.has(m.id) && (m.state !== 'cancelled' || cancelledWithWhy(m)) &&
      (Date.parse(m.created_at) >= floor || m.state === 'queued' || agentQueued(m) || cancelledWithWhy(m)))
    .map((m): SessionRow => ({ kind: 'user', id: m.id, at: m.created_at, body: m.body, mentions: m.mentions, images: roomImages(m), files: roomFiles(m), authorID: m.actor_id, via: m.via, ...deliveryOf(m) }))
  return byTime(matched, waiting)
}

export function enhancedRows(turns: Turn[] | undefined, streaming: boolean, extras: ReturnType<typeof turnExtras>, wait: { label: string; at: string; tone: Tone } | null): SessionRow[] {
  if (!turns) return []
  const unwinds = unwindsOf(turns)
  const held = new Set(turns.map((turn) => turn.turn))
  const lost = [...extras].flatMap(([turn, { orphans }]): SessionRow[] => (!held.has(turn)
    ? [{ kind: 'subagents', id: `orphans:${turn}`, ...orphans }]
    : []))
  const rows = byTime(turns.flatMap((turn) => withAgentRows(rowsWithUnwinds(turn, unwinds), turn.turn, extras)), lost)
  const open = turns.at(-1)
  const live = streaming ? liveActivity(open) : null
  // The open turn's last block carries the live state in its header; a turn without one yet keeps the live row.
  const current = streaming ? rows.map((row) => row.kind === 'steps' && row.current).lastIndexOf(true) : -1
  const block = rows[current]
  if (block?.kind === 'steps') rows[current] = { ...block, live: live ?? { label: 'Working', tone: 'working' } }
  else if (live) rows.push({ kind: 'live', id: 'live', at: open!.items.at(-1)!.time, ...live })
  else if (wait) rows.push({ kind: 'live', id: 'live', at: open?.items.at(-1)?.time ?? wait.at, label: wait.label, tone: wait.tone })
  return rows
}

function useRows(run: RunRecord, enhanced: boolean, showMessages: boolean): { rows: SessionRow[]; all: SessionRow[]; session?: AcpSession; missingRoomImages: boolean } {
  const session = useStore((s) => (enhanced ? s.acpSessions[run.id] : undefined))
  const turns = session?.turns
  const more = session?.more ?? false
  const streaming = session?.live ?? false
  const tasks = run.status === 'running' ? backgroundWait(run, session) : null
  const waitLabel = tasks ? backgroundReason(tasks) : undefined
  const lastActivity = session?.state?.last_activity ?? ''
  const agentFloor = useStore((s) => agentsFloor(s.acpSessions[run.id]?.agents ?? noAgents))
  const oldestSeq = session?.oldestSeq ?? 0
  const agentsSig = useStore((s) => extrasSig(s.acpSessions[run.id]?.agents ?? noAgents, oldestSeq))
  const extras = useMemo(() => turnExtras(useStore.getState().acpSessions[run.id]?.agents ?? noAgents, oldestSeq), [agentsSig, oldestSeq, run.id])
  const events = useStore((s) => (enhanced ? undefined : s.sessionLogs[run.id]?.events))
  const room = useStore((s) => s.roomMessages[run.id] ?? emptyRoom)
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const paused = useStore((s) => s.pausedRuns[run.id] ?? run.paused ?? false)
  const messageIDs = useStore((s) => s.messageLists[messageScopeKey({ kind: 'run', workspaceID: run.workspace_id, runID: run.id })]?.ids ?? emptyIDs)
  const messages = useStore(useShallow((s) => messageIDs.map((id) => s.runMessages[id]!)))
  const expanded = useStore((s) => s.expandedRows[run.id])
  const all = useMemo(() => {
    const wait = waitLabel === undefined ? null : { label: waitLabel, at: lastActivity, tone: stateTone[liveStateOf(run.status as 'running', run.state)] }
    const floor = historyFloor(turns, agentFloor, more)
    const base = enhanced
      ? withSteers(enhancedRows(turns, streaming, extras, wait), room, floor)
      : rowsForRun({ run, events: events ?? [], room, paused, memberName: (id) => memberName({ members, mergedInto }, id) })
    if (!showMessages) return base
    const reported = messages.some((m) => m.kind === 'report')
    const mail = messages.filter((m) => Date.parse(m.created_at) >= floor)
    return byTime(reported ? base.filter((row) => row.kind !== 'event' || !row.report) : base, mail.map((m) => ({ kind: 'agent-message', id: `mail:${m.id}`, at: m.created_at, messageID: m.id })))
  }, [enhanced, turns, more, streaming, waitLabel, lastActivity, agentFloor, extras, room, run, events, members, mergedInto, messages, showMessages, paused])
  const rows = useMemo(() => foldUnwound(all, expanded), [all, expanded])
  const roomIDs = new Set(room.map((m) => m.id))
  const missingRoomImages = enhanced && rows.some((row) => row.kind === 'user' && row.images?.some((image) => !roomIDs.has(image.messageID)))
  return { rows, all, session, missingRoomImages }
}

function useAnnouncement(run: RunRecord, rows: SessionRow[], session: AcpSession | undefined, agentName: string): string {
  const [text, setText] = useState('')
  const ended = [...rows].reverse().find((row) => row.kind === 'finished' || row.kind === 'unwound' || (row.kind === 'assistant' && row.outcome !== undefined))
  const finished = ended?.kind === 'assistant' ? ended.outcome : ended
  const pending = session?.pending.at(-1)
  const seen = useRef({ finished: finished?.id, pending: pending?.id, status: run.status })
  useEffect(() => {
    const prior = seen.current
    seen.current = { finished: finished?.id, pending: pending?.id, status: run.status }
    if (pending && pending.id !== prior.pending) setText(requestAnnouncement(useStore.getState().acpSessions[run.id], pending, agentName))
    else if (finished?.kind === 'finished' && finished.id !== prior.finished) setText(`The agent’s turn ended: ${finished.text}`)
    else if (finished?.kind === 'unwound' && finished.id !== prior.finished) setText('The conversation went back to an earlier message.')
    else if (run.status !== prior.status) setText(`Session is now ${run.status.replace('-', ' ')}`)
  }, [finished, pending, run.status, run.id, agentName])
  return text
}

/** An empty conversation: the session's facts, or the checkpoint its first start is at (`checkpoint`) in their place. */
function SessionWelcome({ run, agentName, checkpoint }: { run: RunRecord; agentName: string; checkpoint: number | null }) {
  const branch = branchLabel(run)
  const workspace = useStore((s) => s.workspaces[run.workspace_id]?.name ?? run.workspace_id)
  const owner = useStore((s) => memberName(s, run.member_id))
  const started = checkpoint === null
  return (
    <section aria-label="Session overview" className="flex min-h-0 flex-1 overflow-y-auto px-4 pt-6 pb-[calc(var(--composer-height)+1.5rem)] [scrollbar-gutter:stable_both-edges]">
      <div className={cn('field-plate m-auto flex w-full min-w-0 flex-col items-center gap-6', started ? 'max-w-sm' : 'max-w-120')}>
        {started && (
          <div
            aria-hidden="true"
            className="h-36 max-h-[24vh] w-52 shrink-0 bg-text/(--tone-soft)"
            style={{ mask: 'url(/cloudfield-mark.svg) center / contain no-repeat' }}
          />
        )}
        <h2 className="line-clamp-3 max-w-full text-center text-title break-words text-muted">{runLabel(run)}</h2>
        {started ? (
          <dl className="flex w-full min-w-0 flex-col gap-2 text-center text-ui-sm text-muted">
            <div className="flex flex-wrap justify-center gap-x-2"><dt>Workspace</dt><dd className="min-w-0 break-words">{workspace}</dd></div>
            <div className="flex flex-wrap justify-center gap-x-2"><dt>Agent</dt><dd className="min-w-0 break-words">{agentName} / {modeLabel[run.mode] ?? run.mode}</dd></div>
            {branch && <div className="flex flex-wrap justify-center gap-x-2"><dt>Branch</dt><dd className="min-w-0 font-code break-all">{branch}</dd></div>}
            <div className="flex flex-wrap justify-center gap-x-2"><dt>Owner</dt><dd className="min-w-0 break-words">{owner}</dd></div>
            <div className="flex flex-wrap justify-center gap-x-2"><dt>Created</dt><dd><RelativeTime at={run.created_at} /></dd></div>
          </dl>
        ) : <LaunchTrack id={run.id} at={checkpoint} agent={{ glyph: run.harness, name: agentName }} className="w-full" />}
      </div>
    </section>
  )
}

/** About where a text box's caret is, from `own`'s top left: on its line, after the text before it. */
function caretIn(box: HTMLTextAreaElement | null | undefined, own: DOMRect): [number, number] {
  if (!box) return [own.width / 2, own.height]
  const rect = box.getBoundingClientRect()
  const style = getComputedStyle(box)
  const size = Number.parseFloat(style.fontSize)
  const line = Number.parseFloat(style.lineHeight) || size * 1.4
  const before = box.value.slice(0, box.selectionEnd).split('\n')
  // shortcut: a glyph is taken as half the font size wide; measure the text if the ripple ever needs to start on the exact pixel.
  const x = Math.min(rect.right - Number.parseFloat(style.paddingRight), rect.left + Number.parseFloat(style.paddingLeft) + before.at(-1)!.length * size * 0.5)
  const y = Math.min(rect.bottom, rect.top + Number.parseFloat(style.paddingTop) + (before.length - 0.5) * line - box.scrollTop)
  return [x - own.left, y - own.top]
}

/** The field behind an empty Enhanced conversation, until the first keystroke or message. Its own component, so a keystroke renders only it. */
function EmptyField({ runID, empty, entering, view }: { runID: string; empty: boolean; entering: boolean; view: React.RefObject<HTMLDivElement | null> }) {
  const typed = useDraftTyped(runID)
  const on = empty && !typed && !fieldGone.has(runID)
  const [field, setField] = useState<'on' | 'leaving' | 'gone' | null>(null)
  if (on && field === null) setField('on')
  else if (!on && field === 'on') setField('leaving')
  useEffect(() => {
    if (field === 'leaving') fieldGone.add(runID)
  }, [field, runID])
  const composer = () => view.current?.querySelector<HTMLElement>('[data-slot=composer]') ?? null
  // It ripples out from the caret, where the first letter landed or a first message's reply will be typed.
  const [ripple] = useState(() => ({ ripple: (own: DOMRect) => caretIn(composer()?.querySelector('textarea'), own) }))
  // Launched from New session, whose current has just surged past: it waits for the hand-off, then shows at rest.
  const landing = useLanding(runID)
  if ((field !== 'on' && field !== 'leaving') || landing === 'landing') return null
  return <StreamField around={composer} strength="calm" enter={entering && !landing} leave={field === 'leaving' ? ripple : undefined} onGone={() => setField('gone')} />
}

const replyLines = ['w-full', 'w-11/12', 'w-4/5', 'w-2/3']

// On canvas a skeleton shows mostly through its sweep, which reduced motion stops.
const bar = 'motion-reduce:bg-hover-chrome'

/** A person's message, then the agent's turn under its name, as the chat draws them. */
function LoadingChat() {
  return (
    <div role="status" className={cn(sessionColumn, 'flex min-h-0 flex-1 flex-col justify-end gap-6 overflow-hidden pb-4 [scrollbar-gutter:stable]')}>
      <span className="sr-only">Loading the conversation…</span>
      {[0, 1, 2].map((exchange) => (
        <div key={exchange} className="flex shrink-0 flex-col gap-2.5">
          <Skeleton className={cn(bar, 'ml-auto h-10 w-3/5 rounded-dialog rounded-br-chip')} />
          <div className="flex h-5 items-center gap-1.75">
            <Skeleton className={cn(bar, 'size-3.5 rounded-full')} />
            <Skeleton className={cn(bar, 'h-2.5 w-24 rounded-full')} />
          </div>
          <div className="flex flex-col">
            {replyLines.map((width, line) => (
              <div key={line} className="flex h-5.5 items-center"><Skeleton className={cn(bar, 'h-2.5 rounded-full', width)} /></div>
            ))}
          </div>
        </div>
      ))}
    </div>
  )
}

/**
 * Under the notices the shelf runs the box's whole width. Where nothing stands between them, its square top edge is the
 * hairline after the last notice, and the notices stop there instead of tucking behind it, which would draw the side ring twice.
 */
const joinedShelf = cn(
  'has-[[data-slot=session-notices]>div:not(:empty)]:[&_[data-slot=composer-shelf]]:w-full',
  'has-[[data-slot=session-notices]>div:not(:empty)]:[&_[data-slot=composer-frame]>:first-child_[data-slot=composer-shelf]]:rounded-t-none',
  'has-[[data-slot=composer-frame]>:first-child_[data-slot=composer-shelf]:not(:empty)]:[&_[data-slot=session-notices]]:mb-0!',
  'has-[[data-slot=composer-frame]>:first-child_[data-slot=composer-shelf]:not(:empty)]:[&_[data-slot=session-notices]]:pb-0!',
)

/** What needs saying above the composer: a row each on one surface, the pressing first, that the shelf or the box continues. */
function SessionNotices({ children }: { children: React.ReactNode }) {
  // A detail that opens above its row would push the row, and the actions beside it, past the end of a full stack.
  const keepInView = (event: React.MouseEvent) => {
    const row = (event.target as Element).closest('[aria-expanded]')
    if (row) requestAnimationFrame(() => row.scrollIntoView({ block: 'nearest' }))
  }
  return (
    <div className={sessionColumn}>
      <div data-slot="session-notices" className="pointer-events-auto max-h-[45dvh] origin-bottom overflow-y-auto rounded-t-composer bg-soft ring-seam transition-transform duration-150 ease-standard motion-reduce:transition-none has-[>div:empty]:scale-y-0 has-[>div:not(:empty)]:-mb-3.5 has-[>div:not(:empty)]:pb-3.5 has-[>div:not(:empty)]:ring-1">
        <div onClick={keepInView} className="flex flex-col divide-y divide-seam [&_[aria-expanded]]:scroll-my-3 [&_[data-slot=callout]]:rounded-none [&_[data-slot=callout]]:bg-transparent [&_[data-slot=callout]]:pr-1.5 [&_[data-slot=callout]]:pl-3 coarse:[&_[data-slot=callout]]:pl-4 [&_[data-slot=callout]]:shadow-none [&_[data-slot=callout]]:ring-0 [&_[aria-label=Finish]]:rounded-none [&_[aria-label=Finish]]:border-0 [&_[aria-label=Finish]]:bg-transparent [&_[aria-label=Finish]]:pr-1.5 [&_[aria-label=Finish]]:pl-3 coarse:[&_[aria-label=Finish]]:pl-4">
          {children}
        </div>
      </div>
    </div>
  )
}

export function SessionView({ run, agent, agentName, room, nav, active, covered, textarea, focusComposer, onComposing, shells, switchable, notesWide, changesBeside, entering, repo }: {
  run: RunRecord
  agent: AgentTerminal
  agentName: string
  room: RunRoom
  nav: RunNavigation
  active: boolean
  /** Panels hide all of Chat. */
  covered: boolean
  textarea: React.RefObject<HTMLTextAreaElement | null>
  focusComposer: boolean
  onComposing: (composing: boolean) => void
  shells: RunShells
  switchable: boolean
  /** Whether the Chat pane is wide enough for the sticky rail instead of the notes strip. */
  notesWide: boolean
  /** The Changes panel is open beside Chat in this tile: it is the changes bar's expanded form, so the bar gives way to it. */
  changesBeside: boolean
  /** Opened for the first time in this window: its field arrives, and its first messages rise as they land. */
  entering: boolean
  /** The primary repo's checkout, which the tray's branch names. */
  repo: { checkout: string; base: string }
}) {
  useRefuseStrayFileDrops()
  const tileFocused = useContext(FrameFocusContext)
  const underLaunch = useContext(CoveredRoute) !== null
  const enhanced = run.acp === true
  const showMessages = useStore((s) => !s.hiddenAgentMessages[run.id])
  const { rows, all, session, missingRoomImages } = useRows(run, enhanced, showMessages)
  // Until the stream's first replay lands there is nothing to place the people's messages against. A stream opened before
  // its agent started reconnects once the agent is up, which can be after the session's first turn.
  const firstLoad = enhanced && !run.switching && !session?.seq && !session?.state && (!session || session.stream === 'connecting' || session.stream === 'reconnecting')
  const loaded = useRef(false)
  if (!firstLoad) loaded.current = true
  const loading = firstLoad && !loaded.current
  const skeleton = useDelayed(loading)
  const expanded = useStore((s) => s.expandedRows[run.id])
  const log = useStore((s) => (enhanced ? undefined : s.sessionLogs[run.id]))
  const roomError = useStore((s) => s.roomError[run.id])
  const roomLoading = useStore((s) => s.roomLoading[run.id] === true)
  const olderRoom = useStore((s) => {
    const page = s.roomPagination[run.id]
    return Boolean(page?.initialized && !page.exhausted && s.roomNextBefore[run.id] !== undefined)
  })
  const older = olderRoom || (enhanced && Boolean(session?.more))
  useLiveLaunches(run.id, enhanced)
  useEffect(() => {
    if (missingRoomImages && olderRoom && !roomLoading && !roomError) void room.loadOlder()
  }, [missingRoomImages, olderRoom, roomLoading, roomError, room.loadOlder])
  const list = useRef<VListHandle>(null)
  const pinned = useRef(true)
  const [following, setFollowing] = useState(true)
  /** Whether the end is in view, which a jump to a message near it leaves so. */
  const [atEnd, setAtEnd] = useState(true)
  const pin = (value: boolean) => {
    pinned.current = value
    setFollowing(value)
  }
  const agents = session?.agents
  const policy = useCallback<OpenPolicy>((row) => row.current || row.agents.some((id) => {
    const agent = agents?.agents[id]
    return agent !== undefined && agentState(agent) === 'running'
  }), [agents])
  const [focused, setFocused] = useState<string | null>(null)
  const flat = useFlatRows(loading ? noRows : rows, expanded, following, focused, policy)
  // A conversation seen empty, or opened new, has its first messages rise in.
  const seenEmpty = useRef(entering)
  const arrivals = useArrivals(flat, expanded, seenEmpty.current)
  useLayoutEffect(() => {
    if (!loading && flat.length === 0) seenEmpty.current = true
  })
  const lastInput = useRef(-Infinity)
  const viewport = useRef<HTMLDivElement>(null)
  /** Earlier items are read until the message to land on is among them, with the list held at its top. */
  const seeking = useRef(false)
  const seek = (read: () => Promise<void>) => {
    seeking.current = true
    pin(false)
    list.current?.scrollToIndex(0)
    void read()
  }
  const landing = useMessageLanding(run.id, active && tileFocused && !covered && !loading, room, () => seek(room.loadOlder), true)
  if (landing.id === undefined) seeking.current = false
  const previous = useRef({ flat, older })
  const before = previous.current
  let shift = false
  let anchor: { index: number; offset: number } | undefined
  const handle = list.current
  if (handle && before.flat.length > 0 && (older !== before.older || flat[0]?.key !== before.flat[0]!.key)) {
    const placeholder = Number(before.older)
    // A page of history can merge into the first loaded row and change its key, so rows are matched from the end.
    let kept = 0
    while (kept < flat.length && kept < before.flat.length &&
      flat[flat.length - 1 - kept]!.key === before.flat[before.flat.length - 1 - kept]!.key) kept++
    const top = Math.max(0, handle.findItemIndex(handle.scrollOffset) - placeholder)
    // shift keeps the distance from the end, which moves with any row that resizes below the reader, so a row they see is restored too.
    shift = before.flat.length - kept <= top + 1
    if (seeking.current) anchor = { index: 0, offset: 0 }
    else if (!pinned.current) {
      const last = handle.findItemIndex(handle.scrollOffset + handle.viewportSize) - placeholder
      for (let row = top; row <= last && !anchor; row++) {
        const next = flat.findIndex((item) => item.key === before.flat[row]!.key)
        if (next >= 0) anchor = { index: next + Number(older), offset: handle.scrollOffset - handle.getItemOffset(row + placeholder) }
      }
    }
  }
  useLayoutEffect(() => {
    previous.current = { flat, older }
    if (anchor) list.current?.scrollToIndex(anchor.index, { align: 'start', offset: anchor.offset })
  })
  const [cache] = useState(() => {
    const kept = measured.get(run.id)
    return kept?.rows === rowSignature(flat, older) ? kept.cache : undefined
  })
  useLayoutEffect(() => {
    const handle = list.current
    if (!handle) return
    return () => {
      if (run.id in useStore.getState().runs) measured.set(run.id, { rows: rowSignature(previous.current.flat, previous.current.older), cache: handle.cache })
    }
  }, [run.id])
  const announcement = useAnnouncement(run, rows, session, agentName)

  const unwind = useUnwind(run, agent, nav, rows)
  const ctx = useRowContext(run, agent, nav, room, unwind.row)

  const count = flat.length + (older ? 1 : 0)
  const reached = useCheckpoint(run)
  const checkpoint = enhanced && count === 0 ? reached : null
  const jumpToLatest = () => {
    pin(true)
    list.current?.scrollToIndex(count - 1, { align: 'end', smooth: !prefersReducedMotion() })
    viewport.current?.focus({ preventScroll: true })
  }
  const focusedIndex = focused === null ? -1 : flat.findIndex((item) => item.key === focused)
  /**
   * Set while a jump's message has not been scrolled away from, to the time of the newest row it landed among. Near the
   * end of a running turn the list stays there: the reply does not push the message away.
   */
  const landed = useRef<number>(undefined)
  const scrolled = () => performance.now() - lastInput.current < userScrollWindow
  const markInput = () => {
    lastInput.current = performance.now()
  }
  // Pressing a control opens a block, and measuring its rows moves the offset: that is not the person scrolling.
  const markScrollKey = (event: React.KeyboardEvent) => {
    if (scrollKeys.has(event.key) || (event.key === ' ' && !onControl(event.target))) markInput()
  }
  const markPointer = (event: React.PointerEvent) => {
    if (!onControl(event.target)) markInput()
  }
  const endShows = () => list.current !== null && list.current.scrollOffset + list.current.viewportSize >= list.current.scrollSize - bottomSlack
  const follow = useRef<(grown?: boolean) => void>(() => {})
  follow.current = (grown = false) => {
    if (!pinned.current) return setAtEnd(endShows())
    if (!active || count === 0) return
    if (grown) list.current?.scrollTo(list.current.scrollSize)
    else list.current?.scrollToIndex(count - 1, { align: 'end' })
  }
  useLayoutEffect(() => follow.current(), [active, count])
  const reveal = useStore((s) => (active && !loading ? s.sessionReveal[run.id] : undefined))
  const target = landing.id ?? reveal
  const targetIndex = target === undefined ? -1 : flat.findIndex((item) => item.key === target || (item.kind === 'row' && item.row.kind === 'user' && item.row.itemID === target))
  const turnRunning = session?.state?.turn_in_flight === true
  useLayoutEffect(() => {
    if (targetIndex !== -1) {
      pin(false)
      list.current!.scrollToIndex(targetIndex + Number(older), { align: 'center' })
    } else if (reveal) useStore.getState().revealSessionRow(run.id, undefined)
  }, [targetIndex, older, reveal, run.id])
  const land = useRef<(row: HTMLElement) => void>(() => {})
  land.current = (row) => {
    if (targetIndex === -1) return
    // virtua hides a row until it has measured it, and a hidden one takes no focus.
    if (getComputedStyle(row).visibility === 'hidden') return void requestAnimationFrame(() => land.current(row))
    const handle = list.current!
    const box = footer.current!.offsetHeight
    const item = flat[targetIndex]!
    /** The person's own press on Show, which keeps its focus while the removed messages open below it. */
    const opened = item.kind === 'row' && item.row.kind === 'unwound'
    // A chat that shows whole has no latest to jump to.
    pin(!opened && !turnRunning && handle.scrollSize <= handle.viewportSize)
    landed.current = Math.max(...rows.map((each) => Date.parse(each.at)))
    lastInput.current = -Infinity
    handle.scrollToIndex(targetIndex + Number(older), row.offsetHeight < handle.viewportSize - box ? { align: 'center', offset: box / 2 } : { align: 'start' })
    if (!opened) {
      row.tabIndex = -1
      row.focus({ preventScroll: true })
      flash(row.querySelector('[data-slot=message-flash]') ?? row)
    }
    useStore.getState().revealSessionRow(run.id, undefined)
    landing.settle()
  }
  const landOn = useCallback((row: HTMLElement) => land.current(row), [])
  // The person's own reply takes them back to the end, where it and the answer to it show.
  const newestOwn = useStore((s) => s.roomMessages[run.id]?.filter((m) => m.kind === 'steer_request' && m.actor_id === s.info?.member.id && !m.via).at(-1)?.created_at)
  useLayoutEffect(() => {
    if (landed.current === undefined || newestOwn === undefined || Date.parse(newestOwn) <= landed.current) return
    landed.current = undefined
    pin(true)
    follow.current()
  }, [newestOwn])
  useEffect(() => {
    if (!landing.gone) return
    pin(true)
    follow.current()
  }, [landing.gone])
  useEffect(() => {
    const node = viewport.current
    if (!node) return
    // virtua sizes this to its rows, so it grows while a streamed reply grows its row without adding one.
    const content = node.querySelector('[role="log"]')?.firstElementChild
    let frame = 0
    const observer = new ResizeObserver((entries) => {
      for (const entry of entries) {
        if (entry.target === content) follow.current(true)
        else {
          cancelAnimationFrame(frame)
          frame = requestAnimationFrame(() => follow.current())
        }
      }
    })
    observer.observe(node)
    if (content) observer.observe(content)
    return () => {
      observer.disconnect()
      cancelAnimationFrame(frame)
    }
  }, [])

  const live = useStore((s) => s.connection === 'live')
  useEffect(() => {
    if (live && !enhanced) void readSessionLog(useStore, api, run)
  }, [live, enhanced, run.id, run.workspace_id])
  useMessageList(useStore, api, { kind: 'run', workspaceID: run.workspace_id, runID: run.id })

  const pendingCount = session?.pending.length ?? 0
  const hadPending = useRef(false)
  useEffect(() => {
    if (pendingCount === 0 && hadPending.current && active && tileFocused && document.activeElement === document.body) textarea.current?.focus()
    hadPending.current = pendingCount > 0
  }, [pendingCount, active, tileFocused, textarea])

  const fetchOlder = () => {
    if (enhanced && session?.more) void loadOlderItems(useStore, api, run.id)
    if (olderRoom) void room.loadOlder()
  }
  const loadOlder = () => {
    pin(false)
    fetchOlder()
  }
  const loadingOlder = roomLoading || (enhanced && Boolean(session?.olderLoading))
  const olderError = enhanced ? session?.olderError : undefined
  // The message is here and its row is not: an unwind folded it away, or it is in a part of the agent's log not read yet.
  useEffect(() => {
    if (!landing.here || targetIndex !== -1) return
    const unwound = unwindHiding(all, landing.id!)
    if (unwound) return useStore.getState().setSessionRow(run.id, unwound, true)
    if (loadingOlder || olderError || roomError) return
    if (enhanced && session?.more) seek(() => loadOlderItems(useStore, api, run.id))
    else landing.miss()
  }, [landing.id, landing.here, targetIndex, all, loadingOlder, olderError, roomError, session?.more])
  const notices = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (landing.id !== undefined && (olderError || roomError)) notices.current!.focus()
  }, [landing.id, olderError, roomError])
  const loadEarlier = () => {
    const handle = list.current
    if (!active || !enhanced || !older || loadingOlder || olderError || roomError || !handle || handle.viewportSize === 0) return
    if (handle.scrollOffset <= historyViewports * handle.viewportSize && (!pinned.current || handle.scrollSize <= handle.viewportSize + bottomSlack)) fetchOlder()
  }
  useEffect(() => {
    const frame = requestAnimationFrame(loadEarlier)
    return () => cancelAnimationFrame(frame)
  }, [active, enhanced, older, loadingOlder, olderError, roomError, flat])

  const dock = enhanced && session && (
    <RequestDock
      key={run.id}
      run={run}
      requests={session.pending}
      caughtUp={session.stream !== 'connecting' && session.seq >= session.stateSeq}
      agent={agent}
      className="max-md:max-h-[70dvh]"
    />
  )
  const wake = useWake(run)
  const drop = useComposerDrop()
  const view = useRef<HTMLDivElement>(null)

  const footer = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const pane = view.current
    const box = footer.current
    if (!pane || !box) return
    const measure = () => pane.style.setProperty('--composer-height', box.offsetHeight + 'px')
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(box)
    return () => observer.disconnect()
  }, [])

  // The log's first row is the view's top unless a notice sits above it.
  return (
    <div ref={view} className="@container/chat relative isolate flex h-full min-h-0 flex-col" {...drop.handlers}>
      <EmptyField runID={run.id} empty={enhanced && (checkpoint !== null || !loading) && count === 0} entering={entering} view={view} />
      {session?.truncatedBefore && (
        <div className={cn(sessionColumn, 'shrink-0 pt-2')}>
          <Callout tone="warning" role="status">
            Earlier Enhanced history has expired. Retained items and the current conversation remain available.
          </Callout>
        </div>
      )}
      <div
        ref={viewport}
        tabIndex={-1}
        className="relative flex min-h-0 flex-1 flex-col outline-none"
        onWheelCapture={markInput}
        onTouchMoveCapture={markInput}
        onKeyDownCapture={markScrollKey}
        onPointerDownCapture={markPointer}
      >
        {(log?.error || roomError || olderError || landing.gone) && (
          // A press on Retry, or a key on the way to it, does not give the jump up that it goes on with.
          <div ref={notices} tabIndex={-1} data-landing-retry="" className={cn(sessionColumn, 'pt-3 outline-none')}>
            <div className="flex flex-col gap-2 border-b border-seam pb-2">
              {log?.error && (
                <Callout tone="failed" title="The conversation history could not be read" actions={<Button size="sm" variant="secondary" onClick={() => void readSessionLog(useStore, api, run)}>Retry</Button>}>
                  {log.error}
                </Callout>
              )}
              {olderError && (
                <Callout tone="failed" title="Earlier items could not be read" actions={<Button size="sm" variant="secondary" onClick={loadOlder}>Retry</Button>}>
                  {olderError}
                </Callout>
              )}
              {roomError && (
                <Callout tone="failed" title="Messages could not be read" actions={<Button size="sm" variant="secondary" onClick={() => void room.refresh()}>Retry</Button>}>
                  {roomError}
                </Callout>
              )}
              {landing.gone && <GoneLine what="message" onDismiss={landing.dismiss} />}
            </div>
          </div>
        )}
        {enhanced && count === 0 && (checkpoint !== null || !loading)
          ? <SessionWelcome run={run} agentName={agentName} checkpoint={checkpoint} />
          : loading && skeleton && <LoadingChat />}
        <VList
          ref={list}
          cache={cache}
          role="log"
          aria-live="off"
          aria-label="Chat"
          className="min-h-0 flex-1 scroll-pb-[calc(var(--composer-height)+1rem)] [mask-image:linear-gradient(black_calc(100%_-_var(--composer-height)_-_1rem),transparent_calc(100%_-_var(--composer-height)))]"
          style={loading || (enhanced && count === 0) ? { display: 'none' } : undefined}
          data={older ? [null, ...flat] : flat}
          shift={shift}
          bufferSize={readAhead}
          // virtua looks no rows ahead while it estimates row sizes, and without this it starts again from kept ones.
          itemSize={cache && 40}
          keepMounted={[focusedIndex, targetIndex].filter((index) => index >= 0).map((index) => index + Number(older))}
          onScroll={() => {
            const end = endShows()
            setAtEnd(end)
            if (scrolled()) landed.current = undefined
            // Only the person's own scrolling unpins; resizes and row measurements move the offset too.
            if (end) {
              if (!pinned.current && !(landed.current !== undefined && turnRunning)) pin(true)
            } else if (pinned.current && scrolled()) pin(false)
            loadEarlier()
          }}
          onResize={loadEarlier}
        >
          {(item: FlatRow | null, index: number) => item === null ? (
            <div key="older" className={cn(sessionColumn, 'flex justify-center pt-4')}>
              {enhanced ? (
                <span role="status" className="flex h-7 items-center text-ui-sm text-muted">
                  {loadingOlder ? 'Loading earlier…' : ''}
                </span>
              ) : (
                <Button size="sm" variant="ghost" disabled={loadingOlder} onClick={loadOlder}>
                  {loadingOlder ? 'Loading…' : 'Show older messages'}
                </Button>
              )}
            </div>
          ) : (
            <EnteringRow
              key={item.key}
              itemKey={item.key}
              arrivals={arrivals}
              land={index - Number(older) === targetIndex ? landOn : undefined}
              data-slot={index === 0 && !older ? 'first-message' : undefined}
              role="article"
              aria-posinset={index + (older ? 0 : 1)}
              aria-setsize={flat.length}
              onFocus={(event) => {
                setFocused(item.key)
                const target = event.target
                if (target.matches(':focus-visible')) target.scrollIntoView({ block: 'nearest', inline: 'nearest' })
              }}
              onBlur={(event) => {
                if (!event.currentTarget.contains(event.relatedTarget)) setFocused(null)
              }}
              className={cn(sessionColumn, 'min-w-0 overflow-x-clip', rowGap(item), item.unwound && 'opacity-75', index === count - 1 && 'pb-[calc(var(--composer-height)+1rem)]', index === 0 && 'pt-6.5')}
            >
              <RunFileLinks run={run}>
                <TimelineRow item={item} ctx={ctx} />
              </RunFileLinks>
            </EnteringRow>
          )}
        </VList>
        {notesWide && <NotesRail run={run} room={room} />}
        {/* Over the thread's end, out of the layout: a row of its own would resize the log each time it came and went. */}
        {!following && !atEnd && count > 0 && !loading && (
          <Button variant="secondary" size="sm" className="absolute bottom-[calc(var(--composer-height)+0.5rem)] left-1/2 -translate-x-1/2 animate-fade-in rounded-full bg-raised text-ui-sm shadow-overlay motion-reduce:animate-none" onClick={jumpToLatest}>
            <ArrowDown />
            Jump to latest
          </Button>
        )}
      </div>
      <div ref={footer} className={cn('pointer-events-none absolute inset-x-0 bottom-0 [&_button]:pointer-events-auto [&_[data-slot=composer-frame]>*]:pointer-events-auto [&_section]:pointer-events-auto', joinedShelf)}>
        {!notesWide && <NotesStrip run={run} room={room} className={cn(sessionColumn, 'pb-2')} />}
        <TypingIndicator runID={run.id} className={cn(sessionColumn, 'pb-2')} />
        <SessionNotices>
          {enhanced && !machineAway(run) && <SessionFailureCallout run={run} session={session} switchable={switchable} shells={shells} nav={nav} />}
          {enhanced && <StallCallout run={run} agent={agent} rows={rows} nav={nav} />}
          {enhanced && !machineAway(run) && <RefusedCallout run={run} session={session} />}
          <MachineCallout run={run} opensUp />
          {checkpoint === null && !machineAway(run) && <SleepNotice run={run} wake={wake} opensUp />}
          {!changesBeside && <ChangesNote run={run} go={nav.go} />}
          <FinishBox run={run} />
        </SessionNotices>
        <Composer run={run} agent={agent} room={room} textarea={textarea} chat={active && tileFocused && !covered && !underLaunch ? viewport : undefined} autoFocus={focusComposer} onFocusChange={onComposing} dock={dock || undefined} shelf={<SessionShelf run={run} go={nav.go} changes={!changesBeside} wake={checkpoint === null && !machineAway(run) ? wake : undefined} />} tray={<SessionTray run={run} go={nav.go} changes={!changesBeside} active={active && !covered} openDetails={() => nav.reveal('details-people')} repo={repo} onBranch={() => nav.reveal('details-branches')} />} onEscape={() => viewport.current?.focus()} onDropStatus={drop.reportStatus} onUnwind={unwind.pick} />
      </div>
      {unwind.dialog}
      <span role="status" aria-live="polite" aria-atomic="true" className="sr-only">{announcement}</span>
      {drop.overlay}
    </div>
  )
}

