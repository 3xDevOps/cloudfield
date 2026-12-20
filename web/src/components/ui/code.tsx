import type * as React from 'react'
import { cn } from '@/lib/utils'

export function Code({ className, ...props }: React.ComponentProps<'code'>) {
  return (
    <code
      data-slot="code"
      className={cn('box-decoration-clone rounded-chip bg-chrome px-1 font-code text-ui-sm break-words text-text', className)}
      {...props}
    />
  )
}

/** A code well: the quiet block that holds machine text, alone or under a head that names it. */
export const codeWell = 'rounded-control border border-seam bg-soft'

export function CodeBlock({ className, ...props }: React.ComponentProps<'pre'>) {
  return (
    <pre
      data-slot="code-block"
      className={cn(codeWell, 'overflow-x-auto px-3 py-2 font-code text-ui-sm leading-5 whitespace-pre text-text', className)}
      {...props}
    />
  )
}
