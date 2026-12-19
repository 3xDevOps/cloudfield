import type * as React from 'react'
import { cn } from '@/lib/utils'

/** A square that names a kind of thing beside its title; a tone's tile passes its soft fill and colour instead. */
export function IconTile({ className, ...props }: React.ComponentProps<'span'>) {
  return (
    <span
      data-slot="icon-tile"
      className={cn('grid size-7 shrink-0 place-items-center rounded-control bg-soft text-muted shadow-lit', className)}
      {...props}
    />
  )
}
