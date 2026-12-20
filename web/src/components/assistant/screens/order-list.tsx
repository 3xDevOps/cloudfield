import { useContext, useMemo, useRef, useState } from 'react'
import { useOpenQuestion } from '@/components/assistant/screens/recommend-line'
import { ScreenCard } from '@/components/assistant/screens/screen-card'
import { AssistantSheet } from '@/components/assistant/suggestion'
import { decisionGroupOf, decisionGroups } from '@/components/focus/decisions'
import { OpenDecision } from '@/components/focus/group'
import { ChevronRight } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import type { SessionScreen } from '@/lib/session-types'
import { useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'

/**
 * The questions the Assistant put in an order, read live from Needs you: one left there counts, one gone from it is
 * answered. Each row opens its decision; on a phone Start opens the first, then one decision a screen with Next and
 * Back.
 */
export function OrderList({ screen }: { screen: SessionScreen }) {
  const sheet = useContext(AssistantSheet)
  const ids = screen.question_ids ?? []
  const items = useAttention((s) => s.items)
  const listed = useMemo(() => new Set((items ?? []).flatMap((it) => (it.question ? [it.question.id] : []))), [items])
  const open = useOpenQuestion()
  // On a phone: the question shown, and the questions Needs you listed when Start was tapped.
  const [at, setAt] = useState<string | null>(null)
  // An answer's reply can land after Next: it closes the question only if that one is still shown.
  const shown = useRef<string | null>(null)
  const show = (id: string | null) => {
    shown.current = id
    setAt(id)
  }
  const [before, setBefore] = useState<Set<string>>(new Set())
  const left = ids.filter((id) => listed.has(id)).length
  const start = (id: string) => {
    setBefore(new Set(listed))
    show(id)
  }
  if (sheet && at !== null) {
    const fresh = [...listed].filter((id) => !before.has(id) && !ids.includes(id)).length
    const index = ids.indexOf(at)
    const item = items?.find((it) => it.question?.id === at)
    // A question with no group or pictures is a group of its own here, so every one opens the same way.
    const group = decisionGroupOf(decisionGroups(items ?? []), at) ?? (item && { key: at, item, items: [item] })
    const step = (by: number) => {
      show(ids[index + by] ?? null)
    }
    return (
      <ScreenCard kind="order">
        <p role="status" className="text-ui-sm text-muted tabular-nums">{fresh > 0 ? `${left} left / ${fresh} new` : `${left} left`}</p>
        {group
          ? <OpenDecision group={group} questionID={at} stepped onBack={() => show(null)} onOpen={show} showing={(id) => id === shown.current} surface="assistant"
              onHistory={() => {
                useStore.getState().setAssistantOpen(false)
                useStore.getState().navigate('needs-you', { tab: 'history' })
              }} />
          : <p className="break-words"><span className="text-text">{screen.lines?.[index]}</span> <span className="text-ui-sm text-muted">Answered</span></p>}
        <div className="flex gap-2">
          <Button variant="secondary" className="h-11 px-3" onClick={() => step(-1)}>Back</Button>
          {index < ids.length - 1 && <Button variant="secondary" className="h-11 px-3" onClick={() => step(1)}>Next</Button>}
        </div>
      </ScreenCard>
    )
  }
  return (
    <ScreenCard kind="order">
      {screen.reason && <p className="break-words text-muted">{screen.reason}</p>}
      <p className="font-medium tabular-nums">{`${left} to answer`}</p>
      <ol className="flex flex-col gap-1">
        {ids.map((id, i) => (
          <li key={id}>
            {listed.has(id)
              ? <Button variant="ghost" className="-mx-2 h-auto min-h-11 w-[calc(100%+1rem)] justify-start gap-2 rounded-panel px-2 py-1.5 text-left break-words whitespace-normal text-text"
                  onClick={() => (sheet ? start(id) : open(id))}>
                  <span className="text-muted tabular-nums">{`${i + 1}.`}</span>
                  <span className="min-w-0 flex-1">{screen.lines?.[i]}</span>
                  <ChevronRight aria-hidden className="size-4 shrink-0 text-muted" />
                </Button>
              : <p className="flex min-h-11 items-center gap-2 py-1.5 break-words text-muted">
                  <span className="tabular-nums">{`${i + 1}.`}</span>
                  <span className="min-w-0 flex-1">{screen.lines?.[i]}</span>
                  <Badge>Answered</Badge>
                </p>}
          </li>
        ))}
      </ol>
      {sheet && left > 0 && <Button className="h-11 self-start px-3" onClick={() => start(ids.find((id) => listed.has(id))!)}>Start</Button>}
    </ScreenCard>
  )
}
