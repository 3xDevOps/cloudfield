import { createContext, useContext } from 'react'
import type * as React from 'react'
import { Button } from '@/components/ui/button'
import { Kbd } from '@/components/ui/kbd'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { TextSwap } from '@/components/ui/text-swap'
import { cn } from '@/lib/utils'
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
