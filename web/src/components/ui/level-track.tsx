import { RadioGroup as RadioGroupPrimitive } from 'radix-ui'
import { useState } from 'react'
import type { LucideIcon } from '@/components/icons'
import { RadioPillsItem, segmented } from '@/components/ui/radio-pills'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { SlidingIndicator } from '@/components/ui/sliding-indicator'
import { Tooltip } from '@/components/ui/tooltip'
import { useOverflowFold } from '@/lib/hooks'
import { cn } from '@/lib/utils'

/** How much a choice lets an agent do. */
export type LevelTone = 'safe' | 'plain' | 'warning'

// The light theme's safe and warning inks are under 4.5:1 on the chosen fill, so there a chosen name keeps the text colour.
export const levelTones: Record<LevelTone, { mark: string; name: string; fill: string }> = {
  safe: { mark: 'text-state-done', name: 'dark:text-state-done', fill: 'bg-state-done-soft' },
  plain: { mark: '', name: '', fill: 'bg-chosen' },
  warning: { mark: 'text-state-warning', name: 'dark:text-state-warning', fill: 'bg-state-warning-soft' },
}

export type LevelStop<T extends string> = {
  value: T
  label: string
  icon?: LucideIcon
  /** What the stop means, in one line; shown as its tooltip. */
  hint: string
  tone: LevelTone
}

/**
 * A level on a short scale: a segmented control whose stops rise from the start, its track filled in a soft fill of the
 * chosen stop's tone from the start up to the chosen stop, which takes the chosen ring and draws its icon, and in the
 * dark theme its name, in its tone. Where the stops do not fit on one line it shows as a select with the same name,
 * value and choices, each hint under its choice.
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
    const tone = stop.value === value ? levelTones[stop.tone] : levelTones.plain
    return (
      <span className={cn('flex items-center gap-1.5', tone.name)}>
        {stop.icon && <stop.icon className={cn('size-3.5', tone.mark)} />}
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
      <SlidingIndicator activeKey={`fill:${value}`} className={cn('rounded-l-chip transition-[background-color] duration-glide ease-glide motion-reduce:transition-none', levelTones[stops[reach]?.tone ?? 'plain'].fill)} />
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
