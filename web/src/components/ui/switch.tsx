import { Switch as SwitchPrimitive } from 'radix-ui'
import type * as React from 'react'
import { coarseHitArea } from '@/components/ui/checkbox'
import { cn, focusRing } from '@/lib/utils'

const sizes = {
  default: {
    track: 'h-5 w-8.5 rounded-control',
    thumb: 'size-4 rounded-thumb group-active/switch:w-5 data-[state=checked]:translate-x-3.5 group-active/switch:data-[state=checked]:translate-x-2.5',
  },
  compact: {
    track: 'h-4 w-7 rounded-thumb',
    thumb: 'size-3 rounded-bar group-active/switch:w-4 data-[state=checked]:translate-x-3 group-active/switch:data-[state=checked]:translate-x-2',
  },
}

/** `compact` sits in list rows and dense panels; settings rows take the default. */
export function Switch({ className, size = 'default', ...props }: React.ComponentProps<typeof SwitchPrimitive.Root> & { size?: keyof typeof sizes }) {
  return (
    <SwitchPrimitive.Root
      data-slot="switch"
      className={cn(
        focusRing,
        coarseHitArea,
        'group/switch inline-flex shrink-0 items-center border border-transparent bg-text/(--tone-soft) p-px transition-colors motion-reduce:transition-none',
        'disabled:cursor-not-allowed disabled:opacity-muted data-[state=checked]:bg-action',
        sizes[size].track,
        className,
      )}
      {...props}
    >
      <SwitchPrimitive.Thumb
        className={cn(
          'block bg-text transition-[translate,width,background-color] duration-200 ease-pop data-[state=checked]:bg-canvas motion-reduce:transition-none forced-colors:bg-[CanvasText]!',
          sizes[size].thumb,
        )}
      />
    </SwitchPrimitive.Root>
  )
}
