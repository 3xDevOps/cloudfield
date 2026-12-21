import { useId, useRef, useState, type ReactNode, type RefObject } from 'react'
import { ChevronRight } from '@/components/icons'
import { OwnerHiddenLine } from '@/components/owner-filter'
import { Button } from '@/components/ui/button'
import { CountBadge } from '@/components/ui/count-badge'
import { Skeleton } from '@/components/ui/skeleton'
import { StatusMark, type Mark, type Tone } from '@/components/ui/status-dot'
import { endedBadly, stateLabel } from '@/lib/status'
import type { MergeProposal } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { CardList, type CardEntry } from '@/routes/board/card-list'
import { MergeProposalCard } from '@/routes/board/merge-card'
import { RunCard } from '@/routes/board/run-card'
import { RunRow } from '@/routes/board/run-row'
import type { BoardCard, BoardColumn } from '@/routes/board/selectors'

export type Placeholder = 'skeleton' | 'empty' | 'none'

const heads: Record<BoardColumn['key'], { tone: Tone; mark: Mark; empty: string }> = {
  'needs-you': { tone: 'needs-you', mark: 'ask', empty: 'Nothing needs you' },
  working: { tone: 'working', mark: 'slide', empty: 'Running sessions show here' },
  review: { tone: 'review', mark: 'finish', empty: 'Sessions to review show here' },
  finished: { tone: 'done', mark: 'finish', empty: 'Finished sessions show here' },
}

/** Finished on the board, split so failures come first and the sessions to review before the rest. */
function finishedGroups(cards: BoardCard[]): { label: string; repeats: string; review?: boolean; cards: BoardCard[] }[] {
  return [
    { label: 'Failed', repeats: stateLabel.failed, cards: cards.filter((card) => card.group !== 'review' && endedBadly(card.state)) },
    { label: 'To review', repeats: stateLabel.ready, review: true, cards: cards.filter((card) => card.group === 'review') },
    { label: 'Done', repeats: stateLabel.completed, cards: cards.filter((card) => card.group !== 'review' && !endedBadly(card.state)) },
  ].filter((group) => group.cards.length > 0)
}

/**
 * One status group. On the board it is a column, a `bg-chrome` well whose cards scroll under its head and which folds
 * to a narrow strip. In the list it is a section of two-line rows in the list's own scroll, which `listScroll` names.
 */
export function Column({
  column,
  label = column.label,
  placeholder,
  ownerHidden,
  agentNames,
  listScroll,
  startsFolded = false,
  archived = false,
  actions,
  reviewAction,
  footer,
  unread = 0,
  merges = [],
}: {
  column: BoardColumn
  label?: string
  placeholder: Placeholder
  /** The owner filter hid every Working and Finished session of the workspace. */
  ownerHidden?: boolean
  agentNames: Record<string, string>
  listScroll?: RefObject<HTMLElement | null>
  startsFolded?: boolean
  /** Finished shows the archived sessions instead. */
  archived?: boolean
  actions?: ReactNode
  /** Beside the To review label of the board's Finished column. */
  reviewAction?: ReactNode
  footer?: ReactNode
  /** Cards of this column the server has not been asked for: the head counts them, and `footer` reads them. */
  unread?: number
  merges?: MergeProposal[]
}) {
  const [folded, setFolded] = useState(startsFolded)
  // Rows fade in when a person opens the group, never on the page's first render.
  const [opened, setOpened] = useState(false)
  const ownScroll = useRef<HTMLDivElement>(null)
  const bodyId = useId()
  const list = Boolean(listScroll)
  const card = (entry: BoardCard, repeats?: string) => list
    ? <RunRow card={entry} agentName={agentNames[entry.run.harness]} />
    : <RunCard card={entry} agentName={agentNames[entry.run.harness]} repeats={repeats} />
  const runs: CardEntry[] = !list && column.key === 'finished' && !archived
    ? finishedGroups(column.cards).flatMap((group) => [
      {
        key: `label:${group.label}`,
        node: (
          <div className="flex min-h-5 items-center gap-1.5 px-2 text-ui-xs text-icon-faint">
            <span>{group.label}</span>
            <span className="tabular-nums">{group.cards.length}</span>
            {group.review && reviewAction && <div className="ml-auto flex">{reviewAction}</div>}
          </div>
        ),
      },
      ...group.cards.map((entry) => ({ key: entry.run.id, node: card(entry, group.repeats) })),
    ])
    : column.cards.map((entry) => ({ key: entry.run.id, node: card(entry) }))
  const entries: CardEntry[] = [
    ...merges.map((proposal) => ({ key: `merge:${proposal.id}`, node: <MergeProposalCard proposal={proposal} /> })),
    ...runs,
  ]
  const count = column.cards.length + merges.length + unread
  const head = heads[column.key]
  const empty = count === 0 && placeholder === 'empty'

  const body = (
    <div id={bodyId} className={cn('flex min-w-0 flex-col', opened && 'motion-safe:animate-fade-in')}>
      <CardList entries={entries} scrollRef={listScroll ?? ownScroll} rows={list} />
      {count === 0 && placeholder === 'skeleton' && (list ? <RowSkeletons /> : <CardSkeletons />)}
      {empty && (ownerHidden
        ? <OwnerHiddenLine className={cn(list ? 'px-2.5 py-2' : 'grid min-h-18 place-items-center rounded-card px-3 text-center ring-1 ring-text/(--tone-wash) ring-inset')} />
        : <p className={cn('text-ui-sm text-icon-faint', list ? 'px-2.5 py-2' : 'grid min-h-18 place-items-center rounded-card px-3 text-center ring-1 ring-text/(--tone-wash) ring-inset')}>{archived ? 'Archived sessions show here' : head.empty}</p>)}
      {footer}
    </div>
  )
  const heading = (
    <h2 className="min-w-0 flex-1">
      <Button
        variant="ghost"
        size="sm"
        aria-expanded={!folded}
        aria-controls={bodyId}
        onClick={() => {
          setOpened(folded)
          setFolded(!folded)
        }}
        className={cn(
          focusRingInset,
          'w-full justify-start gap-1.75 px-1 font-normal hover:not-aria-disabled:bg-hover-chrome',
          !list && folded && 'h-auto w-8 flex-col gap-2.5 py-2',
        )}
      >
        {list && <ChevronRight aria-hidden className={cn('size-3.5 text-icon-faint transition-transform duration-200 ease-standard motion-reduce:transition-none', !folded && 'rotate-90')} />}
        <StatusMark tone={head.tone} mark={head.mark} still />
        <span className={cn('truncate text-eyebrow text-muted', !list && folded && '[writing-mode:vertical-rl]')}>{label}</span>{' '}
        {column.key === 'needs-you' ? count > 0 && <CountBadge tone="needs-you">{count}</CountBadge> : <CountBadge>{count}</CountBadge>}
      </Button>
    </h2>
  )

  if (list) {
    return (
      <section aria-label={column.label} className="flex min-w-0 flex-col">
        <div className="flex h-9 shrink-0 items-center gap-0.5 pt-1 coarse:h-11">
          {heading}
          {actions && <div className="flex shrink-0">{actions}</div>}
        </div>
        {!folded && body}
      </section>
    )
  }
  return (
    <section
      aria-label={column.label}
      className={cn(
        'flex min-h-0 min-w-0 flex-col overflow-hidden rounded-column border border-transparent bg-chrome px-0.75 pt-0.5 pb-0.75 ring-1 ring-text/(--tone-wash) ring-inset',
        folded ? 'w-10.5 flex-none items-center self-stretch' : 'max-h-full flex-1 basis-0',
      )}
    >
      <div className={cn('flex shrink-0 items-center gap-0.5 pl-0.5', folded ? 'flex-col py-0.5' : 'h-8.5 coarse:h-11')}>
        {heading}
        {actions && !folded && <div className="flex shrink-0">{actions}</div>}
      </div>
      {!folded && (
        <div ref={ownScroll} className="-mx-0.75 min-h-0 overflow-x-hidden overflow-y-auto px-0.75">
          {body}
        </div>
      )}
    </section>
  )
}

function CardSkeletons() {
  return (
    <div aria-hidden className="flex flex-col gap-1.5 pb-1.5">
      {[0, 1].map((index) => (
        <div key={index} className="flex flex-col gap-2.5 rounded-card bg-canvas px-3.5 pt-3.5 pb-2.5 shadow-card">
          <Skeleton className="h-2.5 w-3/5 rounded-full" />
          <Skeleton className="h-2.5 w-2/5 rounded-full" />
          <div className="flex items-center justify-between">
            <Skeleton className="h-2.5 w-6 rounded-full" />
            <Skeleton className="h-6.5 w-14 rounded-control" />
          </div>
        </div>
      ))}
    </div>
  )
}

function RowSkeletons() {
  return (
    <div aria-hidden className="flex flex-col">
      {[0, 1, 2].map((index) => (
        <div key={index} className="flex h-13 items-center gap-3 px-2.5">
          <Skeleton className="size-3.5 rounded-full" />
          <div className="flex flex-1 flex-col gap-2">
            <Skeleton className="h-2.5 w-3/5 rounded-full" />
            <Skeleton className="h-2.5 w-2/5 rounded-full" />
          </div>
          <Skeleton className="h-2.5 w-6 rounded-full" />
        </div>
      ))}
    </div>
  )
}
