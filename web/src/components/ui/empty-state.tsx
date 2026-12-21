import { createContext, useContext, useState } from 'react'
import type * as React from 'react'
import { cn } from '@/lib/utils'

/** True where a view mounts only because it moved, as into a tile of its own: its empty state was already on show and does not fade in again. */
export const Moved = createContext(false)

/** `framed` sets it on a page in its own quiet block; in a pane it stands unframed. */
export function EmptyState({
  icon,
  title,
  children,
  action,
  framed = false,
  className,
}: {
  icon?: React.ReactNode
  title: React.ReactNode
  children?: React.ReactNode
  action?: React.ReactNode
  framed?: boolean
  className?: string
}) {
  const [moved] = useState(useContext(Moved))
  return (
    <div
      data-slot="empty-state"
      className={cn(
        'mx-auto flex max-w-sm flex-col items-center gap-1.5 px-4 py-16 text-center',
        framed && 'max-w-none min-h-66 justify-center rounded-card border border-transparent bg-soft ring-1 ring-seam ring-inset',
        !moved && 'animate-fade-in motion-reduce:animate-none',
        className,
      )}
    >
      {icon && <span data-slot="empty-state-icon" className="mb-2.5 grid size-10.5 shrink-0 place-items-center rounded-full bg-text/(--tone-wash) text-muted [&_svg]:size-4">{icon}</span>}
      <h2 className="text-title text-text">{title}</h2>
      {children && <p className="max-w-75 text-ui text-muted" style={{ textWrap: 'balance' }}>{children}</p>}
      {action && <div className="mt-3">{action}</div>}
    </div>
  )
}
