import { useEffect, useState } from 'react'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { EmptyState } from '@/components/ui/empty-state'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { RelativeTime } from '@/components/ui/relative-time'
import { Clamped } from '@/components/ui/request-card'
import { SectionLabel } from '@/components/ui/section-label'
import { Skeleton } from '@/components/ui/skeleton'
import { StatusDot, type Tone } from '@/components/ui/status-dot'
import { api, ApiError, codeMethodNotFound } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { message } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import { memberName } from '@/lib/member-name'
import type { QuestionHistoryItem } from '@/lib/types'
import { optionLabel } from '@/routes/needs-you/ask-card'
import { runRoute } from '@/routes/run/views'
import { useStore } from '@/store'

interface Shown {
  items: QuestionHistoryItem[]
  next?: string
}

/** A fresh first page, followed by the older pages already loaded when the fresh page's last entry is among them. */
function merged(first: Shown, previous: Shown | null): Shown {
  const last = first.items.at(-1)
  const at = last && first.next && previous ? previous.items.findIndex((item) => item.question.id === last.question.id) : -1
  return at === -1 ? first : { items: [...first.items, ...previous!.items.slice(at + 1)], next: previous!.next }
}

const startOfDay = (at: number) => new Date(at).setHours(0, 0, 0, 0)

function dayHeading(iso: string, now: number): string {
  const days = Math.round((startOfDay(now) - startOfDay(Date.parse(iso))) / 86_400_000)
  if (days === 0) return 'Today'
  if (days === 1) return 'Yesterday'
  return new Date(iso).toLocaleDateString(undefined, { dateStyle: 'medium' })
}

/** What was decided, in words: `who` is "You" or the member who answered or dismissed it. */
function outcome(item: QuestionHistoryItem, who: string | undefined): { tone: Tone; text: string; detail?: string } {
  const q = item.question
  const answer = item.answer_option ? optionLabel(q, item.answer_option) : item.answer_text ?? ''
  const through = item.answered_through ? ` through ${item.answered_through}` : ''
  const fallback = optionLabel(q, q.default ?? '')
  switch (q.state) {
    case 'answered':
      return { tone: 'done', text: `${who ?? 'Someone'} answered${through}: ${answer}` }
    case 'answered_late':
      return { tone: 'done', text: `${who ?? 'Someone'} answered${through} after its default was taken: ${answer}`, detail: `It had gone ahead on its default: ${fallback}` }
    case 'defaulted':
      return { tone: 'review', text: `Went ahead on its default: ${fallback}` }
    case 'dismissed':
      return { tone: 'closed', text: who ? `${who} dismissed it` : 'Dismissed' }
    case 'superseded':
      return { tone: 'closed', text: 'Superseded: the session reported again, or a prompt sent to it took its place' }
  }
  return { tone: 'neutral', text: q.state }
}

function Entry({ item }: { item: QuestionHistoryItem }) {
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
    <InsetListItem className="items-start gap-2.5">
      <AgentGlyph agent={item.harness} className="mt-0.5 size-4" />
      <div className="flex min-w-0 flex-1 flex-col gap-1 text-ui-sm">
        <div className="flex min-w-0 items-start gap-2">
          <Button variant="quiet" onClick={open} className="min-w-0 text-left font-medium whitespace-normal text-text">
            <span className="line-clamp-2">{item.title}</span>
          </Button>
          <RelativeTime at={item.closed_at} compact className="ml-auto shrink-0 pt-0.5 text-muted tabular-nums" />
        </div>
        <Clamped className="max-h-[3lh]"><p className="break-words whitespace-pre-wrap text-muted">{q.text}</p></Clamped>
        <p className="flex min-w-0 items-start gap-1.5">
          <StatusDot tone={said.tone} className="mt-1" />
          <span className="min-w-0 break-words whitespace-pre-wrap text-text">{said.text}</span>
        </p>
        {said.detail && <p className="text-muted">{said.detail}</p>}
        {otherPick && <p className="text-muted">Its pick: {optionLabel(q, q.pick!)}</p>}
      </div>
    </InsetListItem>
  )
}

/** The closed questions of the viewer's sessions, newest first, read again on each `run.question` event while shown. */
export function History() {
  const events = useStore((s) => s.questionEvents)
  const now = useClock()
  const [shown, setShown] = useState<Shown | null>(null)
  const [error, setError] = useState<string>()
  const [unsupported, setUnsupported] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [more, setMore] = useState<{ busy: boolean; error?: string }>({ busy: false })
  useEffect(() => {
    let current = true
    api.questionHistory().then(
      (first) => {
        if (!current) return
        setShown((previous) => merged(first, previous))
        setError(undefined)
      },
      (err) => {
        if (!current) return
        if (err instanceof ApiError && err.code === codeMethodNotFound) setUnsupported(true)
        else setError(message(err))
      },
    )
    return () => {
      current = false
    }
  }, [events, attempt])
  const loadMore = async () => {
    if (!shown?.next) return
    setMore({ busy: true })
    try {
      const page = await api.questionHistory({ before: shown.next })
      setShown((previous) => previous && { items: [...previous.items, ...page.items], next: page.next })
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
    <div className="min-h-0 flex-1 overflow-y-auto px-3 pt-3 pb-6">
      {unsupported && <Callout tone="neutral" role="status">This server does not keep past decisions. Update the server to see them.</Callout>}
      {error && (
        <Callout
          tone="failed"
          role="alert"
          title="Could not read past decisions"
          className="mb-3"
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
          <Skeleton className="h-20 rounded-panel" />
          <Skeleton className="h-20 rounded-panel" />
        </div>
      )}
      {shown?.items.length === 0 && !shown.next && (
        <EmptyState title="No past decisions yet" className="py-10">
          Each question your sessions ask you shows up here once it closes, with what was decided.
        </EmptyState>
      )}
      {days.map(({ day, items }) => (
        <div key={day} className="mb-4">
          <SectionLabel as="h2" className="px-1 pb-1">{day}</SectionLabel>
          <InsetList>{items.map((item) => <Entry key={item.question.id} item={item} />)}</InsetList>
        </div>
      ))}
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
