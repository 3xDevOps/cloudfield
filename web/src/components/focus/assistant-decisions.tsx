import { useContext, useEffect, useMemo, useRef, useState } from 'react'
import { AssistantSheet } from '@/components/assistant/suggestion'
import { blocks, decisionGroups, plural, type DecisionGroup } from '@/components/focus/decisions'
import { DecisionGroupCard, OpenDecision, useAnsweredGroups, useSentAnswers } from '@/components/focus/group'
import { Button } from '@/components/ui/button'
import { refreshAttention, useAttention, useAttentionSupported } from '@/routes/needs-you/attention'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

const work = (group: DecisionGroup) => group.name ?? group.item.title

function arrival(group: DecisionGroup, answered: number): string {
  const blocking = group.items.filter((item) => blocks(item.question!)).length
  const head = answered > 0 ? `${plural(group.items.length, 'decision')} left.` : `${plural(group.items.length, 'decision')} on ${work(group)}.`
  return blocking > 0 ? `${head} ${blocking} ${blocking === 1 ? 'blocks' : 'block'} work.` : head
}

/**
 * The decisions waiting on the signed-in person, in the Assistant: the same groups, Focus and answer path as Needs
 * you, rendered by the dashboard and never by the model. Each group opens on its first decision, the blocker first;
 * Back folds it to its card, and an answer returns there with its receipt.
 */
export function AssistantDecisions() {
  const sheet = useContext(AssistantSheet)
  const supported = useAttentionSupported()
  const items = useAttention((s) => s.items)
  useEffect(() => {
    if (supported && items === null) void refreshAttention()
  }, [supported, items])
  const groups = useMemo(() => decisionGroups(items ?? []), [items])
  const answered = useAnsweredGroups(groups)
  const sent = useSentAnswers()
  // Per group: the open question, or null once folded to its card; absent opens the first.
  const [open, setOpen] = useState<Record<string, string | null>>({})
  const shown = useRef(open)
  shown.current = open
  if (groups.length + answered.length === 0) return null
  const fold = (key: string) => setOpen((all) => ({ ...all, [key]: null }))
  const show = (key: string, questionID: string) => setOpen((all) => ({ ...all, [key]: questionID }))
  return (
    // A decision's actions stay in view while its pictures scroll in the panel's share of the height.
    <section aria-label="Decisions" className={cn('flex max-h-[70%] min-h-0 shrink-0 flex-col gap-4 overflow-y-auto px-3 pt-3 [&_[data-actions]]:sticky [&_[data-actions]]:bottom-0 [&_[data-actions]]:z-10 [&_[data-actions]]:pb-3', sheet ? '[&_[data-actions]]:bg-raised' : '[&_[data-actions]]:bg-canvas')}>
      {groups.map((group) => {
        const chosen = open[group.key]
        const question = chosen === null ? undefined : group.items.find((item) => item.question!.id === chosen)?.question!.id ?? (chosen === undefined ? group.items[0].question!.id : undefined)
        return (
          <div key={group.key} className="flex flex-col gap-3">
            <p className="text-ui-sm text-text">{arrival(group, (sent[group.key] ?? []).length)}</p>
            {question ? (
              <OpenDecision
                group={group}
                questionID={question}
                onBack={() => fold(group.key)}
                onOpen={(id) => show(group.key, id)}
                showing={(id) => {
                  const now = shown.current[group.key]
                  return now === id || (now === undefined && group.items[0].question!.id === id)
                }}
              />
            ) : (
              <ul className="flex flex-col"><DecisionGroupCard group={group} onOpen={(id) => show(group.key, id)} /></ul>
            )}
          </div>
        )
      })}
      {answered.map((group) => (
        <ul key={group.key} className="flex flex-col">
          <DecisionGroupCard
            group={group}
            onOpen={() => undefined}
            onward={<Button variant="secondary" className="h-11 px-3" onClick={() => useStore.getState().navigate('needs-you', {})}>Back to Needs you</Button>}
          />
        </ul>
      ))}
    </section>
  )
}
