import { RadioGroup as RadioGroupPrimitive } from 'radix-ui'
import type * as React from 'react'
import { coarseHitArea } from '@/components/ui/checkbox'
import { cn, focusRing } from '@/lib/utils'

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
        'grid size-4 shrink-0 place-items-center rounded-full border-[1.5px] border-control transition-colors motion-reduce:transition-none',
        'disabled:cursor-not-allowed disabled:opacity-muted data-[state=checked]:border-action data-[state=checked]:bg-action',
        className,
      )}
      {...props}
    >
      <RadioGroupPrimitive.Indicator
        forceMount
        className="size-1.5 rounded-full bg-on-accent transition-[opacity,scale] duration-200 ease-enter data-[state=unchecked]:scale-50 data-[state=unchecked]:opacity-0 data-[state=unchecked]:duration-instant motion-reduce:transition-none"
      />
    </RadioGroupPrimitive.Item>
  )
}
