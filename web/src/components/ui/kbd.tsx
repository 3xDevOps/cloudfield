import type * as React from 'react'
import { cn } from '@/lib/utils'

/** One key or one chord. A sequence is one cap per key. */
export function Kbd({ className, ...props }: React.ComponentProps<'kbd'>) {
  return (
    <kbd
      data-slot="kbd"
      className={cn(
        'inline-flex h-4.5 min-w-4.25 shrink-0 items-center justify-center rounded-chip bg-soft px-1 pb-px font-sans text-ui-xs font-normal whitespace-nowrap text-muted shadow-keycap',
        className,
      )}
      {...props}
    />
  )
}
