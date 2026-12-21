import { useEffect, useRef, useState } from 'react'
import { ChevronRight, MessageCircleQuestion, ZoomIn } from '@/components/icons'
import { choiceOf, choices, type Choice } from '@/components/focus/decisions'
import { Picture, useReach } from '@/components/focus/picture'
import { Zoom } from '@/components/focus/zoom'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { EmptyState } from '@/components/ui/empty-state'
import { RelativeTime } from '@/components/ui/relative-time'
import { Clamped } from '@/components/ui/request-card'
import { Skeleton } from '@/components/ui/skeleton'
import { StatusMark, type Tone } from '@/components/ui/status-dot'
import { api, ApiError, codeMethodNotFound } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { clockTime, message } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import { memberName } from '@/lib/member-name'
import type { QuestionHistoryItem, QuestionPicture } from '@/lib/types'
import { optionLabel } from '@/routes/needs-you/ask-card'
import { runRoute } from '@/routes/run/views'
import { cn, chevronTurn } from '@/lib/utils'
import { useStore } from '@/store'

interface Shown {
  items: QuestionHistoryItem[]
  next?: string
}

/** A fresh first page, followed by the older pages already loaded when the fresh page's last entry is among them, less any entry the fresh page moved up. */
function merged(first: Shown, previous: Shown | null): Shown {
  const last = first.items.at(-1)
  const at = last && first.next && previous ? previous.items.findIndex((item) => item.question.id === last.question.id) : -1
  if (at === -1) return first
  const fresh = new Set(first.items.map((item) => item.question.id))
  return { items: [...first.items, ...previous!.items.slice(at + 1).filter((item) => !fresh.has(item.question.id))], next: previous!.next }
}

const startOfDay = (at: number) => new Date(at).setHours(0, 0, 0, 0)

function dayHeading(iso: string, now: number): string {
  const days = Math.round((startOfDay(now) - startOfDay(Date.parse(iso))) / 86_400_000)
  if (days === 0) return 'Today'
  if (days === 1) return 'Yesterday'
  const at = new Date(iso)
  return at.toLocaleDateString(undefined, at.getFullYear() === new Date(now).getFullYear() ? { month: 'short', day: 'numeric' } : { dateStyle: 'medium' })
}

/** An option as the person saw it: a decision's options carry their letter, as in Focus. */
function named(q: QuestionHistoryItem['question'], id: string): string {
  const decision = q.group !== undefined || (q.options ?? []).some((option) => option.pictures?.length)
  const choice = decision ? choiceOf(q, id) : undefined
  return choice ? `${choice.letter}, ${choice.label}` : optionLabel(q, id)
}

/** What was decided, in words: `who` is "You" or the member who answered or dismissed it. */
function outcome(item: QuestionHistoryItem, who: string | undefined): { tone: Tone; text: string; detail?: string } {
  const q = item.question
  const answer = item.answer_option ? named(q, item.answer_option) : item.answer_text ?? ''
  const through = item.answered_through ? ` through ${item.answered_through}` : ''
  const fallback = named(q, q.default ?? '')
  switch (q.state) {
    case 'answered':
      return { tone: 'done', text: `${who ?? 'Someone'} answered${through}: ${answer}` }
    case 'answered_late':
      return { tone: 'done', text: `${who ?? 'Someone'} answered${through} after its default was taken: ${answer}`, detail: `It had gone ahead on its default: ${fallback}` }
    case 'defaulted':
      return { tone: 'held', text: `Went ahead on its default: ${fallback}` }
    case 'dismissed':
      return { tone: 'closed', text: who ? `${who} dismissed it` : 'Dismissed' }
    case 'superseded':
      return { tone: 'closed', text: 'Not answered here: the session got a prompt or reported again' }
    case 'withdrawn':
      return { tone: 'closed', text: 'The session withdrew it' }
  }
  return { tone: 'neutral', text: q.state }
}

function Entry({ item, today }: { item: QuestionHistoryItem; today: boolean }) {
  const navigate = useStore((s) => s.navigate)
  const viewer = useStore((s) => s.info?.member.id)
  const name = useStore((s) => (item.answered_by ? memberName(s, item.answered_by) : undefined))
  const q = item.question
  const said = outcome(item, item.answered_by && item.answered_by === viewer ? 'You' : name)
  const chosen = q.state === 'defaulted' ? q.default : item.answer_option
  const otherPick = q.pick && (item.answer_text !== undefined || (chosen !== undefined && chosen !== q.pick))
  const open = () => {
    const route = runRoute(item.run_id)
    navigate(route.name, route.params, { remember: false })
  }
  return (
    <li className="flex min-w-0 items-start gap-2.5 px-3.5 py-2.5">
      <span className="flex h-lh shrink-0 items-center text-ui-sm"><AgentGlyph agent={item.harness} className="size-3.5" /></span>
      <div className="flex min-w-0 flex-1 flex-col gap-1 text-ui-sm">
        <div className="flex min-w-0 items-start gap-2">
          <Button variant="quiet" onClick={open} className="min-w-0 shrink text-left font-medium whitespace-normal text-text">
            <span className="line-clamp-1">{item.title}</span>
          </Button>
          {today ? <RelativeTime at={item.closed_at} compact className="ml-auto shrink-0 text-muted tabular-nums" /> : (
            <time dateTime={item.closed_at} className="ml-auto shrink-0 text-muted tabular-nums">
              {new Date(item.closed_at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}
            </time>
          )}
        </div>
        <Clamped className="max-h-[3lh]"><p className="break-words whitespace-pre-wrap text-text">{q.text}</p></Clamped>
        <p className="flex min-w-0 items-start gap-1.5">
          <StatusMark tone={said.tone} className="mt-px" />
          <span className="min-w-0 break-words whitespace-pre-wrap text-text">{said.text}</span>
        </p>
        {said.detail && <p className="text-muted">{said.detail}</p>}
        {otherPick && <p className="text-muted">Its pick: {named(q, q.pick!)}</p>}
        {item.earlier && item.earlier.length > 0 && <Earlier item={item} />}
      </div>
    </li>
  )
}

/** A replaced question's earlier versions; their pictures are read only once the person opens them. */
function Earlier({ item }: { item: QuestionHistoryItem }) {
  const [open, setOpen] = useState(false)
  const earlier = item.earlier ?? []
  return (
    <details className="group text-muted" onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary className="flex min-h-11 cursor-pointer list-none items-center gap-1 [&::-webkit-details-marker]:hidden">
        <ChevronRight aria-hidden className={cn('size-3.5 text-icon-faint group-open:rotate-90', chevronTurn)} />
        {`Asked earlier (${earlier.length})`}
      </summary>
      {open && <ul className="mt-1 flex flex-col gap-3 rounded-control bg-soft p-3">
        {earlier.map((earlier) => (
          <li key={earlier.version} className="break-words">
            <p>
              <span className="text-text">{`Asked ${clockTime(earlier.asked_at)}:`}</span>
              {' '}
              {choices(earlier).map((choice, index) => (
                <span key={choice.id}>{index > 0 && ', '}<span className="whitespace-nowrap">{`${choice.letter} ${choice.label}`}</span></span>
              ))}
            </p>
            {earlier.pick && <p>{`Agent picks ${choices(earlier).find((choice) => choice.id === earlier.pick)?.letter ?? optionLabel(earlier, earlier.pick)}`}</p>}
            <span className="mt-2 flex flex-wrap gap-2">
              {choices(earlier).flatMap((choice) => [...choice.pictures.desktop, ...choice.pictures.phone].map((picture, index) => (
                <Thumbnail key={`${picture.packet_id}/${picture.artifact_id}`} runID={item.run_id} choice={choice} picture={picture} position={index + 1} />
              )))}
            </span>
          </li>
        ))}
      </ul>}
    </details>
  )
}

function Thumbnail({ runID, choice, picture, position }: { runID: string; choice: Choice; picture: QuestionPicture; position: number }) {
  const [zoomed, setZoomed] = useState(false)
  const opener = useRef<HTMLButtonElement>(null)
  const size = picture.viewport === 'desktop' ? 'Desktop' : 'Phone'
  return (
    <span className="relative flex min-h-28 w-44 overflow-hidden rounded-control bg-canvas ring-1 ring-seam [&>img]:h-28">
      <Picture runID={runID} picture={picture} name={`${choice.letter}, ${choice.label}, ${size}, picture ${position}`} />
      {!picture.expired && (
        <>
          <Button variant="secondary" size="icon" label={`Zoom ${choice.label}, ${size}, picture ${position}`} ref={opener} className="absolute right-1 bottom-1 size-11" onClick={() => setZoomed(true)}>
            <ZoomIn />
          </Button>
          {zoomed && <Zoom runID={runID} choice={choice} start={{ viewport: picture.viewport, picture }} open onOpenChange={setZoomed} opener={opener} />}
        </>
      )}
    </span>
  )
}

/** The closed questions of the viewer's sessions, newest first, read again on each `run.question` event while shown. */
export function History() {
  const events = useStore((s) => s.questionEvents)
  const reach = useReach()
  const now = useClock()
  const [page, setPage] = useState<{ reach: string; shown: Shown } | null>(null)
  const shown = page?.reach === reach ? page.shown : null
  const [error, setError] = useState<string>()
  const [unsupported, setUnsupported] = useState<string>()
  const [attempt, setAttempt] = useState(0)
  const [more, setMore] = useState<{ busy: boolean; error?: string }>({ busy: false })
  useEffect(() => {
    let current = true
    api.questionHistory().then(
      (first) => {
        if (!current) return
        setPage((previous) => ({ reach, shown: merged(first, previous?.reach === reach ? previous.shown : null) }))
        setError(undefined)
      },
      (err) => {
        if (!current) return
        if (err instanceof ApiError && err.code === codeMethodNotFound) setUnsupported(message(err))
        else setError(message(err))
      },
    )
    return () => {
      current = false
    }
  }, [events, attempt, reach])
  const loadMore = async () => {
    if (!shown?.next) return
    setMore({ busy: true })
    try {
      const older = await api.questionHistory({ before: shown.next })
      setPage((previous) => previous?.reach === reach ? { reach, shown: { items: [...previous.shown.items, ...older.items], next: older.next } } : previous)
      setMore({ busy: false })
    } catch (err) {
      setMore({ busy: false, error: message(err) })
    }
  }
  const loading = useDelayed(shown === null && !error && !unsupported)
  const days: { day: string; items: QuestionHistoryItem[] }[] = []
  for (const item of shown?.items ?? []) {
    const day = dayHeading(item.closed_at, now)
    if (days.at(-1)?.day !== day) days.push({ day, items: [] })
    days.at(-1)!.items.push(item)
  }
  return (
    <div className="flex flex-col gap-3">
      {unsupported && (
        <Callout tone="neutral" role="status" title="This server does not keep past questions">
          <p>{unsupported}</p>
          <p>Update the server to see them.</p>
        </Callout>
      )}
      {error && (
        <Callout
          tone="failed"
          role="alert"
          title="Could not read past questions"
          actions={(
            <Button
              size="sm"
              variant="secondary"
              onClick={() => {
                setError(undefined)
                setAttempt((n) => n + 1)
              }}
            >
              Retry
            </Button>
          )}
        >
          {error}
        </Callout>
      )}
      {loading && (
        <div aria-label="Loading" className="flex flex-col gap-3">
          <Skeleton className="h-20 rounded-card" />
          <Skeleton className="h-20 rounded-card" />
        </div>
      )}
      {shown?.items.length === 0 && !shown.next && (
        <EmptyState icon={<MessageCircleQuestion />} title="No past questions yet" className="py-12">
          Each question your sessions ask you shows up here once it closes, with what was decided.
        </EmptyState>
      )}
      {days.length > 0 && (
        <div className="overflow-clip rounded-card border border-transparent bg-canvas shadow-card">
          {days.map(({ day, items }) => (
            <section key={day} className="border-seam not-first:border-t">
              <h2 className="flex h-9 items-center px-3.5 text-eyebrow text-icon-faint">{day}</h2>
              <ul>{items.map((item) => <Entry key={item.question.id} item={item} today={day === 'Today'} />)}</ul>
            </section>
          ))}
        </div>
      )}
      {shown?.next && (
        <div className="flex flex-col items-center gap-2">
          <Button size="sm" variant="secondary" disabled={more.busy} onClick={() => void loadMore()}>
            {more.busy ? 'Loading…' : 'Load more'}
          </Button>
          {more.error && <p role="alert" className="text-ui-sm break-words text-state-failed">{more.error}</p>}
        </div>
      )}
    </div>
  )
}
