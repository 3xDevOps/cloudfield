import type { ReactNode } from 'react'

/** The card a recommend, order, open or memory screen sits in, on the answer's left edge as the rule chip is. */
export function ScreenCard({ kind, children }: { kind: string; children: ReactNode }) {
  return (
    <div data-slot="screen-card" data-kind={kind} className="flex min-w-0 flex-col gap-2 rounded-card bg-canvas px-3 py-2.5 text-ui shadow-card forced-colors:outline-1 forced-colors:outline-solid">
      {children}
    </div>
  )
}
