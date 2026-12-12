import { useMemo, type ReactNode } from 'react'
import { ArrowRight } from '@/components/icons'
import { Button } from '@/components/ui/button'
import type { MemoryItem, MemoryKind } from '@/lib/types'
import { clusters } from '@/routes/memory/connections'
import { Constellation } from '@/routes/memory/constellation'

export function Overview({ items, recent, children, onMap, onList, row }: {
  items: MemoryItem[]
  recent: MemoryItem[]
  children: ReactNode
  onMap: (kind?: MemoryKind) => void
  onList: () => void
  row: (item: MemoryItem) => ReactNode
}) {
  const groups = useMemo(() => clusters(items, false), [items])
  const latest = recent.slice(0, 6)
  return (
    <div className="grid min-w-0 grid-cols-1 items-start gap-4 @3xl/explorer:grid-cols-[minmax(0,1fr)_19rem]">
        <section className="min-w-0 space-y-2">
          <header className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-title">Memory atlas</h2>
            <Button variant="secondary" size="sm" onClick={() => onMap()}>Full map <ArrowRight aria-hidden /></Button>
          </header>
          {items.length ? (
            <Constellation count={items.length} caption="in view" nodes={groups.map(({ key, title, items, kind }) => ({
              key, label: title, kind, detail: `${items.length} ${items.length === 1 ? 'note' : 'notes'}`,
              onSelect: () => onMap(items[0].kind),
            }))} />
          ) : (
            <p className="rounded-panel border border-seam bg-chrome p-4 text-ui text-muted">No notes yet. Keep decisions, conventions and gotchas here. Pin a note to include its title in new session briefs.</p>
          )}
          {items.length > 0 && <p className="text-ui-sm text-muted">Pins and recent notes by kind. Open a group to explore its full history.</p>}
        </section>
        <div className="min-w-0 @3xl/explorer:col-start-2 @3xl/explorer:row-span-2 @3xl/explorer:row-start-1">{children}</div>
        {!!latest.length && (
          <section className="min-w-0">
            <header className="flex items-center justify-between gap-2 border-t border-seam pt-3 pb-1">
              <h2 className="text-title">Recently learned</h2>
              <Button variant="link" size="sm" onClick={onList}>Search all notes</Button>
            </header>
            <ul aria-label="Notes">
              {latest.map((item) => <li key={item.id}><div data-glide-key={item.id}>{row(item)}</div></li>)}
            </ul>
          </section>
        )}
    </div>
  )
}
