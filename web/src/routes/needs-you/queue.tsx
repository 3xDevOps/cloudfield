import { createContext, useContext } from 'react'
import { CircleCheck, Lock } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Kbd } from '@/components/ui/kbd'
import { cn } from '@/lib/utils'

/** The Waiting list's keys: the request they act on, and how a request moves to the end of the list. */
export const Queue = createContext<{ current?: string; onCurrent: (key: string) => void; onLater: (key: string) => void } | null>(null)

/**
 * Where a request card stands in the Waiting list. `held`: the keys act on it. `item` goes on its list item, which
 * takes the keys when anything in it gets focus. `later` puts it off; outside the list there is none.
 */
export function useQueued(key: string) {
  const queue = useContext(Queue)
  const held = queue?.current === key
  return {
    held,
    item: queue ? { 'data-queue-key': key, onFocus: () => queue.onCurrent(key) } : {},
    later: queue && (
      <Button type="button" variant="ghost" size="sm" className="ml-auto max-md:flex-none!" aria-keyshortcuts={held ? 'Escape' : undefined} onClick={() => queue.onLater(key)}>
        Later
        {held && <Kbd aria-hidden className="coarse:hidden">Esc</Kbd>}
      </Button>
    ),
  }
}

/** What an answer did, once the server took it, until the list drops the request; a second tap could only be refused. */
export function Outcome({ children, quiet = false }: { children: React.ReactNode; quiet?: boolean }) {
  return (
    <p role="status" className={cn('flex min-w-0 items-start gap-2 rounded-control px-3 py-2 text-ui-sm text-text', quiet ? 'bg-soft' : 'bg-state-done-soft')}>
      {!quiet && <span className="flex h-lh shrink-0 items-center"><CircleCheck aria-hidden className="size-3.5 shrink-0 text-state-done" /></span>}
      <span className="min-w-0 break-words">{children}</span>
    </p>
  )
}

/** Why the viewer cannot answer: another member holds the session. */
export function Held({ children }: { children: React.ReactNode }) {
  return (
    <p className="flex min-w-0 items-start gap-2 rounded-control bg-soft px-3 py-2 text-ui-sm text-muted">
      <span className="flex h-lh shrink-0 items-center"><Lock aria-hidden className="size-3.5 shrink-0" /></span>
      <span className="min-w-0 break-words">{children}</span>
    </p>
  )
}
