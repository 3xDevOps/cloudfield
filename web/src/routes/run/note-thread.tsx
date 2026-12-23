import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type * as React from 'react'
import { MessageText } from '@/components/mentions/message-text'
import { Avatar } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { FailureCallout } from '@/components/ui/failure-callout'
import { RelativeTime } from '@/components/ui/relative-time'
import { ClampedBody } from '@/components/ui/timeline'
import { SenderLine } from '@/components/via-mark'
import { memberNameOr, resolveMember } from '@/lib/member-name'
import { playEntrance, type Entrance } from '@/lib/motion'
import type { RoomMention, RoomMessage } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { FrameFocusContext } from '@/routes/run/agent-context'
import { DoneNotes, FoldSection } from '@/routes/run/details'
import type { RunNavigation } from '@/routes/run/header'
import { NoteComposer } from '@/routes/run/note-composer'
import { bringIntoView, useNoteLanding } from '@/routes/run/note-landing'
import { requestCardID } from '@/routes/run/requests'
import type { RunRoom } from '@/routes/run/room'
import { useStore } from '@/store'
import { compareInstants, isOpenNote, isProvisional, repliesByQuestion, sentVia, unansweredQuestions, type FailedNote } from '@/store/collaboration'
import type { RunRecord } from '@/store/runs'

const arrival: Entrance = { motion: { duration: '--duration-360', easing: '--ease-glide' }, rise: 4 }

export function NoteMessage({ id, authorID, authorName, via, question, done, at, body, mentions, status, reply, arrive, land, children }: {
  /** The saved message's; a note that was not sent has none. */
  id?: string
  authorID: string
  /** The name the message carried, shown when the author is no longer a member. */
  authorName?: string
  via?: string
  question?: boolean
  /** A completed comment, shown in Details' Done history. */
  done?: boolean
  at: string
  body: string
  mentions?: RoomMention[]
  /** Takes the time's place and mutes the body while the note is not saved. */
  status?: string
  reply?: boolean
  arrive?: boolean
  /** Set while the session is to be brought to this note. */
  land?: (row: HTMLElement) => void
  children?: React.ReactNode
}) {
  const member = useStore((s) => resolveMember(s, authorID).member)
  const name = useStore((s) => memberNameOr(s, authorID, authorName))
  const row = useRef<HTMLElement>(null)
  const head = useRef<HTMLDivElement>(null)
  const text = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    if (!arrive) return
    playEntrance(head.current!, arrival)
    playEntrance(text.current!, { ...arrival, motion: { ...arrival.motion, delay: '--duration-100' } })
  }, [arrive])
  useEffect(() => {
    if (!land) return
    // Before the next paint: rows that mount with this one clamp their text in a second pass, which moves it.
    const frame = requestAnimationFrame(() => land(row.current!))
    return () => cancelAnimationFrame(frame)
  }, [land])
  return (
    <article ref={row} tabIndex={-1} data-slot="note" className={cn('-m-1.5 flex flex-col rounded-control p-1.5', focusRingInset)}>
      <div ref={head} className="flex min-h-5 min-w-0 items-center gap-2 text-ui">
        <Avatar name={name} member={member} size={reply ? 'row' : 'header'} />
        <SenderLine name={name} via={via} className="font-medium text-text" />
        {question && <Badge>question</Badge>}
        {done && <Badge tone="done">done</Badge>}
        <span className="ml-auto shrink-0 pl-2 text-ui-sm text-muted tabular-nums">
          {status ?? <RelativeTime at={at} />}
        </span>
      </div>
      <div ref={text} className={cn('mt-1 flex flex-col items-start', reply ? 'pl-6' : 'pl-7')}>
        <ClampedBody className={cn('w-full text-ui', status && 'text-muted')}><MessageText id={id} body={body} mentions={mentions} /></ClampedBody>
        {children}
      </div>
    </article>
  )
}

const noteKey = (m: RoomMessage) => `${m.actor_id}:${m.idempotency_key ?? m.id}`

/**
 * Which notes and replies arrived after the thread settled: not there when the first page loaded and not older history.
 * Each plays its entrance once, whatever later hides or shows it; a teammate's is announced to screen readers.
 */
function useArrivals(arrivals: RoomMessage[], messages: RoomMessage[], ready: boolean, selfID: string | undefined) {
  const baseline = useRef<{ keys: Set<string>; newest?: string }>(undefined)
  const played = useRef(new Set<string>())
  const [announcement, setAnnouncement] = useState('')
  if (ready && !baseline.current) baseline.current = { keys: new Set(arrivals.map(noteKey)), newest: messages.at(-1)?.created_at }
  const arriving = (m: RoomMessage) => {
    const start = baseline.current
    return !!start && !played.current.has(noteKey(m)) && !start.keys.has(noteKey(m)) &&
      (isProvisional(m) || !start.newest || compareInstants(m.created_at, start.newest) > 0)
  }
  useEffect(() => {
    const fresh = arrivals.filter(arriving)
    if (fresh.length === 0) return
    fresh.forEach((m) => played.current.add(noteKey(m)))
    const others = fresh.filter((m) => m.actor_id !== selfID)
    if (others.length === 0) return
    const s = useStore.getState()
    setAnnouncement(
      others.length === 1
        ? `${sentVia(memberNameOr(s, others[0].actor_id, others[0].actor_display_name), others[0].via)} added a note: ${others[0].body}`
        : `${others.length} new notes`,
    )
  })
  return { arriving, announcement }
}

const recentNotes = 5
const emptyMessages: RoomMessage[] = []
const noFailedNotes: FailedNote[] = []

/** Stands where a jump to a note ends when the note was deleted. */
function GoneNote({ onDismiss }: { onDismiss: () => void }) {
  const line = useRef<HTMLDivElement>(null)
  useEffect(() => bringIntoView(line.current!), [])
  return (
    <div ref={line} tabIndex={-1} className="flex items-center gap-2 text-ui-sm text-text outline-none">
      <span className="min-w-0 flex-1">This note is no longer here.</span>
      <Button size="sm" variant="ghost" className="-mr-2.25 coarse:-mr-3" onClick={onDismiss}>Dismiss</Button>
    </div>
  )
}

/** The section Leave a comment opens Details at. */
export const notesSection = 'details-notes'

export function Notes({ run, room, nav, inset, covered, focus, onFocused, wide }: { run: RunRecord; room: RunRoom; nav: RunNavigation; inset: boolean; covered: boolean; focus: boolean; onFocused: () => void; wide: boolean }) {
  const runID = run.id
  const folded = useStore((s) => s.detailsFolded[notesSection] === true)
  const messages = useStore((s) => s.roomMessages[runID] ?? emptyMessages)
  const failed = useStore((s) => s.failedNotes[runID] ?? noFailedNotes)
  const pagination = useStore((s) => s.roomPagination[runID])
  const loading = useStore((s) => s.roomLoading[runID] === true)
  const error = useStore((s) => s.roomError[runID])
  const selfID = useStore((s) => s.info?.member.id)
  const [all, setAll] = useState(false)
  const retryOlder = useRef(false)
  // A wide layout has a sticky rail for open comments, so the thread here
  // keeps only questions and the comments that mention someone, which a
  // mention opens here; a narrow one has no rail, so it keeps them all.
  const notes = useMemo(
    () => messages.filter((m) => m.kind === 'question' || (isOpenNote(m) && (!wide || m.mentions?.length))),
    [messages, wide],
  )
  const replies = useMemo(() => repliesByQuestion(messages), [messages])
  const awaiting = useMemo(
    () => new Set(unansweredQuestions(messages).filter((m) => m.actor_id !== run.member_id).map((m) => m.id)),
    [messages, run.member_id],
  )
  const threaded = useMemo(() => [...notes, ...messages.filter((m) => m.kind === 'reply')], [notes, messages])
  const { arriving, announcement } = useArrivals(threaded, messages, pagination?.initialized === true, selfID)
  const showOlder = async () => {
    setAll(true)
    // The store can show Retry before loadOlder returns.
    retryOlder.current = true
    await room.loadOlder()
    if (useStore.getState().roomError[runID] === undefined) retryOlder.current = false
  }
  const landing = useNoteLanding(runID, useContext(FrameFocusContext) && !covered, room, showOlder)
  if (landing.id !== undefined && !all) setAll(true)
  const landOn = (m: RoomMessage) => (m.id === landing.id ? landing.land : undefined)
  const alert = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (error !== undefined && landing.id !== undefined) bringIntoView(alert.current!)
  }, [error, landing.id])
  const shown = all ? notes : notes.slice(-recentNotes)
  const earlier = notes.length - shown.length
  const canLoadOlder = earlier === 0 && pagination?.exhausted !== true
  const retry = () => {
    if (retryOlder.current) return void showOlder()
    void room.refresh()
  }

  const unsent = failed.map((note) => (
    <NoteMessage key={note.key} authorID={selfID ?? ''} at="" body={note.text} mentions={note.mentions} status="Not sent">
      <div className="mt-1 w-full">
        <FailureCallout
          error={note.error}
          onRetry={note.unanswered ? () => void room.note(note.text, note.mentions) : undefined}
          onDismiss={() => useStore.getState().dismissFailedNote(runID, note.key)}
        />
      </div>
    </NoteMessage>
  ))

  return (
    <FoldSection id={notesSection} title="Notes" count={notes.length} inset={inset}
      pinned={(
        <>
          <p role="status" className="sr-only">{announcement}</p>
          {error && (
            <div ref={alert} role="alert" tabIndex={-1} data-landing-retry="" className="flex items-start gap-2 text-ui-sm text-state-failed outline-none">
              <span className="min-w-0 flex-1 break-words">{error}</span>
              <Button size="sm" variant="ghost" onClick={retry}>Retry</Button>
            </div>
          )}
          {landing.gone && <GoneNote onDismiss={landing.dismiss} />}
          {folded && unsent}
        </>
      )}>
      {earlier > 0 && (
        <Button size="sm" variant="quiet" className="self-start" onClick={() => setAll(true)}>
          Show {earlier} earlier {earlier === 1 ? 'note' : 'notes'}
        </Button>
      )}
      {canLoadOlder && pagination?.initialized && (
        <Button size="sm" variant="quiet" className="self-start" disabled={loading} onClick={() => void showOlder()}>
          {loading ? 'Loading…' : 'Show older'}
        </Button>
      )}
      {shown.length > 0 && (
        <ol className="flex flex-col gap-4">
          {shown.map((m) => (
            <li key={noteKey(m)}>
              <NoteMessage
                id={m.id}
                authorID={m.actor_id}
                authorName={m.actor_display_name}
                via={m.via}
                question={m.kind === 'question'}
                at={m.created_at}
                body={m.body}
                mentions={m.mentions}
                status={isProvisional(m) ? 'Sending…' : undefined}
                arrive={arriving(m)}
                land={landOn(m)}
              >
                {awaiting.has(m.id) && (
                  <Button variant="link" size="sm" className="mt-1" onClick={() => nav.reveal(requestCardID.question(m.id))}>Reply</Button>
                )}
                {replies.get(m.id)?.map((r) => (
                  <div key={r.id} className="relative mt-3 w-full">
                    <span aria-hidden className="absolute -top-3 -left-[18px] h-[22px] w-3.5 rounded-bl-chip border-b border-l border-seam" />
                    <NoteMessage id={r.id} authorID={r.actor_id} authorName={r.actor_display_name} via={r.via} at={r.created_at} body={r.body} mentions={r.mentions} reply arrive={arriving(r)} land={landOn(r)} />
                  </div>
                ))}
              </NoteMessage>
            </li>
          ))}
        </ol>
      )}
      {unsent}
      <DoneNotes run={run} inset={false} landing={landing} />
      <p className="text-ui-xs text-muted">Notes are for people. The agent never sees them.</p>
      <NoteComposer run={run} room={room} focus={focus} onFocused={onFocused} />
    </FoldSection>
  )
}
