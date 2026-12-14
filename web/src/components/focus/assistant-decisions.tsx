import { useContext, useEffect, useMemo, useRef, useState } from 'react'
import { AssistantSheet } from '@/components/assistant/suggestion'
import { blocks, decisionGroups, plural, type DecisionGroup } from '@/components/focus/decisions'
import { DecisionGroupCard, OpenDecision, useAnsweredGroups, useBatchReceipts, useGroupTally } from '@/components/focus/group'
import { Button } from '@/components/ui/button'
import { memberName } from '@/lib/member-name'
import { cn } from '@/lib/utils'
import { AnswerRefusals, useDepartedRefusals } from '@/routes/needs-you/ask-card'
import { refreshAttention, useAttention, useAttentionFeed, useAttentionSupported } from '@/routes/needs-you/attention'
import { useStore } from '@/store'

const work = (group: DecisionGroup) => group.name ?? group.item.title

function arrival(group: DecisionGroup, answered: number): string {
  const blocking = group.items.filter((item) => blocks(item.question!)).length
  const head = answered > 0 ? `${plural(group.items.length, 'decision')} left.` : `${plural(group.items.length, 'decision')} on ${work(group)}.`
  return blocking > 0 ? `${head} ${blocking} ${blocking === 1 ? 'blocks' : 'block'} work.` : head
}

/**
 * The open group's name as its Needs you card gives it. The decision's back row names the session, so this line keeps
 * the workspace and, since the Assistant spans members, who asked.
 */
function Heading({ group }: { group: DecisionGroup }) {
  const workspace = useStore((s) => s.workspaces[group.item.workspace_id]?.name)
  const asker = useStore((s) => {
    const owner = s.runs[group.item.run_id]?.member_id
    return owner && owner !== s.info?.member.id ? memberName(s, owner) : undefined
  })
  const { tally } = useGroupTally(group)
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <p className="text-balance break-words text-text">{group.name ?? group.item.title}</p>
      <p className="text-pretty break-words text-ui-sm text-muted">{[workspace, asker && `Asked by ${asker}`, tally].filter(Boolean).join(' · ')}</p>
    </div>
  )
}

function Group({ group, question, onFold, onShow, showing, onHistory }: {
  group: DecisionGroup
  question: string | undefined
  onFold: () => void
  onShow: (questionID: string) => void
  showing: (questionID: string) => boolean
  onHistory: () => void
}) {
  const answered = useBatchReceipts(group).length
  return (
    <div className="flex flex-col gap-3">
      <p role="status" className="sr-only">{arrival(group, answered)}</p>
      {question ? (
        <>
          <Heading group={group} />
          <OpenDecision group={group} questionID={question} onBack={onFold} onOpen={onShow} showing={showing} onHistory={onHistory} surface="assistant" />
        </>
      ) : (
        <ul className="flex flex-col"><DecisionGroupCard group={group} onOpen={onShow} /></ul>
      )}
    </div>
  )
}

/**
 * The decisions waiting on the signed-in person, in the Assistant: the same groups, Focus and answer path as Needs
 * you, rendered by the dashboard and never by the model. Each group opens on its first decision, the blocker first;
 * Back folds it to its card, and an answer returns there with its receipt.
 */
export function AssistantDecisions() {
  const sheet = useContext(AssistantSheet)
  const supported = useAttentionSupported()
  useAttentionFeed()
  useEffect(() => {
    if (supported) void refreshAttention()
  }, [supported])
  const items = useAttention((s) => s.items)
  const groups = useMemo(() => decisionGroups(items ?? []), [items])
  const answered = useAnsweredGroups(groups)
  const listed = (items ?? []).flatMap((item) => (item.question ? [item.question.id] : []))
  // Per group: the open question, or null once folded to its card; absent opens the first.
  const [open, setOpen] = useState<Record<string, string | null>>({})
  const shown = useRef(open)
  shown.current = open
  // On a phone the Assistant covers the page, so it closes when it sends the person there.
  const go = (params: Record<string, string>) => {
    useStore.getState().navigate('needs-you', params)
    if (sheet) useStore.getState().setAssistantOpen(false)
  }
  const departed = useDepartedRefusals(listed, true)
  if (groups.length + answered.length + departed.length === 0) return null
  const fold = (key: string) => setOpen((all) => ({ ...all, [key]: null }))
  const show = (key: string, questionID: string) => setOpen((all) => ({ ...all, [key]: questionID }))
  return (
    // Shares the panel's height with what sits below it: it gives way down to a floor that keeps a decision's actions,
    // which stay in view while its pictures scroll; a control scrolled into view stops above them. On a phone the floor
    // also holds a whole picture and its caption above those actions.
    <section
      aria-label="Decisions"
      className={cn(
        'flex max-h-[70%] shrink scroll-pb-24 flex-col gap-4 overflow-y-auto px-3 pt-3 [&_[data-actions]]:sticky [&_[data-actions]]:bottom-0 [&_[data-actions]]:z-10 [&_[data-actions]]:pb-3',
        sheet
          ? 'min-h-[min(34rem,60%)] [&_[data-actions]]:bg-raised [&_[data-actions]]:shadow-[0_-1rem_1rem_-0.5rem_var(--color-raised)]'
          : 'min-h-[min(6rem,20%)] [&_[data-actions]]:bg-canvas [&_[data-actions]]:shadow-[0_-1rem_1rem_-0.5rem_var(--color-canvas)]',
      )}
    >
      <AnswerRefusals listed={listed} decisions surface="assistant" onHistory={() => go({ tab: 'history' })} />
      {groups.map((group) => {
        const chosen = open[group.key]
        const question = chosen === null ? undefined : group.items.find((item) => item.question!.id === chosen)?.question!.id ?? (chosen === undefined ? group.items[0].question!.id : undefined)
        return (
          <Group
            key={group.key}
            group={group}
            question={question}
            onFold={() => fold(group.key)}
            onShow={(id) => show(group.key, id)}
            showing={(id) => {
              const now = shown.current[group.key]
              return now === id || (now === undefined && group.items[0].question!.id === id)
            }}
            onHistory={() => go({ tab: 'history' })}
          />
        )
      })}
      {answered.map((group) => (
        <ul key={group.key} className="flex flex-col">
          <DecisionGroupCard
            group={group}
            onOpen={() => undefined}
            onward={<Button variant="secondary" className="h-11 px-3" onClick={() => go({})}>Back to Needs you</Button>}
          />
        </ul>
      ))}
    </section>
  )
}
