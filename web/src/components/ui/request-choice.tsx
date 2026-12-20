import { createContext, useContext, useId } from 'react'
import type * as React from 'react'
import { Button } from '@/components/ui/button'
import { Kbd } from '@/components/ui/kbd'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { TextSwap } from '@/components/ui/text-swap'
import { useKeybindings } from '@/lib/keybindings'
import { cn, focusRingInset } from '@/lib/utils'
import { useStale } from '@/store/hooks'

export function RequestFooter({ className, ...props }: React.ComponentProps<'div'>) {
  return (
    <div
      data-slot="request-footer"
      className={cn('sticky bottom-0 flex min-w-0 flex-col gap-2.5 border-t border-seam bg-canvas pt-2.5 pr-3 pb-3 pl-4', className)}
      {...props}
    />
  )
}

/** A request card's footer where the card stands in a list: no band of its own, flush with the card's text. */
export const listedFooter = 'static border-t-0 bg-transparent pt-0 pr-3.5 pb-3.5 pl-3.5 md:@min-[21rem]:pl-14.5'

const ReasonShown = createContext(false)

/** Why a painted snapshot's request actions are disabled: a title alone
 * never shows on touch, and disabled buttons take no pointer events. */
export function StaleReason() {
  const stale = useStale()
  const shown = useContext(ReasonShown)
  return stale && !shown ? <span className="self-center text-ui-sm text-muted">Reconnect to act</span> : null
}

/** `keys`: the answers carry digits, so a fine pointer gets the hint that a number answers, seen while the card has
 * focus, as only then does a digit answer. It keeps its room meanwhile, so focusing the card moves no button. */
export function RequestActions({ extras, keys = false, className, children }: { extras?: React.ReactNode; keys?: boolean; className?: string; children: React.ReactNode }) {
  const stale = useStale()
  return (
    <div className={cn('flex min-w-0 flex-wrap items-center gap-2 coarse:gap-3', className)}>
      {keys && !extras && !stale && <span aria-hidden className="invisible text-ui-sm text-icon-faint group-focus-within/request:visible coarse:hidden">Press a number to answer</span>}
      {extras}
      <StaleReason />
      <div className="ml-auto flex min-w-0 flex-1 flex-wrap justify-end gap-2 coarse:gap-3 @min-[21rem]:flex-none [&>*]:flex-1 @min-[21rem]:[&>*]:flex-none max-md:@min-[21rem]:flex-1 max-md:@min-[21rem]:[&>*]:flex-1">
        <ReasonShown.Provider value>{children}</ReasonShown.Provider>
      </div>
    </div>
  )
}

/** One answer to a request. The one that lets the work go on is `primary`; a refusal is `secondary`. */
export function RequestAction({ label, digit, variant = 'secondary', className, disabled, ...props }: Omit<React.ComponentProps<'button'>, 'children'> & {
  label: string
  digit?: number
  variant?: 'primary' | 'secondary' | 'danger' | 'quiet'
}) {
  const stale = useStale()
  return (
    <Button
      size="sm"
      variant={variant}
      aria-keyshortcuts={digit ? String(digit) : undefined}
      className={className}
      disabled={disabled || stale}
      title={stale ? 'Reconnect to act' : props.title}
      {...props}
    >
      <TextSwap mode="crossfade" layerClassName="whitespace-nowrap">{label}</TextSwap>
      {digit !== undefined && <Kbd aria-hidden className="coarse:hidden">{digit}</Kbd>}
    </Button>
  )
}

export interface Answer {
  key: string
  /** The words on the row; the agent's own for its options. */
  label: string
  /** The accessible name, where it says more than the words, such as "Answer: Postgres"; the tags and the note describe it instead. */
  name?: string
  tags?: React.ReactNode
  /** One line on what the answer does. */
  note?: React.ReactNode
  disabled?: boolean
  describedBy?: string
  onPick: () => void
}

/**
 * A request's answers as numbered rows: the expanded layout of a request card. The first four carry their digit as a
 * keycap; with `keys` the digits pick them, so only the request the keys act on passes it.
 */
export function AnswerRows({ label, answers, keys = false, className }: { label: string; answers: Answer[]; keys?: boolean; className?: string }) {
  const stale = useStale()
  const id = useId()
  const pick = (index: number) => () => {
    const answer = answers[index]
    if (answer && !answer.disabled && !stale) answer.onPick()
  }
  useKeybindings('request', keys ? { 'request-option-1': pick(0), 'request-option-2': pick(1), 'request-option-3': pick(2), 'request-option-4': pick(3) } : {})
  return (
    <div className={cn('flex min-w-0 flex-col gap-1.5', className)}>
      <div role="group" aria-label={label} className="flex min-w-0 flex-col gap-0.5 rounded-panel p-1 ring-1 ring-seam ring-inset">
        {answers.map((answer, index) => {
          const digit = index < 4 ? index + 1 : undefined
          return (
            <button
              key={answer.key}
              type="button"
              data-slot="answer-row"
              aria-label={answer.name ?? answer.label}
              aria-keyshortcuts={keys && digit ? String(digit) : undefined}
              aria-describedby={[answer.describedBy, answer.tags && `${id}-${index}-tags`, answer.note && `${id}-${index}`].filter(Boolean).join(' ') || undefined}
              disabled={answer.disabled || stale}
              title={stale ? 'Reconnect to act' : undefined}
              onClick={answer.onPick}
              className={cn(
                focusRingInset,
                'flex min-h-9 w-full min-w-0 cursor-pointer items-center gap-3 rounded-control px-2.5 py-1.75 text-left coarse:min-h-11',
                'transition-[background-color,scale] duration-hover ease-hover motion-reduce:transition-none',
                'hover:not-disabled:bg-hover pointer-fine:active:not-disabled:scale-lift disabled:cursor-not-allowed disabled:opacity-muted',
              )}
            >
              <Kbd aria-hidden className={cn('w-5 coarse:hidden', digit === undefined && 'invisible')}>{digit}</Kbd>
              <span className="flex min-w-0 flex-1 flex-col gap-px">
                <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-ui font-medium text-text">
                  <TextSwap mode="crossfade" layerClassName="break-words">{answer.label}</TextSwap>
                  {answer.tags && <span id={`${id}-${index}-tags`} className="contents">{answer.tags}</span>}
                </span>
                {answer.note && <span id={`${id}-${index}`} className="text-ui-sm break-words text-muted">{answer.note}</span>}
              </span>
            </button>
          )
        })}
      </div>
      <StaleReason />
    </div>
  )
}

/** How long an answer holds: one full-width segmented control. */
export function RequestPills({ value, onValueChange, items, disabled }: {
  value: string
  onValueChange: (value: string) => void
  items: { value: string; label: string }[]
  disabled?: boolean
}) {
  return (
    <RadioPills aria-label="How long" value={value} onValueChange={onValueChange} disabled={disabled} className="w-full">
      {/* Two to a row in a narrow card, where four words in one row would run together. */}
      {items.map((item) => <RadioPillsItem key={item.value} value={item.value} className="grow basis-2/5 @min-[28rem]:basis-0">{item.label}</RadioPillsItem>)}
    </RadioPills>
  )
}
