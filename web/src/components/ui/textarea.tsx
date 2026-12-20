import type * as React from 'react'
import { forwardRef } from 'react'
import { cn, field, fieldFocus } from '@/lib/utils'

export const Textarea = forwardRef<HTMLTextAreaElement, React.ComponentProps<'textarea'> & { variant?: 'default' | 'embedded' }>(function Textarea({ variant = 'default', className, ...props }, ref) {
  return (
    <textarea
      data-slot="textarea"
      className={cn(
        field,
        fieldFocus,
        variant === 'default'
          ? 'h-auto max-h-35 min-h-10 resize-none py-1.75 field-sizing-content coarse:h-auto coarse:min-h-11 not-supports-[field-sizing:content]:max-h-none not-supports-[field-sizing:content]:resize-y'
          : 'h-auto min-h-16 resize-y rounded-none border-0 bg-transparent px-4 pt-3 pb-1 shadow-none hover:shadow-none focus-visible:shadow-none coarse:h-auto',
        className,
      )}
      {...props}
      ref={ref}
    />
  )
})
