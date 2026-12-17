import type { ReactNode } from 'react'
import { cn } from '@/lib/utils'

/** The frame a recommend, order or open screen sits in, beside the rule chip's. */
export function ScreenCard({ kind, wide, children }: { kind: string; wide?: boolean; children: ReactNode }) {
  return (
    <div data-slot="screen-card" data-kind={kind} className={cn(!wide && 'ml-6', 'flex min-w-0 flex-col gap-2 rounded-panel border border-seam bg-raised px-3 py-2.5 text-ui')}>
      {children}
    </div>
  )
}
