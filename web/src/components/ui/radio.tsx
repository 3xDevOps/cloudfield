import { RadioGroup as RadioGroupPrimitive } from 'radix-ui'
import { useId } from 'react'
import type * as React from 'react'
import { coarseHitArea } from '@/components/ui/checkbox'
import { cn, focusRing } from '@/lib/utils'

const box = 'grid size-4 shrink-0 place-items-center rounded-full border-[1.5px] border-control transition-colors motion-reduce:transition-none'
const dot = 'size-1.5 rounded-full bg-on-accent transition-[opacity,scale] duration-200 ease-enter motion-reduce:transition-none forced-colors:bg-[CanvasText]'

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

/**
 * One option of a group whose options each need a sentence: the whole card is the radio item. A card that holds more,
 * such as a preview, puts it in its children and names itself with `aria-labelledby`. `tag`, such as Default, keeps
 * its place at the trailing top corner while the label wraps as text beside it.
 */
export function ChoiceCard({
  label,
  tag,
  description,
  className,
  children,
  ...props
}: Omit<React.ComponentProps<typeof RadioGroupPrimitive.Item>, 'children'> & { label?: React.ReactNode; tag?: React.ReactNode; description?: React.ReactNode; children?: React.ReactNode }) {
  const id = useId()
  return (
    <RadioGroupPrimitive.Item
      data-slot="choice-card"
      aria-labelledby={label ? `${id}-label` : undefined}
      aria-describedby={description ? `${id}-description` : undefined}
      className={cn(
        focusRing,
        'group flex min-w-0 cursor-pointer items-start gap-3 rounded-card border border-transparent bg-canvas px-3.5 py-3 text-left shadow-card transition-[background-color,box-shadow] duration-hover motion-reduce:transition-none',
        'hover:enabled:bg-hover data-[state=checked]:shadow-card-chosen disabled:cursor-not-allowed disabled:opacity-muted',
        className,
      )}
      {...props}
    >
      <RadioMark className="mt-0.5" />
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        {label && (
          <span id={`${id}-label`} className="flex min-w-0 items-start gap-x-2">
            <span className="flex min-w-0 flex-1 items-center gap-x-2 text-ui font-medium text-text">{label}</span>
            {tag && <span className="flex shrink-0">{tag}</span>}
          </span>
        )}
        {description && <span id={`${id}-description`} className="text-ui-sm text-muted">{description}</span>}
        {children}
      </span>
    </RadioGroupPrimitive.Item>
  )
}
