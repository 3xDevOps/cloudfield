import { memo, useMemo, useRef } from 'react'
import { Network } from '@/components/icons'
import { modeLabel } from '@/components/launch/modes'
import { MachineLabel, usePlacement } from '@/components/machine-label'
import { ProtectedMark } from '@/components/protected-mark'
import { Slot } from '@/components/slots'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Card, CardControls, CardFooter, CardTitle, givesWay } from '@/components/ui/card'
import { Popover, PopoverAnchor } from '@/components/ui/popover'
import { RelativeTime } from '@/components/ui/relative-time'
import { Shimmer } from '@/components/ui/shimmer'
import { StateBadge, StatusMark, type Tone } from '@/components/ui/status-dot'
import { Tooltip } from '@/components/ui/tooltip'
import { useRowResumes } from '@/lib/resume'
import { endedTurns, groupLabel, markOf, runLabel, stateLabel, stateTitle, stateWords, toneOf } from '@/lib/status'
import { useClock } from '@/lib/clock'
import { cn } from '@/lib/utils'
import { CardActionButton, homeAction, ReplyComposer, ResumeButton, setReplying, useReply } from '@/routes/board/card-action'
import type { BoardCard } from '@/routes/board/selectors'
import { useStore } from '@/store'
import { diffTotals, notCurrentLine } from '@/store/diff'
import { childRunCount, childRunsText, type TreeSummary } from '@/store/selectors'

/** Indents a wide card's description and footer under its title, past the 14px glyph and 12px gap. */
export const wideIndent = '@min-[365px]:pl-6.5'

/** What a Home card, list row and map card say about one session, read the same way for all three. */
export function useSessionFacts(card: BoardCard) {
  const { run } = card
  const now = useClock()
  const resumes = useRowResumes(run)
  const mine = useStore((s) => s.info?.member.id === run.member_id)
  const needsYou = card.group === 'needs-you'
  const state = needsYou && !card.needsYou ? 'needs-you' : card.state
  const asking = !card.needsYou && card.childRuns ? card.children[0] : undefined
  const reason = asking ? `${runLabel(asking.run)}: ${asking.reason}` : card.reason
  const wait = asking ? undefined : card.wait
  const words = stateWords({ state, reason: asking ? reason : card.reason, cause: card.cause, wait }, undefined, now)
  const label = needsYou ? stateLabel[state] : words.label
  const detail = needsYou ? reason : words.detail
  const since = needsYou ? (asking?.since ?? card.since) : run.stateChangedAt
  return {
    title: runLabel(run),
    label,
    tone: toneOf({ state, wait }),
    mark: markOf({ state, cause: card.cause }),
    description: detail && detail !== label ? detail : undefined,
    live: state === 'working',
    since,
    sentence: stateTitle({ state, reason, next: card.next, cause: card.cause, wait }, since, now),
    action: homeAction(card, resumes),
    resumes,
    owner: mine ? undefined : { name: card.owner?.display_name ?? run.member_id, member: card.owner },
  }
}

/** The badge repeats nothing: not its column's name, nor the name of the sub-group it sits in. */
export function addsToGroup(card: BoardCard, label: string, repeats?: string): boolean {
  return label !== groupLabel[card.group] && label !== repeats
}

/** The agent's logo, named, with its mode and model on hover; a click opens the session, as anywhere on its card or row. */
export function SessionAgent({ card, agentName, colored = false, className }: { card: BoardCard; agentName?: string; colored?: boolean; className?: string }) {
  const { run } = card
  const name = agentName ?? run.harness
  const navigate = useStore((s) => s.navigate)
  return (
    <Tooltip content={[name, modeLabel(run.mode), run.model].filter(Boolean).join(' / ')}>
      {/* Above the card's open overlay, so the pointer reaches its tooltip. */}
      <span role="img" aria-label={name} onClick={() => navigate('run', { runId: run.id })} className={cn('relative z-10 flex shrink-0 cursor-pointer items-center', className)}>
        <AgentGlyph agent={run.harness} colored={colored} className="size-3.25" />
      </span>
    </Tooltip>
  )
}

/** The size of a session's changes: `+a -d` with a zero count left out, the file count of a diff too large to count, or why it is not current. */
export function SessionChanges({ runId, className }: { runId: string; className?: string }) {
  const snapshot = useStore((s) => s.diffs[runId]?.snapshots[0])
  const totals = useMemo(() => diffTotals(snapshot?.files), [snapshot])
  const now = useClock()
  if (snapshot?.notCurrent) {
    return <span className={cn('shrink-0 text-state-failed', className)} title={notCurrentLine(snapshot.notCurrent, now)}>Diff not current</span>
  }
  if (snapshot?.truncated) return <span className={cn('shrink-0 tabular-nums', className)}>{snapshot.files.length} files</span>
  if (!totals || totals.additions + totals.deletions === 0) return null
  return (
    <span className={cn('flex shrink-0 gap-1.25 tabular-nums', className)}>
      {totals.additions > 0 && <span className="text-diff-add">+{totals.additions}</span>}
      {totals.deletions > 0 && <span className="text-diff-del">−{totals.deletions}</span>}
    </span>
  )
}

/** The action a card or row shows, then Resume where the session can resume. */
export function SessionActions({ card, facts, onReply }: { card: BoardCard; facts: ReturnType<typeof useSessionFacts>; onReply: () => void }) {
  return (
    <>
      {facts.action && (
        <CardControls className="shrink-0">
          <CardActionButton card={card} action={facts.action} onReply={onReply} />
        </CardControls>
      )}
      {facts.resumes && (
        <CardControls className="shrink-0">
          <ResumeButton run={card.run} size="card" />
        </CardControls>
      )}
    </>
  )
}

export const RunCard = memo(function RunCard({ card, agentName, repeats }: {
  card: BoardCard
  agentName?: string
  /** The sub-group the card sits in, whose name its badge would repeat. */
  repeats?: string
}) {
  const { run } = card
  const navigate = useStore((s) => s.navigate)
  const replying = useReply((s) => s.reply?.runId === run.id)
  const cardRef = useRef<HTMLElement>(null)
  const facts = useSessionFacts(card)
  const placed = usePlacement(run)
  const needsYou = card.group === 'needs-you'

  return (
    <Popover open={replying} onOpenChange={(open) => setReplying(run.id, open)}>
      <PopoverAnchor asChild>
        <Card ref={cardRef} data-run-id={run.id} selected={replying}>
          <div className="flex items-start gap-2">
            <SessionAgent card={card} agentName={agentName} colored className="h-5" />
            <CardTitle onOpen={() => navigate('run', { runId: run.id })}>{facts.title}</CardTitle>
            {run.protected && <ProtectedMark className="mt-1" />}
          </div>
          {facts.description && (facts.live ? <Shimmer text={facts.description} className="block truncate pl-5.25 text-ui-sm" /> : (
            <p className={cn('pl-5.25 text-ui-sm break-words', needsYou ? 'line-clamp-2 text-text' : 'truncate text-muted')}>{facts.description}</p>
          ))}
          <CardFooter
            title={facts.sentence}
            className="mt-0.5 pl-5.25"
            facts={(
              <>
                {addsToGroup(card, facts.label, repeats)
                  ? <StateBadge tone={facts.tone} mark={facts.mark} label={facts.label} title={facts.sentence} className={placed ? 'max-w-full shrink-0' : givesWay}>{facts.label}</StateBadge>
                  : card.group === 'finished' && card.state === 'ended' && <StatusMark tone={facts.tone} mark={facts.mark} label={facts.label} />}
                <RelativeTime compact at={facts.since} />
                {card.workspaceName && <span className="max-w-full min-w-0 truncate">{card.workspaceName}</span>}
                <MachineLabel run={run} className="max-w-max shrink grow basis-28" />
                {card.childRuns && <ChildRunCounts summary={card.childRuns} />}
                <SessionChanges runId={run.id} />
                <CardControls className="empty:hidden">
                  <Slot name="card:meta" run={run} />
                </CardControls>
              </>
            )}
            controls={(
              <>
                {facts.owner && <Avatar name={facts.owner.name} member={facts.owner.member} size="header" />}
                <SessionActions card={card} facts={facts} onReply={() => setReplying(run.id, true)} />
              </>
            )}
          />
        </Card>
      </PopoverAnchor>
      {replying && (
        <ReplyComposer
          card={card}
          title={facts.title}
          onDone={() => setReplying(run.id, false)}
          returnFocus={() => cardRef.current?.querySelector<HTMLElement>('[data-card-open]')?.focus()}
        />
      )}
    </Popover>
  )
})

const childStates: { key: keyof TreeSummary['counts']; tone: Tone; words: string | ((count: number) => string) }[] = [
  { key: 'needsYou', tone: 'needs-you', words: 'needs you' },
  { key: 'working', tone: 'working', words: 'working' },
  { key: 'waiting', tone: 'waiting', words: 'waiting' },
  { key: 'ended', tone: 'ended', words: endedTurns },
  { key: 'done', tone: 'done', words: 'done' },
  { key: 'failed', tone: 'failed', words: 'failed' },
]

/**
 * A session's subsessions as its sidebar row draws them: the tree mark and the total, then how many need you and how
 * many failed. The split by every state is its name and tooltip; the Session tree and Details show it in full.
 */
export function ChildRunCounts({ summary }: { summary: TreeSummary }) {
  const { counts } = summary
  const states = childStates.filter(({ key }) => counts[key] > 0)
  const name = `${childRunsText(summary)}: ${states.map(({ key, words }) => typeof words === 'string' ? `${counts[key]} ${words}` : words(counts[key])).join(', ')}`
  return (
    <span role="img" aria-label={name} title={name} className="flex shrink-0 items-center gap-2 tabular-nums">
      <span className="flex items-center gap-0.5">
        <Network aria-hidden className="size-3" />
        {childRunCount(summary)}
      </span>
      {states.filter(({ key }) => key === 'needsYou' || key === 'failed').map(({ key, tone }) => (
        <span key={key} className="flex items-center gap-1">
          <StatusMark tone={tone} size={12} />
          {counts[key]}
        </span>
      ))}
    </span>
  )
}
