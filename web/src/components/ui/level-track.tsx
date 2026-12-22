import { RadioGroup as RadioGroupPrimitive } from 'radix-ui'
import { useState } from 'react'
import type { LucideIcon } from '@/components/icons'
import { RadioPillsItem, segmented } from '@/components/ui/radio-pills'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { SlidingIndicator } from '@/components/ui/sliding-indicator'
import { Tooltip } from '@/components/ui/tooltip'
import { useOverflowFold } from '@/lib/hooks'
import { cn } from '@/lib/utils'

export type LevelStop<T extends string> = {
  value: T
  label: string
  icon?: LucideIcon
  /** What the stop means, in one line; shown as its tooltip. */
  hint: string
  tone?: 'warning'
}

/**
 * A level on a short scale: a segmented control whose stops rise from the start, its track filled in the chosen tone
 * from the start up to the chosen stop, which takes the chosen ring. A chosen warning stop draws its icon in the warning
 * colour, and its name too in the dark theme. Where the stops do not fit on one line it shows as a select with the same
 * name, value and choices, each hint under its choice.
 */
export function LevelTrack<T extends string>({
  label,
  stops,
  value,
  onValueChange,
  disabled,
  className,
}: {
  label: string
  stops: LevelStop<T>[]
  value: T
  onValueChange: (value: T) => void
  disabled?: boolean
  className?: string
}) {
  const [node, setNode] = useState<HTMLElement | null>(null)
  const folded = useOverflowFold(node)
  const reach = stops.findIndex((stop) => stop.value === value)
  const change = (next: string) => onValueChange(next as T)
  const face = (stop: LevelStop<T>) => {
    const warns = stop.tone === 'warning' && stop.value === value
    return (
      // The light theme's warning ink is under 4.5:1 on the chosen fill, so there the name keeps the text colour.
      <span className={cn('flex items-center gap-1.5', warns && 'dark:text-state-warning')}>
        {stop.icon && <stop.icon className={cn('size-3.5', warns && 'text-state-warning')} />}
        {stop.label}
      </span>
    )
  }

  if (folded) {
    return (
      <Select value={value} onValueChange={change} disabled={disabled}>
        <SelectTrigger ref={setNode} aria-label={label} className={cn('h-7 w-auto max-w-full', className)}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {stops.map((stop) => (
            <SelectItem key={stop.value} value={stop.value} description={stop.hint}>{face(stop)}</SelectItem>
          ))}
        </SelectContent>
      </Select>
    )
  }
  return (
    <RadioGroupPrimitive.Root
      // RadioPillsItem finds its track by this slot for Home and End.
      data-slot="radio-pills"
      aria-label={label}
      orientation="horizontal"
      value={value}
      onValueChange={change}
      disabled={disabled}
      className={cn(segmented.track, 'grid', className)}
      ref={setNode}
    >
      {/* The fill's glide target: the stops below the chosen one, which it meets square so the two read as one band. */}
      <span
        data-indicator-key={`fill:${value}`}
        className={cn('self-stretch', reach < 1 && 'w-0')}
        style={{ gridArea: `1 / 1 / 2 / ${Math.max(reach, 1) + 1}` }}
      />
      <SlidingIndicator activeKey={`fill:${value}`} className="rounded-l-chip bg-chosen" />
      <SlidingIndicator activeKey={value} className={cn(segmented.thumb, reach > 0 && 'rounded-l-none')} />
      {stops.map((stop, index) => (
        <Tooltip key={stop.value} content={stop.hint}>
          <RadioPillsItem value={stop.value} data-tone={stop.tone} style={{ gridArea: `1 / ${index + 1}` }}>
            {face(stop)}
          </RadioPillsItem>
        </Tooltip>
      ))}
    </RadioGroupPrimitive.Root>
  )
}
