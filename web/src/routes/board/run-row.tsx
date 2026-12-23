import { memo, useRef } from 'react'
import { ProtectedMark } from '@/components/protected-mark'
import { Slot } from '@/components/slots'
import { Avatar } from '@/components/ui/avatar'
import { CardControls, CardTitle, givesWay } from '@/components/ui/card'
import { Popover, PopoverAnchor } from '@/components/ui/popover'
import { RelativeTime } from '@/components/ui/relative-time'
import { Shimmer } from '@/components/ui/shimmer'
import { StateBadge, StatusMark } from '@/components/ui/status-dot'
import { cn } from '@/lib/utils'
import { ReplyComposer, setReplying, useReply } from '@/routes/board/card-action'
import { addsToGroup, ChildRunCounts, SessionActions, SessionAgent, SessionChanges, useSessionFacts } from '@/routes/board/run-card'
import type { BoardCard } from '@/routes/board/selectors'
import { useStore } from '@/store'

/**
 * Columns of a list row: the agent drops under 1024px of list, the owner under 768px, the changes and age under 512px,
 * each then shown in the line under the title. The header row shares them. The last holds the plugins' controls, such
 * as an overlap count, then the action and Resume.
 */
export const listColumns = {
  agent: 'w-34 @max-5xl:hidden',
  owner: 'w-30 @max-3xl:hidden',
  changes: 'w-22 justify-end text-right @max-lg:hidden',
  age: 'w-10 justify-end text-right @max-lg:hidden',
  actions: 'w-48 justify-end @max-lg:w-auto',
}

/** The list's column names, over its first group. */
export function ListHeader() {
  return (
    <div aria-hidden className="flex h-9 items-center gap-3 border-b border-seam pr-2 pl-2.5 text-ui-sm text-icon-faint @max-lg:hidden">
      <span className="min-w-0 flex-1 truncate pl-6.5">Session</span>
      <span className={cn('truncate', listColumns.agent)}>Agent</span>
      <span className={cn('truncate', listColumns.owner)}>Owner</span>
      <span className={cn('flex truncate', listColumns.changes)}>Changes</span>
      <span className={cn('flex truncate', listColumns.age)}>Age</span>
      <span className={listColumns.actions} />
    </div>
  )
}

/** What a session waits on: one line in the table, whole on lines of its own in a narrow list, where no tooltip shows the rest. */
const waitText = 'min-w-0 break-words text-muted @lg:max-w-max @lg:grow @lg:basis-0 @lg:truncate @max-lg:order-last @max-lg:line-clamp-4 @max-lg:basis-full'

/** A session as a two-line row of the list: what the board card says, in columns. */
export const RunRow = memo(function RunRow({ card, agentName }: { card: BoardCard; agentName?: string }) {
  const { run } = card
  const navigate = useStore((s) => s.navigate)
  const replying = useReply((s) => s.reply?.runId === run.id)
  const rowRef = useRef<HTMLElement>(null)
  const facts = useSessionFacts(card)
  const needsYou = card.group === 'needs-you'

  return (
    <Popover open={replying} onOpenChange={(open) => setReplying(run.id, open)}>
      <PopoverAnchor asChild>
        <article
          ref={rowRef}
          data-run-id={run.id}
          data-selected={replying || undefined}
          className={cn(
            'group/card relative flex min-h-13 min-w-0 items-center gap-3 rounded-control py-2 pr-2 pl-2.5 transition-colors motion-reduce:transition-none coarse:min-h-15.5',
            replying ? 'bg-selection' : 'hover:bg-hover',
          )}
        >
          <StatusMark tone={facts.tone} mark={facts.mark} label={facts.label} className="self-center" />
          <div className="flex min-w-0 flex-1 flex-col gap-0.5">
            <div className="flex min-w-0 items-center gap-1.5">
              <CardTitle onOpen={() => navigate('run', { runId: run.id })} className="line-clamp-1 after:rounded-control">{facts.title}</CardTitle>
              {run.protected && <ProtectedMark />}
            </div>
            {/* The badge and what the session does take only the room left, so they truncate in place; a fact that still does not fit flows to the next line. */}
            <div data-flow title={facts.sentence} className="flex min-h-4.5 min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 text-ui-sm">
              <SessionAgent card={card} agentName={agentName} className="@5xl:hidden" />
              {addsToGroup(card, facts.label) && <StateBadge tone={facts.tone} mark={facts.mark} className={givesWay}>{facts.label}</StateBadge>}
              <RelativeTime compact at={facts.since} className="shrink-0 text-muted tabular-nums @lg:hidden" />
              {facts.description && (facts.live ? <Shimmer text={facts.description} className="block min-w-0 max-w-max grow basis-0 truncate" /> : (
                <span className={facts.waits ? waitText : cn('min-w-0 max-w-max grow basis-0 truncate', facts.still && '@lg:max-w-1/3 @lg:grow-0 @lg:basis-auto', needsYou ? 'text-text' : 'text-muted')}>{facts.description}</span>
              ))}
              {facts.still && facts.description && <span aria-hidden className="text-icon-faint @max-lg:hidden">/</span>}
              {facts.still && <span className={waitText}>{facts.still}</span>}
              {card.workspaceName && <span className="max-w-1/3 shrink-0 truncate text-muted">{card.workspaceName}</span>}
              {card.childRuns && <span className="shrink-0 text-muted"><ChildRunCounts summary={card.childRuns} /></span>}
              {facts.owner && <Avatar name={facts.owner.name} member={facts.owner.member} className="@3xl:hidden" />}
              <SessionChanges runId={run.id} className="tabular-nums @lg:hidden" />
            </div>
          </div>
          <span className={cn('flex min-w-0 items-center gap-1.5 text-ui-sm text-muted', listColumns.agent)}>
            <SessionAgent card={card} agentName={agentName} />
            <span className="truncate" aria-hidden>{agentName ?? run.harness}</span>
          </span>
          <span className={cn('flex min-w-0 items-center gap-1.5 text-ui-sm text-muted', listColumns.owner)}>
            {facts.owner && (
              <>
                <Avatar name={facts.owner.name} member={facts.owner.member} />
                <span className="truncate" aria-hidden>{facts.owner.name}</span>
              </>
            )}
          </span>
          <span className={cn('flex text-ui-sm text-muted', listColumns.changes)}>
            <SessionChanges runId={run.id} className="truncate" />
          </span>
          <span className={cn('flex text-ui-sm text-muted tabular-nums', listColumns.age)}>
            <RelativeTime compact at={facts.since} />
          </span>
          <span className={cn('flex items-center gap-2', listColumns.actions)}>
            {/* Beside the action, not under the title, where its finger-sized target would cover the title. */}
            <CardControls className="shrink-0 text-ui-sm empty:hidden">
              <Slot name="card:meta" run={run} />
            </CardControls>
            <SessionActions card={card} facts={facts} onReply={() => setReplying(run.id, true)} />
          </span>
        </article>
      </PopoverAnchor>
      {replying && (
        <ReplyComposer
          card={card}
          title={facts.title}
          onDone={() => setReplying(run.id, false)}
          returnFocus={() => rowRef.current?.querySelector<HTMLElement>('[data-card-open]')?.focus()}
        />
      )}
    </Popover>
  )
})
