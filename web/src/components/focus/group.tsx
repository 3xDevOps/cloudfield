import { create } from 'zustand'
import { ArrowRight, ChevronRight, CircleAlert, CircleCheck, FileImage, Lock, Pause } from '@/components/icons'
import { blocks, choices, pictureCount, plural, type DecisionGroup } from '@/components/focus/decisions'
import { Decision, type Sent } from '@/components/focus/decision'
import { Picture } from '@/components/focus/picture'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { RequestCard } from '@/components/ui/request-card'
import { clockTime } from '@/lib/format'
import type { AttentionItem } from '@/lib/types'
import { useStore } from '@/store'

/** The last answer sent from Focus, by group, with the group's questions at the time. */
export const useSentAnswers = create<Record<string, { sent: Sent; question: string; asked: string[] }>>(() => ({}))

/** What an answer sent from Focus to this question did, for a card that shows the question elsewhere on the page. */
export const useSentNote = (questionID: string) => useSentAnswers((s) => {
  const found = Object.values(s).find((entry) => entry.question === questionID)
  return found && receipt[found.sent.to]
})

useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) useSentAnswers.setState({}, true)
})

const receipt = {
  session: 'Answer sent to the session',
  parent: 'Answer sent to the parent session',
  late: 'Sent: the session reads it after its default',
}

function facts(item: AttentionItem): string {
  const q = item.question!
  const options = plural(q.options?.length ?? 0, 'option')
  const pictures = pictureCount(q)
  const fallback = choices(q).find((choice) => choice.id === q.default)
  const timing = fallback && q.deadline ? `Default at ${clockTime(q.deadline)} · ${fallback.letter}` : 'No deadline'
  return pictures > 0 ? `${options} · ${plural(pictures, 'picture')}` : `${options} · ${timing}`
}

function Row({ item, onOpen }: { item: AttentionItem; onOpen: (questionID: string) => void }) {
  const q = item.question!
  const thumbs = choices(q).flatMap((choice) => choice.pictures.desktop.slice(0, 1).concat(choice.pictures.desktop.length ? [] : choice.pictures.phone.slice(0, 1))).slice(0, 3)
  return (
    <li>
      <Button
        variant="ghost"
        aria-label={`Review ${q.text}`}
        onClick={() => onOpen(q.id)}
        className="h-auto min-h-11 w-full items-center justify-start gap-3 rounded-panel px-3 py-3 text-left whitespace-normal text-text coarse:h-auto"
      >
        <IconTile aria-hidden>{thumbs.length ? <FileImage className="size-4" /> : <Pause className="size-4" />}</IconTile>
        <span className="flex min-w-0 flex-1 flex-col gap-1.5">
          <span className="break-words">{q.text}</span>
          <span className="text-ui-sm text-muted">{facts(item)}</span>
          {thumbs.length > 0 && (
            <span aria-hidden className="flex gap-1.5">
              {thumbs.map((picture) => (
                <span key={`${picture.packet_id}/${picture.artifact_id}`} className="h-12 min-w-0 flex-1 overflow-hidden @2xl:h-16 @2xl:w-32 @2xl:flex-none rounded-control border border-seam bg-canvas">
                  <Picture runID={item.run_id} picture={picture} thumbnail />
                </span>
              ))}
            </span>
          )}
        </span>
        <ChevronRight aria-hidden className="size-4 shrink-0 text-muted" />
      </Button>
    </li>
  )
}

/** A session's decisions: the one that blocks work first, then the rest, each opening into Focus. */
export function DecisionGroupCard({ group, onOpen }: { group: DecisionGroup; onOpen: (questionID: string) => void }) {
  const workspace = useStore((s) => s.workspaces[group.item.workspace_id]?.name)
  // Only while the group holds no question it did not hold when the answer was sent: a later group under the same id is new.
  const last = useSentAnswers((s) => s[group.key])
  const sent = last && group.items.every((item) => last.asked.includes(item.question!.id)) ? last.sent : undefined
  const [blocker, ...rest] = group.items
  const lead = blocks(blocker.question!) ? blocker : undefined
  const others = lead ? rest : group.items
  return (
    <li data-question={group.items[0].question!.id}>
      <RequestCard
        aria-label={`Decisions for ${group.item.title}`}
        avatar={<IconTile aria-hidden><AgentGlyph agent={group.item.harness} className="size-4" /></IconTile>}
        title={group.name ?? group.item.title}
        source={[group.name && group.item.title, workspace, plural(group.items.length, 'decision')].filter(Boolean).join(' · ')}
        meta={group.item.since && <RelativeTime at={group.item.since} compact />}
        footer={(
          <div className="flex flex-col border-t border-seam">
            {sent && (
              <p role="status" className="flex items-center gap-1.5 border-b border-seam px-4 py-2.5 text-ui-sm text-state-done">
                <CircleCheck aria-hidden className="size-4" />
                {receipt[sent.to]}
              </p>
            )}
            <div className="flex flex-col gap-3 p-3 @3xl:grid @3xl:grid-cols-2 @3xl:items-center">
              {lead && (
                <div className="flex flex-col items-start gap-2 px-1 py-2">
                  <Badge tone="needs-you"><CircleAlert aria-hidden />Blocks work</Badge>
                  <p className="text-title break-words text-text">{lead.question!.text}</p>
                  {lead.question!.in_person && <p className="flex items-center gap-1.5 text-ui-sm text-muted"><Lock aria-hidden className="size-4" />Only you can answer</p>}
                  <Button className="h-11 px-3" onClick={() => onOpen(lead.question!.id)}>Review blocker<ArrowRight aria-hidden className="size-4" /></Button>
                </div>
              )}
              {others.length > 0 && (
                <ul className="flex flex-col divide-y divide-seam rounded-panel border border-seam bg-chrome">
                  {others.map((item) => <Row key={item.question!.id} item={item} onOpen={onOpen} />)}
                </ul>
              )}
            </div>
          </div>
        )}
      />
    </li>
  )
}

/** One decision of a group opened in Focus; an answer sent or a dismissal returns to the group if the person is still on it. */
export function OpenDecision({ group, questionID, onBack, onOpen }: {
  group: DecisionGroup
  questionID: string
  onBack: () => void
  onOpen: (questionID: string) => void
}) {
  const index = group.items.findIndex((item) => item.question!.id === questionID)
  const item = group.items[index]
  const blockers = group.items.filter((other) => other !== item && blocks(other.question!))
  const leave = () => {
    const route = useStore.getState().route
    if (route.name === 'needs-you' && route.params.question === questionID) onBack()
  }
  return (
    <Decision
      key={item.question!.id}
      item={item}
      position={index + 1}
      total={group.items.length}
      blockers={blockers}
      onBack={onBack}
      onReview={onOpen}
      onSent={(sent) => {
        useSentAnswers.setState({ [group.key]: { sent, question: questionID, asked: group.items.map((other) => other.question!.id) } })
        leave()
      }}
      onClosed={leave}
      onHistory={() => useStore.getState().navigate('needs-you', { tab: 'history' })}
    />
  )
}
