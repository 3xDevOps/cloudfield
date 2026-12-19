import { RadioGroup as RadioGroupPrimitive } from 'radix-ui'
import { useId } from 'react'
import type * as React from 'react'
import { Check } from '@/components/icons'
import { coarseHitArea } from '@/components/ui/checkbox'
import { cn, focusRing } from '@/lib/utils'

const box = 'grid size-4 shrink-0 place-items-center rounded-full border-[1.5px] border-control transition-colors motion-reduce:transition-none'
const dot = 'size-1.5 rounded-full bg-on-accent transition-[opacity,scale] duration-200 ease-enter motion-reduce:transition-none'

export function RadioGroup({ className, ...props }: React.ComponentProps<typeof RadioGroupPrimitive.Root>) {
  return <RadioGroupPrimitive.Root data-slot="radio-group" className={cn('grid gap-2', className)} {...props} />
}

export function Radio({ className, ...props }: React.ComponentProps<typeof RadioGroupPrimitive.Item>) {
  return (
    <RadioGroupPrimitive.Item
      data-slot="radio"
      className={cn(
        focusRing,
        coarseHitArea,
        box,
        'disabled:cursor-not-allowed disabled:opacity-muted data-[state=checked]:border-action data-[state=checked]:bg-action',
        className,
      )}
      {...props}
    >
      <RadioGroupPrimitive.Indicator
        forceMount
        className={cn(dot, 'data-[state=unchecked]:scale-50 data-[state=unchecked]:opacity-0 data-[state=unchecked]:duration-instant')}
      />
    </RadioGroupPrimitive.Item>
  )
}

/** The radio's mark inside a choice card whose whole surface is the radio item; the item carries `group`. */
export function RadioMark({ className }: { className?: string }) {
  return (
    <span className={cn(box, 'group-disabled:border-seam group-data-[state=checked]:border-action group-data-[state=checked]:bg-action', className)}>
      <span className={cn(dot, 'group-data-[state=unchecked]:scale-50 group-data-[state=unchecked]:opacity-0 group-data-[state=unchecked]:duration-instant')} />
    </span>
  )
}

/** A choice card: an option of a `RadioGroup` whose options each need a sentence. The chosen card takes a ring and a check. */
export function RadioCard({ className, label, description, ...props }: Omit<React.ComponentProps<typeof RadioGroupPrimitive.Item>, 'children'> & {
  label: React.ReactNode
  description?: React.ReactNode
}) {
  const id = useId()
  return (
    <RadioGroupPrimitive.Item
      data-slot="radio-card"
      aria-labelledby={`${id}-label`}
      aria-describedby={description ? `${id}-description` : undefined}
      className={cn(
        focusRing,
        'group flex min-w-0 cursor-pointer items-start gap-3 rounded-card bg-canvas px-3.5 py-3 text-left shadow-card transition-colors motion-reduce:transition-none',
        'hover:not-disabled:bg-hover data-[state=checked]:ring-[1.5px] data-[state=checked]:ring-text/55 disabled:cursor-not-allowed disabled:opacity-muted',
        className,
      )}
      {...props}
    >
      <RadioMark className="mt-0.5" />
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span id={`${id}-label`} className="text-ui font-medium text-text">{label}</span>
        {description && <span id={`${id}-description`} className="text-ui-sm text-muted">{description}</span>}
      </span>
      <Check aria-hidden className="mt-0.5 size-3.5 shrink-0 text-text opacity-0 group-data-[state=checked]:opacity-100" />
    </RadioGroupPrimitive.Item>
  )
}
