import { useContext } from 'react'
import { ScreenCard } from '@/components/assistant/screens/screen-card'
import { AssistantSheet } from '@/components/assistant/suggestion'
import { type Choice, choiceOf } from '@/components/focus/decisions'
import { Sparkles } from '@/components/icons'
import { Button } from '@/components/ui/button'
import type { SessionScreen } from '@/lib/session-types'
import type { AttentionQuestion } from '@/lib/types'
import { useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'

/** Opens a question in Needs you; on a phone the Assistant covers the page, so it closes first. */
export function useOpenQuestion() {
  const sheet = useContext(AssistantSheet)
  return (id: string) => {
    if (sheet) useStore.getState().setAssistantOpen(false)
    useStore.getState().navigate('needs-you', { question: id })
  }
}

/** The option a recommendation names, or 'none'. An option whose own id is `none` is that option. */
export function recommended(q: AttentionQuestion, option: string | undefined): Choice | 'none' | undefined {
  const choice = choiceOf(q, option)
  if (choice) return choice
  return option === 'none' ? 'none' : undefined
}

/** Marks a line as the Assistant's, apart from the agent's pick and from links. */
export function AssistantMark() {
  return <Sparkles aria-hidden className="size-3.5 shrink-0 text-muted" />
}

/** On the option the viewer's own Assistant recommends, styled as the agent's pick is. */
export function AssistantPick() {
  return <span className="inline-flex h-5 shrink-0 items-center rounded-chip bg-accent-soft px-1.5 text-ui-sm whitespace-nowrap text-accent">Assistant’s pick</span>
}

/** The Assistant's recommendation in the conversation, while its question is open at the version it named. */
export function RecommendLine({ screen }: { screen: SessionScreen }) {
  const id = screen.question_ids?.[0] ?? ''
  const items = useAttention((s) => s.items)
  const item = items?.find((it) => it.question?.id === id)
  const open = useOpenQuestion()
  const q = item?.question
  const what = q && recommended(q, screen.option)
  const current = q?.state === 'open' && (screen.version === undefined || (q.version ?? 1) === screen.version)
  if (!item || !q || !what || !current) {
    const status = !items ? undefined : q?.state === 'open' ? 'The question changed since this recommendation.' : 'Answered'
    return (
      <ScreenCard kind="recommend">
        {screen.reason && <p className="break-words text-muted">{screen.reason}</p>}
        {status && <p className="text-ui-sm text-muted">{status}</p>}
      </ScreenCard>
    )
  }
  return (
    <ScreenCard kind="recommend">
      <p className="flex gap-1.5 break-words text-muted">
        <span className="pt-1"><AssistantMark /></span>
        <span className="min-w-0">
          {'The Assistant recommends '}
          <span className="text-text">{what === 'none' ? 'none of the options' : what.letter}</span>
          {` on “${item.title}”’s question`}
          {screen.reason && `, because ${screen.reason}`}
        </span>
      </p>
      <Button variant="secondary" className="h-11 self-start px-3" onClick={() => open(id)}>Open question</Button>
    </ScreenCard>
  )
}

/** Beside a question in its decision: what the viewer's own Assistant recommends at this version. */
export function RecommendBeside({ question: q }: { question: AttentionQuestion }) {
  const what = recommended(q, q.recommends)
  if (!what) return null
  return (
    <p className="flex items-center gap-1.5 text-ui-sm text-muted">
      <AssistantMark />
      {what === 'none'
        ? 'Your Assistant recommends none of the options'
        : <span>Your Assistant recommends <span className="text-text">{what.letter}</span></span>}
    </p>
  )
}
