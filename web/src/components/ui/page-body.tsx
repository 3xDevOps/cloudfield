import type * as React from 'react'
import { cn } from '@/lib/utils'

// `settings` holds a 658px column inside its side padding; `page` is the one column every titled page shares, so its title keeps one place.
const widths = { settings: 'max-w-176.5', page: 'max-w-260', xl: 'max-w-6xl' } as const

export function PageBody({
  width = 'page',
  className,
  ...props
}: React.ComponentProps<'div'> & { width?: keyof typeof widths }) {
  return (
    <div
      data-slot="page-body"
      className={cn(
        'mx-auto flex w-full min-w-0 animate-fade-in flex-col gap-8 px-4 py-6 motion-reduce:animate-none sm:px-6',
        widths[width],
        className,
      )}
      {...props}
    />
  )
}
