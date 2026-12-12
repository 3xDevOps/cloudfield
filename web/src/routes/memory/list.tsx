import type { ReactNode, Ref } from 'react'
import { BookMarked, Search } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { FailureCallout } from '@/components/ui/failure-callout'
import { SectionLabel } from '@/components/ui/section-label'
import { Skeleton } from '@/components/ui/skeleton'
import type { MemoryItem } from '@/lib/types'
import { cn } from '@/lib/utils'
import { filters } from '@/routes/memory/model'
import type { Load } from '@/routes/memory/use-notes'

/**
 * The list area: skeleton rows on a slow first read, the failure with Retry,
 * an empty state, or the notes, pinned first. Pinned and Newest (Best matches
 * while searching) head the two groups when both have notes, inside one list
 * so a pin moves its row without remounting it, focus included. While a new
 * filter or search is read, the old list stays, dimmed.
 */
export function NoteList({
  load,
  items,
  stale,
  skeleton,
  listRef,
  onRetry,
  onReset,
  row,
}: {
  load: Load
  items: MemoryItem[]
  stale: boolean
  skeleton: boolean
  listRef: Ref<HTMLDivElement>
  onRetry: () => void
  onReset: () => void
  row: (item: MemoryItem) => ReactNode
}) {
  const pinned = items.filter((item) => item.pinned_at).length
  const headed = pinned > 0 && pinned < items.length
  const heading = (index: number) => {
    if (!headed || (index !== 0 && index !== pinned)) return null
    const label = index === 0 ? 'Pinned' : load.kind === 'ready' && load.words ? 'Best matches' : 'Newest'
    return <SectionLabel as="h2" className={cn('px-2.5 pb-1', index === 0 ? 'pt-2 text-accent' : 'border-t border-seam pt-3')}>{label}</SectionLabel>
  }

  return (
    <div
      ref={listRef}
      aria-busy={stale}
      className={cn('min-h-0 flex-1 overflow-y-auto overscroll-contain p-1.5 transition-opacity duration-200 motion-reduce:transition-none', stale && 'opacity-50')}
    >
      <div className="min-w-0">
        {load.kind === 'loading' && skeleton && (
          <div aria-hidden className="flex flex-col gap-1.5 px-2.5 py-2">
            {[0, 1, 2].map((i) => <Skeleton key={i} className="h-12" />)}
          </div>
        )}
        {load.kind === 'failed' && <div className="p-2.5"><FailureCallout error={load.message} onRetry={onRetry} /></div>}
        {load.kind === 'ready' && items.length === 0 && (
          load.words || load.filter !== 'all'
            ? (
              <EmptyState
                icon={<Search />}
                title="No matching notes"
                action={<Button variant="secondary" onClick={onReset}>Reset filters</Button>}
                className="py-10 [overflow-wrap:anywhere]"
              >
                {filters.find((f) => f.value === load.filter)!.empty}{load.words ? <> match “{load.words}”</> : null}.
              </EmptyState>
            )
            : (
              <EmptyState icon={<BookMarked />} title="No notes yet" className="py-10">
                Keep decisions, conventions and gotchas here for the team. Sessions can search every note. Pin one to include its title in new session briefs.
              </EmptyState>
            )
        )}
        {items.length > 0 && (
          <ul aria-label="Notes" className="flex min-w-0 flex-col">
            {items.map((item, index) => (
              <li key={item.id} className="min-w-0">
                {heading(index)}
                <div data-glide-key={item.id}>{row(item)}</div>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  )
}
