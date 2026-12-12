import { useMemo, useRef, useState } from 'react'
import { ArrowLeft, Network, Search, X } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { Input } from '@/components/ui/input'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import type { MemoryItem, MemoryKind } from '@/lib/types'
import { clusters, connections } from '@/routes/memory/connections'
import { Constellation, type Node } from '@/routes/memory/constellation'
import { byteLength, kindLabel, superseded } from '@/routes/memory/model'
import { PinBadge } from '@/routes/memory/note'

const batch = 48

export function Atlas({ items, initialKind, onOpen }: {
  items: MemoryItem[]
  initialKind?: MemoryKind
  onOpen: (item: MemoryItem) => void
}) {
  const [files, setFiles] = useState(false)
  const [group, setGroup] = useState<string | undefined>(initialKind)
  const [selected, setSelected] = useState<string>()
  const [query, setQuery] = useState('')
  const [limit, setLimit] = useState(batch)
  const heading = useRef<HTMLHeadingElement>(null)
  const needle = query.trim().toLowerCase()
  const matches = useMemo(() => needle ? items.filter((item) =>
    [item.title, item.body, item.pr_url, item.run_id, ...(item.files ?? [])].some((text) => text?.toLowerCase().includes(needle)),
  ) : items, [items, needle])
  const groups = useMemo(() => clusters(matches, files), [matches, files])
  const cluster = groups.find((entry) => entry.key === group)
  const focus = items.find((item) => item.id === selected)
  const related = useMemo(() => focus ? connections(focus, items) : [], [items, focus])
  const notes = cluster?.items ?? (needle ? matches : undefined)
  const count = focus ? related.length : notes?.length ?? groups.length

  function zoom(id?: string, key = group) {
    setSelected(id)
    setGroup(key)
    setLimit(batch)
    heading.current?.focus({ preventScroll: true })
    heading.current?.scrollIntoView?.({ block: 'nearest' })
  }

  function search(value: string) {
    setQuery(value)
    setSelected(undefined)
    setGroup(undefined)
    setLimit(batch)
  }

  const nodes: Node[] = related.slice(0, 6).map(({ item, reason }) => ({
    key: item.id, label: item.title, kind: item.kind, detail: reason,
    highlight: Boolean(needle) && matches.includes(item), onSelect: () => zoom(item.id),
  }))

  if (!items.length) return <EmptyState title="No notes to map yet">Add a note, then open a group to explore it.</EmptyState>
  return (
    <div className="space-y-3 py-3">
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative flex min-w-0 flex-1 basis-56 items-center">
          <Search aria-hidden className="absolute left-2 size-4 text-muted" />
          <Input type="search" aria-label="Search map" placeholder="Search map" className="pr-9 pl-8 coarse:pr-12 [&::-webkit-search-cancel-button]:appearance-none"
            value={query} onChange={(e) => search(e.target.value)} />
          {query && <Button variant="ghost" size="icon-sm" label="Clear map search" className="absolute right-0.5" onClick={() => search('')}><X /></Button>}
        </div>
        {!needle && (
          <RadioPills aria-label="Group by" value={files ? 'file' : 'kind'} onValueChange={(value) => {
            setFiles(value === 'file')
            search('')
          }}>
            <RadioPillsItem value="kind">By kind</RadioPillsItem>
            <RadioPillsItem value="file">By file</RadioPillsItem>
          </RadioPills>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        {(focus || cluster) && (
          <Button variant="secondary" size="sm" onClick={() => {
            if (focus) zoom()
            else {
              setGroup(undefined)
              setLimit(batch)
              heading.current?.focus()
            }
          }}><ArrowLeft aria-hidden /> Zoom out</Button>
        )}
        <h2 ref={heading} tabIndex={-1} className="min-w-0 flex-1 text-title wrap-anywhere outline-none">
          {focus ? 'Connections' : cluster?.title ?? (needle ? 'Search results' : 'Workspace map')}
        </h2>
        <span className="text-ui-sm text-muted tabular-nums">{count.toLocaleString()} {focus ? 'connection' : notes ? 'note' : 'group'}{count !== 1 && 's'}</span>
      </div>
      {focus && (
        <section aria-label="Selected note" className="flex flex-wrap items-center gap-3 rounded-panel border border-seam bg-chrome p-3">
          <div className="min-w-0 flex-1 basis-64 space-y-1">
            <div className="flex flex-wrap items-center gap-2 text-ui-sm text-muted">
              {kindLabel[focus.kind]} · {focus.author_name || 'Unknown author'}
              {focus.pinned_at && <PinBadge item={focus} />}
              {superseded(focus) && <Badge tone="closed">Superseded</Badge>}
            </div>
            <h3 className="text-prose font-medium wrap-anywhere">{focus.title}</h3>
            {!focus.pinned_at && !superseded(focus) && (
              <p className="text-ui-sm text-muted">Searchable. Pinning would use {byteLength(focus.title) + 64} bytes of the pin budget.</p>
            )}
          </div>
          <Button variant="secondary" onClick={() => onOpen(focus)}>Open note</Button>
        </section>
      )}
      {focus ? (nodes.length ? (
        <>
          <Constellation title={focus.title} nodes={nodes} count={count} caption={count === 1 ? 'link' : 'links'} />
          <p className="text-ui-sm text-muted">{count > nodes.length && 'The map shows the first six connections. '}Select a neighbour to explore it or open its note below.</p>
          <ul aria-label="Related notes" className="divide-y divide-seam">
            {related.slice(0, limit).map(({ item, reason }) => (
              <li key={item.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2">
                <span className="min-w-0 text-ui-sm text-muted wrap-anywhere">{reason}</span>
                <Button variant="link" className="min-w-0 max-w-full shrink text-left whitespace-normal wrap-anywhere" onClick={() => onOpen(item)}>{item.title}</Button>
                {superseded(item) && <Badge tone="closed">Superseded</Badge>}
                <Button variant="ghost" size="icon" className="ml-auto" label={'Explore ' + item.title} onClick={() => zoom(item.id)}><Network /></Button>
              </li>
            ))}
          </ul>
        </>
      ) : <EmptyState title="No connections yet">No other note cites the same file, session or pull request, or replaces this note.</EmptyState>) : (
        <div className="grid min-w-0 gap-2 @xl/explorer:grid-cols-2 @4xl/explorer:grid-cols-3">
          {notes ? notes.slice(0, limit).map((item) => (
            <Button key={item.id} variant="secondary" onClick={() => zoom(item.id)}
              className="h-auto min-h-16 flex-col items-start p-3 text-left whitespace-normal coarse:h-auto">
              <span className="line-clamp-2 wrap-anywhere">{item.title}</span>
              <span className="flex items-center gap-2 text-ui-sm font-normal text-muted">
                {kindLabel[item.kind]}
                {superseded(item) && <Badge tone="closed">Superseded</Badge>}
              </span>
            </Button>
          )) : groups.slice(0, limit).map((entry) => (
            <Button variant="secondary" key={entry.key} className="h-auto min-h-16 justify-between gap-3 p-3 text-left whitespace-normal coarse:h-auto" onClick={() => zoom(undefined, entry.key)}>
              <span className="wrap-anywhere">{entry.title}</span>
              <span className="shrink-0 text-ui-sm text-muted tabular-nums">{entry.items.length} {entry.items.length === 1 ? 'note' : 'notes'}</span>
            </Button>
          ))}
          {!count && <EmptyState title="No matching notes" action={<Button variant="secondary" onClick={() => search('')}>Clear search</Button>} />}
        </div>
      )}
      {count > limit && <Button variant="secondary" onClick={() => setLimit(limit + batch)}>Show more ({count - limit} left)</Button>}
    </div>
  )
}
