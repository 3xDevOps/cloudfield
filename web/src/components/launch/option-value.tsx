import type { ReactNode } from 'react'

export function OptionValue({ icon, caption, children }: { icon: ReactNode; caption: string; children: ReactNode }) {
  return (
    <span className="flex min-w-0 flex-1 items-center gap-2 text-left">
      <span className="flex size-4 shrink-0 items-center justify-center text-muted">{icon}</span>
      <span className="grid min-w-0 flex-1">
        <span className="truncate text-ui-sm font-normal text-muted">{caption}</span>
        <span key={typeof children === 'string' ? children : undefined} className="truncate text-ui font-medium text-text animate-overlay-in motion-reduce:animate-none">{children}</span>
      </span>
    </span>
  )
}
