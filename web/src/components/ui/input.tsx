import type * as React from 'react'
import { Search } from '@/components/icons'
import { cn, field, fieldFocus } from '@/lib/utils'

export function Input({ className, ...props }: React.ComponentProps<'input'>) {
  return <input data-slot="input" className={cn(field, fieldFocus, 'text-ellipsis placeholder:text-ellipsis', className)} {...props} />
}

/** A search box: the icon leads, `className` places the box, and `children`, such as a clear button, take the browser's own clear button's place at the trailing end. `size="sm"` is the 28px field of a page's controls row. */
export function SearchField({ className, children, size, ...props }: Omit<React.ComponentProps<'input'>, 'type' | 'size'> & { size?: 'sm' }) {
  return (
    <div data-slot="search-field" className={cn('relative flex min-w-0 items-center', className)}>
      <Search aria-hidden className="pointer-events-none absolute left-2.5 size-3.5 text-icon-faint" />
      <Input type="search" className={cn('pl-8', size === 'sm' && 'h-7', children !== undefined && 'pr-8 coarse:pr-12 [&::-webkit-search-cancel-button]:appearance-none')} {...props} />
      {children}
    </div>
  )
}
