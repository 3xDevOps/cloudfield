import type { ReactNode } from 'react'

/** The frame a recommend, order or open screen sits in, beside the rule chip's. */
export function ScreenCard({ kind, children }: { kind: string; children: ReactNode }) {
  return (
    <div data-slot="screen-card" data-kind={kind} className="ml-6 flex min-w-0 flex-col gap-2 rounded-panel border border-seam bg-raised px-3 py-2.5 text-ui">
      {children}
    </div>
  )
}
