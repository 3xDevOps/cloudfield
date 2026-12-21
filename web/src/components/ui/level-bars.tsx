import { RadioGroup as RadioGroupPrimitive } from 'radix-ui'
import { segmented } from '@/components/ui/radio-pills'
import { TextSwap } from '@/components/ui/text-swap'
import { Tooltip } from '@/components/ui/tooltip'
import { cn, focusRingInset } from '@/lib/utils'

export type Level = { value: string; label: string }

/**
 * One level on a scale, drawn as bars that rise from the first level to the
 * last and fill up to the chosen one, with its name printed after them. One
 * tab stop: arrows move the choice, and pressing the chosen level again
 * clears it to "", which prints `emptyLabel`. `offScale` levels are not steps
 * on the scale and sit after the bars as chips. The printed name keeps the
 * width of the longest, so a new choice never moves what follows.
 */
export function LevelBars({
  label,
  levels,
  value,
  onValueChange,
  emptyLabel,
  offScale = [],
  disabled,
  className,
}: {
  label: string
  levels: Level[]
  value: string
  onValueChange: (value: string) => void
  emptyLabel: string
  offScale?: Level[]
  disabled?: boolean
  className?: string
}) {
  const chosen = levels.findIndex((level) => level.value === value)
  const printed = chosen >= 0 ? levels[chosen].label : value ? '' : emptyLabel
  // Radix only reports a press on an unchosen radio.
  const clearOnRepeat = (level: string) => () => level === value && onValueChange('')
  return (
    <RadioGroupPrimitive.Root
      data-slot="level-bars"
      aria-label={label}
      orientation="horizontal"
      loop={false}
      value={value}
      onValueChange={onValueChange}
      disabled={disabled}
      className={cn('inline-flex h-7.5 shrink-0 items-center gap-1.5 coarse:h-11', className)}
    >
      <span className="flex self-stretch">
        {levels.map((level, index) => (
          <Tooltip key={level.value} content={level.label}>
            <RadioGroupPrimitive.Item
              value={level.value}
              aria-label={level.label}
              onClick={clearOnRepeat(level.value)}
              className={cn(
                focusRingInset,
                'group/bar flex w-2 cursor-pointer items-end justify-center rounded-chip py-2 disabled:pointer-events-none disabled:opacity-muted coarse:w-6 coarse:py-3.75',
              )}
            >
              <span
                style={{ height: `${25 + (75 * (index + 1)) / levels.length}%` }}
                className={cn(
                  'w-1 rounded-xs bg-text transition-opacity motion-reduce:transition-none forced-colors:bg-[CanvasText]',
                  index > chosen && 'opacity-track group-hover/bar:opacity-muted',
                )}
              />
            </RadioGroupPrimitive.Item>
          </Tooltip>
        ))}
      </span>
      {offScale.map((level) => (
        <RadioGroupPrimitive.Item
          key={level.value}
          value={level.value}
          onClick={clearOnRepeat(level.value)}
          className={cn(segmented.item, 'bg-soft hover:bg-hover aria-checked:bg-chosen aria-checked:shadow-chosen')}
        >
          {level.label}
        </RadioGroupPrimitive.Item>
      ))}
      <span className={cn('grid text-ui whitespace-nowrap in-data-disabled:opacity-muted', chosen >= 0 ? 'text-text' : 'text-muted')}>
        {[emptyLabel, ...levels.map((level) => level.label)].map((text, index) => (
          <span key={index} className="invisible col-start-1 row-start-1">{text}</span>
        ))}
        <TextSwap className="col-start-1 row-start-1">{printed}</TextSwap>
      </span>
    </RadioGroupPrimitive.Root>
  )
}
