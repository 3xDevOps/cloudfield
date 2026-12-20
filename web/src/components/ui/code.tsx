import type * as React from 'react'
import { cn } from '@/lib/utils'

export function Code({ className, ...props }: React.ComponentProps<'code'>) {
  return (
    <code
      data-slot="code"
      className={cn('box-decoration-clone rounded-chip bg-soft px-1 font-code text-ui-sm break-words text-text', className)}
      {...props}
    />
  )
}

/** A well: the quiet block inside a card, dialog or panel that holds facts or output; a code well adds machine text to it. */
export const well = 'rounded-control bg-soft ring-1 ring-seam ring-inset'

export function CodeBlock({ className, ...props }: React.ComponentProps<'pre'>) {
  return (
    <pre
      data-slot="code-block"
      className={cn(well, 'overflow-x-auto px-3 py-2 font-code text-ui-sm leading-5 whitespace-pre text-text', className)}
      {...props}
    />
  )
}
