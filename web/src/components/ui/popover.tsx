import { Popover as PopoverPrimitive } from 'radix-ui'
import type * as React from 'react'
import { ChevronDown } from '@/components/icons'
import { cn, field, focusRing, pill, surface } from '@/lib/utils'

function Popover(props: React.ComponentProps<typeof PopoverPrimitive.Root>) {
  return <PopoverPrimitive.Root data-slot="popover" {...props} />
}

function PopoverTrigger(props: React.ComponentProps<typeof PopoverPrimitive.Trigger>) {
  return <PopoverPrimitive.Trigger data-slot="popover-trigger" {...props} />
}

/** A field-shaped trigger, like SelectTrigger, for a popover that picks a value; `look="pill"` as there. */
function PopoverFieldTrigger({ className, children, look = 'field', ...props }: React.ComponentProps<'button'> & { look?: 'field' | 'pill' }) {
  return (
    <PopoverPrimitive.Trigger asChild>
      <button
        type="button"
        role="combobox"
        data-slot="popover-field-trigger"
        className={cn(look === 'field' ? cn(field, 'flex justify-between gap-2') : pill, focusRing, 'items-center text-left', className)}
        {...props}
      >
        {children}
        <ChevronDown aria-hidden className={cn('shrink-0', look === 'field' ? 'size-3.5 text-muted' : 'size-3 text-icon-faint')} />
      </button>
    </PopoverPrimitive.Trigger>
  )
}

function PopoverAnchor(props: React.ComponentProps<typeof PopoverPrimitive.Anchor>) {
  return <PopoverPrimitive.Anchor data-slot="popover-anchor" {...props} />
}

function PopoverContent({
  className,
  sideOffset = 6,
  align = 'start',
  ...props
}: React.ComponentProps<typeof PopoverPrimitive.Content>) {
  return (
    <PopoverPrimitive.Portal>
      <PopoverPrimitive.Content
        data-slot="popover-content"
        sideOffset={sideOffset}
        align={align}
        collisionPadding={8}
        className={cn(
          surface,
          'z-50 max-h-[min(640px,calc(100dvh-16px),var(--radix-popover-content-available-height))] w-[min(420px,calc(100vw-16px))] origin-(--radix-popover-content-transform-origin) animate-overlay-in overflow-y-auto p-3 text-ui outline-none motion-reduce:animate-none',
          className,
        )}
        {...props}
      />
    </PopoverPrimitive.Portal>
  )
}

export { Popover, PopoverAnchor, PopoverContent, PopoverFieldTrigger, PopoverTrigger }
