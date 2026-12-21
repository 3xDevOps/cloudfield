import { DecisionGroupCard } from '@/components/focus/group'
import type { DecisionGroup } from '@/components/focus/decisions'
import type { AttentionItem } from '@/lib/types'
import { AskCard } from '@/routes/needs-you/ask-card'
import { AssistantCardRow } from '@/routes/needs-you/assistant-card-row'
import { leadLine } from '@/routes/needs-you/lead-line'
import { AttentionCard, attentionKey } from '@/routes/needs-you/request'
import { useStore } from '@/store'

/** The list's key for an item: a question, a card and a carried request are their own, any other request its session's. */
export const keyOf = (item: AttentionItem) => item.question?.id ?? item.card?.id ?? attentionKey(item)

export function DecisionCard({ group }: { group: DecisionGroup }) {
  const navigate = useStore((s) => s.navigate)
  const run = useStore((s) => s.runs[group.item.run_id])
  return <DecisionGroupCard group={group} onOpen={(question) => navigate('needs-you', { question })} lineage={leadLine(run)} />
}

/**
 * One waiting item, answered where it shows: a group of decisions, a question, an Assistant card or a session's
 * request. `focused` is the question a link opened; `linked` the route that links to a carried request.
 */
export function WaitingCard({ item, group, focused, linked }: {
  item: AttentionItem
  group?: DecisionGroup
  focused?: string
  linked?: { params: Record<string, string | undefined> }
}) {
  if (group) return <DecisionCard group={group} />
  if (item.question) return <AskCard item={item} focused={item.question.id === focused} />
  if (item.kind === 'assistant_card' && item.card) return <AssistantCardRow item={item} card={item.card} />
  return <AttentionCard item={item} focus={item.request?.carry === true && item.request.id === linked?.params.request ? linked : undefined} />
}
