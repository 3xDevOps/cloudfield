import type { ReactNode } from 'react'
import { codeWell } from '@/components/ui/code'
import { cn } from '@/lib/utils'

/** A well of label and value rows: what a repository step chose or found. */
export function Facts({ rows, className }: { rows: (readonly [string, ReactNode] | false | undefined)[]; className?: string }) {
  return (
    <dl className={cn(codeWell, 'grid min-w-0 grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1.5 px-3 py-2.5 text-ui-sm', className)}>
      {rows.filter((row) => !!row).map(([label, value]) => (
        <div key={label} className="contents">
          <dt className="text-muted">{label}</dt>
          <dd className="min-w-0 break-words text-text">{value}</dd>
        </div>
      ))}
    </dl>
  )
}
