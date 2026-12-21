import { useRef, useState, type ReactNode } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { ChevronDown, Users } from '@/components/icons'
import { reopen } from '@/components/failure'
import { Button } from '@/components/ui/button'
import { Kbd } from '@/components/ui/kbd'
import { ListRow } from '@/components/ui/list-row'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { RelativeTime } from '@/components/ui/relative-time'
import { StatusMark } from '@/components/ui/status-dot'
import { shortcutLabel } from '@/lib/keybindings'
import { memberName } from '@/lib/member-name'
import { markOf, runLabel, stateDetail, stateTone } from '@/lib/status'
import type { MergeProposal } from '@/lib/types'
import type { BoardCard } from '@/routes/board/selectors'
import { useStore } from '@/store'

/**
 * Home's summary row, over every view: what needs you and what failed as chips that list them, how many work and how
 * many are paused, the key to the next that needs you, then the view's own options at the trailing end. `failedLeft`
 * failed sessions are not loaded yet; `onPick` opens or shows a session picked from a chip's list.
 */
export function SummaryRow({ needsYou, merges = [], failed, failedLeft = 0, working, paused, onPick, children }: {
  needsYou: BoardCard[]
  merges?: MergeProposal[]
  failed: BoardCard[]
  failedLeft?: number
  working: number
  paused: number
  onPick: (card: BoardCard) => void
  children?: ReactNode
}) {
  const singleKeys = useStore((s) => s.singleKeyShortcuts)
  const waiting = needsYou.length + merges.length
  return (
    <div className="@container flex min-h-7 shrink-0 flex-wrap items-center gap-x-2 gap-y-2">
      <Chip kind="needs-you" cards={needsYou} merges={merges} onPick={onPick} />
      <Chip kind="failed" cards={failed} unread={failedLeft} onPick={onPick} />
      {working + paused > 0 && (
        <span className="flex h-7 shrink-0 items-center gap-1.5 px-1 text-ui-sm whitespace-nowrap text-muted tabular-nums">
          {working > 0 && <><StatusMark tone="working" /><span>{working} working</span></>}
          {working > 0 && paused > 0 && <span aria-hidden className="text-icon-faint">/</span>}
          {paused > 0 && <>{working === 0 && <StatusMark tone="paused" />}<span>{paused} paused</span></>}
        </span>
      )}
      {singleKeys && waiting > 0 && (
        // A keycap without its words says nothing: the hint goes whole when the row runs short.
        <span className="flex h-7 min-w-0 items-center gap-1.5 px-1 text-ui-sm text-icon-faint coarse:hidden @max-5xl:hidden">
          <Kbd>{shortcutLabel('next-needs-you')}</Kbd>
          <span className="truncate">next that needs you</span>
        </span>
      )}
      {children && <div className="ml-auto flex min-w-0 flex-wrap items-center justify-end gap-2">{children}</div>}
    </div>
  )
}

/** A view option such as Show older or Show archived: quiet words that fill while the option is on. */
export const quietToggle = 'font-normal text-muted aria-pressed:bg-soft aria-pressed:text-text'

const chips = {
  'needs-you': { one: 'needs you', many: 'need you', list: 'Sessions that need you', tone: 'needs-you' },
  failed: { one: 'failed', many: 'failed', list: 'Sessions that failed', tone: 'failed' },
} as const

/** `unread` are sessions the chip counts that are not loaded: its list ends by saying so. */
function Chip({ kind, cards, merges = [], unread = 0, onPick }: {
  kind: keyof typeof chips
  cards: BoardCard[]
  merges?: MergeProposal[]
  unread?: number
  onPick: (card: BoardCard) => void
}) {
  const [open, setOpen] = useState(false)
  const picking = useRef(false)
  const proposers = useStore(useShallow((s) => merges.map((proposal) => proposal.plan?.proposer.display_name ?? memberName(s, proposal.proposer_id))))
  const count = cards.length + merges.length + unread
  if (count === 0) return null
  const { one, many, list, tone } = chips[kind]
  const pick = (act: () => void) => {
    picking.current = true
    setOpen(false)
    act()
  }
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          variant="ghost"
          size="sm"
          className="shrink-0 gap-1.5 pr-2.5 pl-1.75 font-normal text-muted tabular-nums ring-1 ring-seam ring-inset data-[state=open]:bg-soft data-[state=open]:text-text data-[state=open]:shadow-button"
        >
          <StatusMark tone={tone} />
          {count} {count === 1 ? one : many}
          <ChevronDown aria-hidden className="size-3 text-icon-faint" />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        aria-label={list}
        align="start"
        className="w-[min(360px,calc(100vw-16px))] p-1"
        onCloseAutoFocus={(event) => {
          // What was picked takes focus; only Escape or an outside click returns it to the chip.
          if (picking.current) event.preventDefault()
          picking.current = false
        }}
      >
        <ul className="flex flex-col">
          {merges.map((proposal, index) => (
            <li key={proposal.id}>
              <ListRow leading={<Users className="text-state-needs-you!" />} title={proposal.refusal} onClick={() => pick(() => reopen('sign-ins', null))}>
                <bdi>{proposers[index]}</bdi> proposes merging their sign-ins
              </ListRow>
            </li>
          ))}
          {cards.map((card) => {
            const detail = stateDetail(card)
            return (
              <li key={card.run.id}>
                <ListRow
                  leading={<StatusMark tone={stateTone[card.state]} mark={markOf(card)} />}
                  trailing={<RelativeTime compact at={kind === 'failed' ? card.run.stateChangedAt : card.waitingSince} />}
                  title={card.reason}
                  onClick={() => pick(() => onPick(card))}
                >
                  <span className="flex min-w-0 items-baseline gap-1.5">
                    <span className="truncate">{runLabel(card.run)}</span>
                    {detail && <span className="max-w-1/2 shrink-0 truncate text-ui-sm text-muted">{detail}</span>}
                    {card.workspaceName && <span className="max-w-1/4 shrink-0 truncate text-ui-sm text-muted">{card.workspaceName}</span>}
                  </span>
                </ListRow>
              </li>
            )
          })}
        </ul>
        {unread > 0 && <p className="px-2 py-1.5 text-ui-sm text-muted">{unread} more not loaded. Show older reads them.</p>}
      </PopoverContent>
    </Popover>
  )
}
