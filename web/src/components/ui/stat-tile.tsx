import type * as React from 'react'
import { cn } from '@/lib/utils'

/** `warning` is for a limit used to 80% or more. */
export function StatTile({
  label,
  value,
  warning = false,
  spark,
  role = 'article',
  className,
  children,
}: {
  label: string
  value: React.ReactNode
  warning?: boolean
  spark?: React.ReactNode
  role?: 'article' | 'group'
  className?: string
  children?: React.ReactNode
}) {
  return (
    <div
      data-slot="stat-tile"
      role={role}
      aria-label={label}
      className={cn('flex min-w-0 flex-col gap-1 rounded-card border border-transparent bg-canvas p-4 shadow-card', className)}
    >
      <h3 className="truncate text-ui-sm text-muted">{label}</h3>
      <p className={cn('truncate text-stat tabular-nums', warning ? 'text-state-warning' : 'text-text')}>{value}</p>
      {children && <div className="flex min-w-0 flex-col gap-0.5 text-ui-sm text-muted">{children}</div>}
      {spark && <div className="mt-auto pt-3">{spark}</div>}
    </div>
  )
}

export function StatUnit({ children }: { children: React.ReactNode }) {
  return <span className="text-ui text-muted"> {children}</span>
}
