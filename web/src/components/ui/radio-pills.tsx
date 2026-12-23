import { RadioGroup as RadioGroupPrimitive } from 'radix-ui'
import * as React from 'react'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { SlidingIndicator } from '@/components/ui/sliding-indicator'
import { useOverflowFold } from '@/lib/hooks'
import { cn, focusRingInset } from '@/lib/utils'

/** The segmented control's track, segment and gliding highlight; `TabsList look="segmented"` draws the same. */
export const segmented = {
  track: 'relative flex min-h-7 w-max max-w-full items-center rounded-control bg-soft p-0.75 shadow-sunk coarse:min-h-11',
  item: cn(
    focusRingInset,
    'relative inline-flex h-5.5 shrink-0 cursor-pointer items-center justify-center gap-1.5 rounded-chip px-2 text-ui-sm font-medium whitespace-nowrap text-muted transition-colors motion-reduce:transition-none coarse:h-9.5 coarse:min-w-11 coarse:px-3 coarse:after:absolute coarse:after:inset-x-0 coarse:after:-inset-y-0.75',
    'hover:text-text aria-checked:text-text aria-selected:text-text aria-checked:[&_.text-muted]:text-text aria-selected:[&_.text-muted]:text-text disabled:cursor-not-allowed disabled:opacity-muted [&_img]:size-3.25 [&_svg]:size-3.25 [&_svg]:shrink-0',
  ),
  thumb: 'rounded-chip bg-chosen shadow-chosen',
}

/**
 * A segmented control: one choice among a few, one tab stop. Arrows move and
 * select, Home and End select the first and last. The chosen segment sits on
 * one `SlidingIndicator` that glides to the next choice. Its segments never
 * wrap: where they do not fit on one line it shows as a select with the same
 * name, value and choices.
 */
export function RadioPills({
  value,
  className,
  children,
  ...props
}: React.ComponentProps<typeof RadioGroupPrimitive.Root> & { value: string }) {
  const [node, setNode] = React.useState<HTMLElement | null>(null)
  const choices = React.Children.toArray(children).filter(React.isValidElement<React.ComponentProps<typeof RadioPillsItem>>)
  // Only segments given straight as children can become options.
  const foldable = choices.length > 0 && choices.every((choice) => choice.type === RadioPillsItem)
  const folded = useOverflowFold(foldable ? node : null)
  if (folded) {
    const { onValueChange, disabled, 'aria-label': label, 'aria-labelledby': labelledBy, 'aria-describedby': describedBy } = props
    return (
      <Select value={value} onValueChange={onValueChange} disabled={disabled}>
        <SelectTrigger ref={setNode} aria-label={label} aria-labelledby={labelledBy} aria-describedby={describedBy} className={cn('h-7 w-auto max-w-full', className)}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {choices.map((choice) => (
            <SelectItem key={choice.props.value} value={choice.props.value} disabled={choice.props.disabled}>{choice.props.children}</SelectItem>
          ))}
        </SelectContent>
      </Select>
    )
  }
  return (
    <RadioGroupPrimitive.Root
      data-slot="radio-pills"
      orientation="horizontal"
      value={value}
      className={cn(segmented.track, className)}
      {...props}
      ref={setNode}
    >
      <SlidingIndicator activeKey={value} className={segmented.thumb} />
      {children}
    </RadioGroupPrimitive.Root>
  )
}

export function RadioPillsItem({ className, value, onKeyDown, ...props }: React.ComponentProps<typeof RadioGroupPrimitive.Item>) {
  return (
    <RadioGroupPrimitive.Item
      data-slot="radio-pills-item"
      data-indicator-key={value}
      value={value}
      onKeyDown={(event) => {
        onKeyDown?.(event)
        if (event.defaultPrevented || (event.key !== 'Home' && event.key !== 'End')) return
        event.preventDefault()
        const items = [...(event.currentTarget.closest('[data-slot=radio-pills]')?.querySelectorAll<HTMLButtonElement>('[role=radio]:not([disabled])') ?? [])]
        const target = event.key === 'Home' ? items[0] : items[items.length - 1]
        target?.focus()
        target?.click()
      }}
      className={cn(segmented.item, className)}
      {...props}
    />
  )
}
