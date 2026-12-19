import { type ReactNode, type RefObject, useEffect, useRef } from 'react'
import { X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { FadeStrip } from '@/components/ui/fade-strip'
import { SearchField } from '@/components/ui/input'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { filters, type Filter } from '@/routes/memory/model'

/** The search and filter apply together. Counts describe the workspace, not the search results. */
export function ShowBar({
  filter,
  onFilter,
  counts,
  typed,
  onTyped,
  onClear,
  searchRef,
  children,
}: {
  filter: Filter
  onFilter: (filter: Filter) => void
  counts?: Partial<Record<Filter, string>>
  typed: string
  onTyped: (typed: string) => void
  onClear: () => void
  searchRef: RefObject<HTMLInputElement | null>
  children: ReactNode
}) {
  const pills = useRef<HTMLDivElement>(null)
  // Returning counts widen the strip. Live updates must not undo a swipe to another pill.
  const showCounts = counts !== undefined

  useEffect(() => {
    pills.current?.querySelector('[data-state=checked]')?.scrollIntoView?.({ inline: 'nearest', block: 'nearest' })
  }, [filter, showCounts])

  return (
    <div className="flex shrink-0 flex-col gap-2 border-b border-seam bg-chrome px-3 py-2 sm:px-4 sm:py-3">
      <div className="flex items-center gap-2">
        <SearchField
          ref={searchRef}
          aria-label="Search notes"
          placeholder={filters.find((f) => f.value === filter)!.search}
          className="flex-1"
          value={typed}
          onChange={(e) => onTyped(e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== 'Escape' || !typed || e.nativeEvent.isComposing) return
            e.preventDefault()
            e.stopPropagation()
            onClear()
          }}
        >
          {typed && (
            <Button variant="ghost" size="icon-sm" label="Clear search" className="absolute right-0.5" onClick={onClear}>
              <X />
            </Button>
          )}
        </SearchField>
        {children}
      </div>
      <FadeStrip className="flex-none">
        <RadioPills ref={pills} aria-label="Show" className="max-w-none flex-nowrap" value={filter} onValueChange={(value) => onFilter(value as Filter)}>
          {filters.map((f) => (
            <RadioPillsItem key={f.value} value={f.value}>
              {f.label}
              {counts?.[f.value] && ' '}
              {counts?.[f.value] && <span className="text-ui-sm font-normal text-muted tabular-nums">{counts[f.value]}</span>}
            </RadioPillsItem>
          ))}
        </RadioPills>
      </FadeStrip>
    </div>
  )
}
