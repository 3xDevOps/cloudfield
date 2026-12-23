import { useEffect, type ReactNode } from 'react'
import { create } from 'zustand'
import { ArrowRight, ChevronRight, CircleAlert, CircleCheck, CircleHelp, FileImage, Lock, TriangleAlert } from '@/components/icons'
import { blocks, choices, pictureCount, plural, type DecisionGroup } from '@/components/focus/decisions'
import { Decision, type Sent } from '@/components/focus/decision'
import { Picture } from '@/components/focus/picture'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { listedRequest, RequestCard } from '@/components/ui/request-card'
import { StateBadge } from '@/components/ui/status-dot'
import { clockTime } from '@/lib/format'
import type { AttentionItem, QuestionPicture } from '@/lib/types'
import { cn, focusRing } from '@/lib/utils'
import { onWorkspaceLost } from '@/routes/needs-you/ask-card'
import { IgnoreButton, useQueued } from '@/routes/needs-you/queue'
import { useStore } from '@/store'

/** An answer sent from Focus, with the question as it was answered and every question its batch of the group held. */
interface Receipt {
  item: AttentionItem
  sent: Sent
  asked: string[]
}

/** The answers sent from Focus, by group, newest first, shown on the group for the rest of the visit. */
export const useSentAnswers = create<Record<string, Receipt[]>>(() => ({}))

/** What an answer sent from Focus to this question did, for a card that shows the question elsewhere on the page. */
export const useSentNote = (questionID: string) => useSentAnswers((s) => {
  const found = Object.values(s).flat().find((receipt) => receipt.item.question!.id === questionID)
  return found && sentTo[found.sent.to]
})

/** Each group's batch: the questions it held when first shown here, joined by any that arrive while one of them still waits. A group sharing none of them is a new batch. */
export const useBatches = create<Record<string, string[]>>(() => ({}))

const joined = (batch: string[] | undefined, ids: string[]) =>
  ids.length === 0 ? batch ?? [] : batch && ids.some((id) => batch.includes(id)) ? [...new Set([...batch, ...ids])] : ids

function useBatch(group: DecisionGroup) {
  const ids = (group.batch ?? group.items).map((item) => item.question!.id).join('\n')
  useEffect(() => {
    if (ids) useBatches.setState((all) => ({ [group.key]: joined(all[group.key], ids.split('\n')) }))
  }, [group.key, ids])
}

useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) {
    useSentAnswers.setState({}, true)
    useBatches.setState({}, true)
    return
  }
  // Receipts of a workspace the person no longer reaches go with it.
  if (state.workspaces === previous.workspaces) return
  const all = useSentAnswers.getState()
  const kept = Object.fromEntries(Object.entries(all).filter(([, receipts]) => state.workspaces[receipts[0].item.workspace_id] !== undefined))
  if (Object.keys(kept).length !== Object.keys(all).length) useSentAnswers.setState(kept, true)
})

onWorkspaceLost((lost) => {
  const all = useBatches.getState()
  if (!Object.values(all).flat().some((id) => lost.has(id))) return
  useBatches.setState(Object.fromEntries(Object.entries(all).map(([key, ids]) => [key, ids.filter((id) => !lost.has(id))]).filter(([, ids]) => ids.length > 0)), true)
})

const sentTo = {
  session: 'Answer sent to the session',
  parent: 'Answer sent to the parent session',
  late: 'Sent: the session reads it after its default',
}

function facts(item: AttentionItem): string {
  const q = item.question!
  const options = plural(q.options?.length ?? 0, 'option')
  const pictures = pictureCount(q)
  const fallback = choices(q).find((choice) => choice.id === q.default)
  const timing = fallback && q.deadline ? `Default ${fallback.letter} at ${clockTime(q.deadline)}` : 'No deadline'
  return pictures > 0 ? `${options} / ${plural(pictures, 'picture')}` : `${options} / ${timing}`
}

function proofOf(sent: Sent): string | undefined {
  if (sent.kind !== 'option') return undefined
  const { desktop, phone } = sent.choice.pictures
  const revision = (pictures: QuestionPicture[]) => {
    const known = pictures[0]?.verified && pictures[0].revision
    return known ? known.slice(0, 7) : 'Revision unknown'
  }
  if (desktop.length && phone.length && revision(desktop) === revision(phone)) return `Desktop and phone at ${revision(desktop)}`
  return [desktop.length > 0 && `Desktop at ${revision(desktop)}`, phone.length > 0 && `Phone at ${revision(phone)}`].filter(Boolean).join(', ') || undefined
}

function ReceiptRow({ receipt, to }: { receipt: Receipt; to: boolean }) {
  const { item, sent } = receipt
  const thumb = sent.kind === 'option' ? sent.choice.pictures.desktop[0] ?? sent.choice.pictures.phone[0] : undefined
  const proof = proofOf(sent)
  return (
    <li className="flex items-center gap-3 bg-state-done/(--tone-wash) px-3 py-3">
      <IconTile aria-hidden className="bg-state-done-soft text-state-done shadow-none"><CircleCheck className="size-4" /></IconTile>
      <span className="flex min-w-0 flex-1 flex-col gap-1">
        <span className="break-words text-text">{item.question!.text}</span>
        <span className="break-words text-ui-sm text-state-done">{sent.kind === 'option' ? `Confirmed ${sent.choice.letter}, ${sent.choice.label}` : 'Answered in words'}</span>
        {sent.kind === 'option' && sent.outdated && <span className="flex items-start gap-1.5 text-ui-sm text-text"><span className="flex h-lh shrink-0 items-center"><TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" /></span>{`Pictures were out of date: ${sent.outdated}`}</span>}
        {sent.kind === 'words' && <span className="text-ui-sm break-words whitespace-pre-wrap text-muted">{sent.text}</span>}
        {proof && <span className="text-ui-sm text-muted">{proof}</span>}
        {to && <span className="text-ui-sm text-muted">{sentTo[sent.to]}</span>}
      </span>
      {thumb && (
        <span aria-hidden className="hidden h-14 w-28 shrink-0 overflow-hidden rounded-control border border-seam bg-soft @2xl:block">
          <Picture runID={item.run_id} picture={thumb} thumbnail />
        </span>
      )}
    </li>
  )
}

function Row({ item, onOpen }: { item: AttentionItem; onOpen: (questionID: string) => void }) {
  const q = item.question!
  const thumbs = choices(q).flatMap((choice) => choice.pictures.desktop.slice(0, 1).concat(choice.pictures.desktop.length ? [] : choice.pictures.phone.slice(0, 1))).slice(0, 3)
  return (
    <li className="flex min-w-0 items-center">
      <Button
        variant="ghost"
        aria-label={`Review ${q.text}`}
        onClick={() => onOpen(q.id)}
        className="h-auto min-h-11 min-w-0 flex-1 items-center justify-start gap-3 rounded-panel px-3 py-3 text-left whitespace-normal text-text coarse:h-auto"
      >
        <IconTile aria-hidden>{thumbs.length ? <FileImage className="size-4" /> : <CircleHelp className="size-4" />}</IconTile>
        <span className="flex min-w-0 flex-1 flex-col gap-1.5">
          <span className="break-words">{q.text}</span>
          <span className="text-ui-sm text-muted">{facts(item)}</span>
          {thumbs.length > 0 && (
            <span aria-hidden className="flex gap-1.5">
              {thumbs.map((picture) => (
                <span key={`${picture.packet_id}/${picture.artifact_id}`} className="h-12 min-w-0 flex-1 overflow-hidden @2xl:h-16 @2xl:w-32 @2xl:flex-none rounded-control border border-seam bg-soft">
                  <Picture runID={item.run_id} picture={picture} thumbnail />
                </span>
              ))}
            </span>
          )}
        </span>
        <ChevronRight aria-hidden className="size-4 shrink-0 text-muted" />
      </Button>
      <IgnoreButton id={q.id} label={q.text} />
    </li>
  )
}

/** The receipts of the group's current batch: a later group under the same id that shares none of its questions is new. */
export function useBatchReceipts(group: DecisionGroup): Receipt[] {
  const batch = joined(useBatches((s) => s[group.key]), group.items.map((item) => item.question!.id))
  const receipts = useSentAnswers((s) => s[group.key])
  return (receipts ?? []).filter((receipt) => receipt.asked.some((id) => batch.includes(id)))
}

/** Where a group's current batch stands, counted the same wherever the group shows. */
export function useGroupTally(group: DecisionGroup) {
  useBatch(group)
  const batch = joined(useBatches((s) => s[group.key]), group.items.map((item) => item.question!.id))
  const sent = useBatchReceipts(group)
  // A question the server still lists still waits, whatever was sent to it.
  const waiting = group.items
  const receipts = sent.filter((receipt) => !waiting.some((item) => item.question!.id === receipt.item.question!.id))
  // The batch's questions; one that defaulted, was withdrawn or was answered by someone else counts, unanswered here.
  const members = new Set([...batch, ...sent.flatMap((receipt) => receipt.asked)])
  const total = members.size
  const done = waiting.length === 0 && [...members].every((id) => receipts.some((receipt) => receipt.item.question!.id === id))
  return { sent, receipts, waiting, done, tally: receipts.length ? `${receipts.length} of ${total} answered` : plural(total, 'decision') }
}

/** A session's decisions: the one that blocks work first, then the rest, each opening into Focus. */
export function DecisionGroupCard({ group, onOpen, onward, lineage }: {
  group: DecisionGroup
  onOpen: (questionID: string) => void
  /** A way on, beside the line that says every decision was answered. */
  onward?: ReactNode
  lineage?: ReactNode
}) {
  const workspace = useStore((s) => s.workspaces[group.item.workspace_id]?.name)
  const { sent, receipts, waiting, done, tally } = useGroupTally(group)
  const destinations = new Set(sent.map((receipt) => receipt.sent.to))
  const queued = useQueued(group.key, true)
  const lead = waiting[0] && blocks(waiting[0].question!) ? waiting[0] : undefined
  const others = lead ? waiting.slice(1) : waiting
  return (
    <li data-question={group.item.question!.id} tabIndex={-1} className={cn(focusRing, 'rounded-card')} {...queued.item}>
      <RequestCard
        aria-label={`Decisions for ${group.item.title}`}
        className={listedRequest(queued.held)}
        avatar={<IconTile aria-hidden className="size-8"><AgentGlyph agent={group.item.harness} colored className="size-4" /></IconTile>}
        title={group.name ?? group.item.title}
        source={(
          <span className="min-w-0 break-words">
            {group.item.since && <><RelativeTime at={group.item.since} />{' / '}</>}
            {[group.name && group.item.title, workspace, tally].filter(Boolean).join(' / ')}
          </span>
        )}
        lineage={lineage}
        badge={waiting.length > 0 ? <StateBadge tone="needs-you">Question</StateBadge> : undefined}
        footer={(
          <div className="flex flex-col border-t border-seam">
            {destinations.size === 1 && (
              <p role="status" className="flex items-center gap-1.5 border-b border-seam px-4 py-2.5 text-ui-sm text-state-done">
                <CircleCheck aria-hidden className="size-4" />
                {sentTo[sent[0].sent.to]}
              </p>
            )}
            {done && (
              <div className="flex flex-wrap items-center justify-between gap-2 px-4 pt-3">
                <p className="text-ui-sm text-text">All decisions answered.</p>
                {onward}
              </div>
            )}
            <div className="flex flex-col gap-3 p-3 @3xl:grid @3xl:grid-cols-2 @3xl:items-center">
              {lead && (
                <div className="flex flex-col items-start gap-2 px-1 py-2">
                  <Badge tone="needs-you"><CircleAlert aria-hidden />Blocks work</Badge>
                  <p className="text-title break-words text-text">{lead.question!.text}</p>
                  {lead.question!.in_person && <p className="flex items-center gap-1.5 text-ui-sm text-muted"><Lock aria-hidden className="size-4" />Only you can answer</p>}
                  <div className="flex flex-wrap items-center gap-2">
                    <Button onClick={() => onOpen(lead.question!.id)}>Review blocker<ArrowRight aria-hidden /></Button>
                    <IgnoreButton id={lead.question!.id} label={lead.question!.text} />
                  </div>
                </div>
              )}
              {others.length + receipts.length > 0 && (
                <ul className="flex flex-col divide-y divide-seam overflow-hidden rounded-panel border border-seam">
                  {receipts.map((receipt) => <ReceiptRow key={receipt.item.question!.id} receipt={receipt} to={destinations.size > 1} />)}
                  {others.map((item) => <Row key={item.question!.id} item={item} onOpen={onOpen} />)}
                </ul>
              )}
            </div>
            {queued.later && <div className="flex px-3 pb-3">{queued.later}</div>}
          </div>
        )}
      />
    </li>
  )
}

/** Groups whose every decision was answered here this visit, so their receipts stay after the questions leave the list. */
export function useAnsweredGroups(live: DecisionGroup[]): DecisionGroup[] {
  const sent = useSentAnswers()
  return Object.entries(sent)
    .filter(([key]) => !live.some((group) => group.key === key))
    .map(([key, receipts]) => ({ key, item: receipts[0].item, name: receipts[0].item.question!.group?.name, items: [] }))
}

const shownInNeedsYou = (questionID: string) => {
  const route = useStore.getState().route
  return route.name === 'needs-you' && route.params.question === questionID
}

/** One decision of a group opened in Focus; an answer sent or a dismissal returns to the group if the person is still on it. */
export function OpenDecision({ group, questionID, stepped, onBack, onOpen, showing = shownInNeedsYou, surface = 'needs-you', onHistory = () => useStore.getState().navigate('needs-you', { tab: 'history' }) }: {
  group: DecisionGroup
  questionID: string
  /** As `Decision` takes it. */
  stepped?: boolean
  onBack: () => void
  onOpen: (questionID: string) => void
  /** Whether the place that opened it still shows this question, so a late outcome does not move the person. */
  showing?: (questionID: string) => boolean
  /** Past questions, where an answer given elsewhere shows. */
  onHistory?: () => void
  /** Where it is shown, as `Decision` takes it. */
  surface?: string
}) {
  const index = group.items.findIndex((item) => item.question!.id === questionID)
  const item = group.items[index]
  const blockers = group.items.filter((other) => other !== item && blocks(other.question!))
  useBatch(group)
  const leave = () => {
    if (showing(questionID)) onBack()
  }
  return (
    <Decision
      key={item.question!.id}
      item={item}
      position={index + 1}
      total={group.items.length}
      blockers={blockers}
      stepped={stepped}
      onBack={onBack}
      onReview={onOpen}
      onSent={(sent) => {
        const ids = joined(useBatches.getState()[group.key], group.items.map((other) => other.question!.id))
        useSentAnswers.setState((all) => {
          // Receipts of this batch carry its whole membership; an earlier batch under the same id is dropped.
          const batch = (all[group.key] ?? []).filter((receipt) => receipt.asked.some((id) => ids.includes(id)))
          const asked = [...new Set([...ids, ...batch.flatMap((receipt) => receipt.asked)])]
          return { [group.key]: [{ item, sent, asked }, ...batch.filter((receipt) => receipt.item.question!.id !== item.question!.id).map((receipt) => ({ ...receipt, asked }))] }
        })
        leave()
      }}
      onClosed={leave}
      onHistory={onHistory}
      surface={surface}
    />
  )
}
