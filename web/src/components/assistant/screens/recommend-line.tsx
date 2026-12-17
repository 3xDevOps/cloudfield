import { useContext } from 'react'
import { ScreenCard } from '@/components/assistant/screens/screen-card'
import { AssistantSheet } from '@/components/assistant/suggestion'
import { choiceOf } from '@/components/focus/decisions'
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

/** What the Assistant recommends, by the option's letter, or none. */
function recommended(q: AttentionQuestion, option: string | undefined) {
  if (option === 'none') return 'none of the options'
  return option ? choiceOf(q, option)?.letter : undefined
}

/** The Assistant's recommendation in the conversation, with the question it is on while that is still listed. */
export function RecommendLine({ screen }: { screen: SessionScreen }) {
  const id = screen.question_ids?.[0] ?? ''
  const item = useAttention((s) => s.items?.find((it) => it.question?.id === id))
  const open = useOpenQuestion()
  const what = item?.question && recommended(item.question, screen.option)
  if (!item || !what) {
    return (
      <ScreenCard kind="recommend">
        {screen.reason && <p className="break-words text-muted">{screen.reason}</p>}
        <p className="text-ui-sm text-muted">Answered</p>
      </ScreenCard>
    )
  }
  return (
    <ScreenCard kind="recommend">
      <p className="break-words">
        {`The Assistant recommends ${what} on “${item.title}”’s question`}
        {screen.reason && <span className="text-muted">{`, because ${screen.reason}`}</span>}
      </p>
      <Button variant="secondary" className="h-11 self-start px-3" onClick={() => open(id)}>Open question</Button>
    </ScreenCard>
  )
}

/** Beside a question in its decision: what the viewer's own Assistant recommends at this version. */
export function RecommendBeside({ question: q }: { question: AttentionQuestion }) {
  const what = q.recommends === 'none' ? 'none of the options' : q.recommends && choiceOf(q, q.recommends)?.letter
  if (!what) return null
  return <p className="text-ui-sm text-accent">{`Your Assistant recommends ${what}`}</p>
}
