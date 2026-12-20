import type { ReactNode } from 'react'
import { TopBar } from '@/components/shell/top-bar'

/**
 * The frame of every screen outside the app: sign-in, server choice, and a screen that blocks the app (cannot reach
 * the server, update required). The top bar without page tabs, over one main panel that holds a centred column.
 */
export function OutsideFrame({ leading, trailing, children }: { leading?: ReactNode; trailing?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex h-full min-h-0 min-w-0 flex-col bg-chrome text-ui text-text">
      <TopBar navigation={false} leading={leading} trailing={trailing} />
      <main className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto bg-canvas pb-[env(safe-area-inset-bottom)] [scrollbar-gutter:stable_both-edges] md:mx-(--panel-gap) md:mb-[calc(var(--panel-gap)+env(safe-area-inset-bottom))] md:rounded-panel md:shadow-panel forced-colors:outline-1 forced-colors:outline-solid">
        {children}
      </main>
    </div>
  )
}
