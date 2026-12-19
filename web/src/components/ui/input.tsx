import type * as React from 'react'
import { cn, field, fieldFocus } from '@/lib/utils'

export function Input({ className, ...props }: React.ComponentProps<'input'>) {
  return (
    <input
      data-slot="input"
      className={cn(field, fieldFocus, 'transition-colors duration-100 motion-reduce:transition-none', className)}
      {...props}
    />
  )
}
