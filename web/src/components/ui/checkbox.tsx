import { Checkbox as CheckboxPrimitive } from 'radix-ui'
import type * as React from 'react'
import { Check, Minus } from '@/components/icons'
import { cn, focusRing } from '@/lib/utils'

// 16px each way: a 16px box with its border reaches 46px, a radio 45px, past the 44px touch target.
export const coarseHitArea = "relative coarse:after:absolute coarse:after:-inset-4 coarse:after:content-['']"

export function Checkbox({ className, ...props }: React.ComponentProps<typeof CheckboxPrimitive.Root>) {
  const Mark = props.checked === 'indeterminate' ? Minus : Check
  return (
    <CheckboxPrimitive.Root
      data-slot="checkbox"
      className={cn(
        focusRing,
        coarseHitArea,
        'grid size-4 shrink-0 place-items-center rounded-chip border border-control text-on-accent transition-colors motion-reduce:transition-none',
        'aria-[invalid=true]:border-state-failed disabled:cursor-not-allowed disabled:opacity-muted data-[state=checked]:border-action data-[state=checked]:bg-action data-[state=indeterminate]:border-action data-[state=indeterminate]:bg-action',
        className,
      )}
      {...props}
    >
      {/* A transition, not a mount animation, so a box that renders checked stays still. The clip draws the mark from its start. */}
      <CheckboxPrimitive.Indicator
        forceMount
        className="flex transition-[clip-path] duration-200 ease-enter [clip-path:inset(0)] data-[state=unchecked]:duration-instant data-[state=unchecked]:[clip-path:inset(0_100%_0_0)] motion-reduce:transition-none"
      >
        <Mark size={12} strokeWidth={2} absoluteStrokeWidth />
      </CheckboxPrimitive.Indicator>
    </CheckboxPrimitive.Root>
  )
}
