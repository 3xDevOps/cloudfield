import { createContext, useContext, useState } from 'react'
import type * as React from 'react'
import { IconTile } from '@/components/ui/icon-tile'
import { cn } from '@/lib/utils'

/** True where a view mounts only because it moved, as into a tile of its own: its empty state was already on show and does not fade in again. */
export const Moved = createContext(false)

export function EmptyState({
  icon,
  title,
  children,
  action,
  className,
}: {
  icon?: React.ReactNode
  title: React.ReactNode
  children?: React.ReactNode
  action?: React.ReactNode
  className?: string
}) {
  const [moved] = useState(useContext(Moved))
  return (
    <div
      data-slot="empty-state"
      className={cn('mx-auto flex max-w-sm flex-col items-center gap-1.5 px-4 py-16 text-center', !moved && 'animate-fade-in motion-reduce:animate-none', className)}
    >
      {icon && <IconTile className="mb-2 size-8 rounded-panel [&_svg]:size-4">{icon}</IconTile>}
      <h2 className="text-title text-text">{title}</h2>
      {children && <p className="text-ui text-muted">{children}</p>}
      {action && <div className="mt-3">{action}</div>}
    </div>
  )
}
