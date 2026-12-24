import { dequal } from 'dequal'
import { memo, useRef, useState } from 'react'
import { ChevronRight } from '@/components/icons'
import { Slot } from '@/components/slots'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { Card, CardControls, CardTitle } from '@/components/ui/card'
import { Popover, PopoverAnchor } from '@/components/ui/popover'
import { RelativeTime } from '@/components/ui/relative-time'
import { Shimmer } from '@/components/ui/shimmer'
import { StateBadge, StatusMark } from '@/components/ui/status-dot'
import { cn } from '@/lib/utils'
import { ReplyComposer } from '@/routes/board/card-action'
import { SessionActions, SessionAgent, SessionChanges, useSessionFacts } from '@/routes/board/run-card'
import type { MapCard } from '@/routes/board/selectors'
import { useStore } from '@/store'

interface FoldProps {
  unitKey: string
  /** The subsessions the fold hides or shows: those the map holds, which `partial` says are not all of them. */
  childRuns: number
  partial: boolean
  hidden: number
  hiddenNeedsYou: number
  controls: string
  onFold: (unitKey: string, fold: boolean) => void
}

/** A session on the Map: the board card in a fixed box, with its state always named and its subsessions' fold. */
export const MapNodeCard = memo(function MapNodeCard({ card, agentName, showOwner, fold }: {
  card: MapCard
  agentName?: string
  showOwner: boolean
  fold?: FoldProps
}) {
  const { run } = card
  const navigate = useStore((s) => s.navigate)
  const [replying, setReplying] = useState(false)
  const cardRef = useRef<HTMLElement>(null)
  const facts = useSessionFacts(card)
  const needsYou = card.group === 'needs-you'
  const owner = card.owner?.display_name ?? run.member_id
  // The card's height is fixed: two lines under the title leave it one.
  const twoLines = facts.waits || facts.still !== undefined
  // Grows from nothing, so it truncates instead of pushing the change size or a control onto the clipped line.
  const where = [run.model, card.workspaceName].filter(Boolean).join(' / ')

  return (
    <Popover open={replying} onOpenChange={setReplying}>
      <PopoverAnchor asChild>
        <Card ref={cardRef} data-run-id={run.id} selected={replying} className="h-full">
          <div className="flex min-w-0 items-start gap-2">
            <SessionAgent card={card} agentName={agentName} colored className="h-5" />
            <CardTitle onOpen={() => navigate('run', { runId: run.id })} className={twoLines ? 'line-clamp-1' : undefined}>{facts.title}</CardTitle>
            {fold && (
              // In the head, where the sidebar puts a parent's fold, so the footer's facts keep their room.
              <CardControls className="-my-0.75 ml-auto shrink-0">
                <FoldButton label={facts.title} {...fold} />
              </CardControls>
            )}
          </div>
          {facts.description && (facts.live ? <Shimmer text={facts.description} className="block truncate pl-5.25 text-ui-sm" /> : (
            <p className={cn('pl-5.25 text-ui-sm', facts.waits ? 'line-clamp-2 break-words' : 'truncate', needsYou ? 'text-text' : 'text-muted')}>{facts.description}</p>
          ))}
          {facts.still && <p className={cn('pl-5.25 text-ui-sm text-muted', facts.description ? 'truncate' : 'line-clamp-2 break-words')}>{facts.still}</p>}
          <div className="mt-auto flex h-6.5 min-w-0 items-center gap-2 text-ui-sm text-icon-faint">
            <StateBadge tone={facts.tone} mark={facts.mark} title={facts.sentence} className="max-w-2/5">{facts.label}</StateBadge>
            <span className="flex h-4.5 min-w-0 flex-1 flex-wrap items-center gap-x-2 overflow-hidden tabular-nums">
              <RelativeTime compact at={facts.since} />
              {where && <span title={where} className="max-w-fit min-w-0 grow basis-0 truncate">{where}</span>}
              <SessionChanges runId={run.id} />
              <CardControls className="empty:hidden">
                <Slot name="card:meta" run={run} compact />
              </CardControls>
            </span>
            {showOwner && <Avatar name={owner} member={card.owner} size="header" />}
            <SessionActions card={card} facts={facts} onReply={() => setReplying(true)} />
          </div>
        </Card>
      </PopoverAnchor>
      {replying && (
        <ReplyComposer
          card={card}
          title={facts.title}
          onDone={() => setReplying(false)}
          returnFocus={() => cardRef.current?.querySelector<HTMLElement>('[data-card-open]')?.focus()}
        />
      )}
    </Popover>
  )
}, dequal)

function FoldButton({ label, unitKey, childRuns, partial, hidden, hiddenNeedsYou, controls, onFold }: FoldProps & { label: string }) {
  const folded = hidden > 0
  return (
    <Button
      variant="ghost"
      size="card"
      data-map-fold
      aria-expanded={!folded}
      aria-controls={controls}
      aria-label={folded ? `Expand the subsessions of ${label}, ${hidden} hidden` : `Collapse the subsessions of ${label}`}
      // The Map draws below 100%, so the hit area grows as labels do and stays 24px tall on screen.
      className={cn("relative gap-1 px-1.5 font-normal text-muted tabular-nums after:absolute after:inset-x-0 after:top-1/2 after:h-[calc(--spacing(6)*var(--map-label-scale,1)/0.9)] after:-translate-y-1/2 after:content-['']", hiddenNeedsYou > 0 && 'text-state-needs-you')}
      onClick={() => onFold(unitKey, !folded)}
    >
      {hiddenNeedsYou > 0 && <StatusMark tone="needs-you" size={12} />}
      {folded ? `+${hidden}` : partial ? `${childRuns} shown` : childRuns}
      {hiddenNeedsYou > 0 && <>{' '}<span className="text-icon-faint">/</span>{` ${hiddenNeedsYou} need you`}</>}
      <ChevronRight aria-hidden className={cn('size-3 transition-transform duration-200 ease-standard motion-reduce:transition-none', !folded && 'rotate-90')} />
    </Button>
  )
}
