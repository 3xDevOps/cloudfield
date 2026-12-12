import { useMemo, useRef, useState } from 'react'
import { ArrowLeft, ChevronLeft, ChevronRight, Search, X } from '@/components/icons'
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

const pageSize = 6

export function Atlas({ items, initialKind, onOpen }: {
  items: MemoryItem[]
  initialKind?: MemoryKind
  onOpen: (item: MemoryItem) => void
}) {
  const [files, setFiles] = useState(false)
  const [group, setGroup] = useState<string | undefined>(initialKind)
  const [selected, setSelected] = useState<string>()
  const [query, setQuery] = useState('')
  const [offset, setOffset] = useState(0)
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
  const start = Math.min(offset, Math.max(0, Math.floor((count - 1) / pageSize) * pageSize))
  const end = Math.min(count, start + pageSize)

  function zoom(id?: string, key = group) {
    setSelected(id)
    setGroup(key)
    setOffset(0)
    heading.current?.focus({ preventScroll: true })
    heading.current?.scrollIntoView?.({ block: 'nearest' })
  }

  function search(value: string) {
    setQuery(value)
    setSelected(undefined)
    setGroup(undefined)
    setOffset(0)
  }

  const nodes: Node[] = []
  for (let i = start; i < end; i++) {
    const item = focus ? related[i].item : notes?.[i]
    if (item) {
      const detail = focus ? related[i].reason : superseded(item) ? 'Superseded' : kindLabel[item.kind]
      nodes.push({ key: item.id, label: item.title, detail, kind: item.kind, highlight: Boolean(needle) && matches.includes(item), onSelect: () => zoom(item.id) })
    } else {
      const { key, title, items, kind } = groups[i]
      nodes.push({ key, label: title, kind, detail: `${items.length} ${items.length === 1 ? 'note' : 'notes'}`, onSelect: () => zoom(undefined, key) })
    }
  }

  if (!items.length) return <EmptyState title="No notes to map yet">Add a note, then open a group to explore it.</EmptyState>
  return (
    <div className="space-y-3 py-3">
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative flex min-w-0 flex-1 basis-56 items-center">
          <Search aria-hidden className="absolute left-2 size-4 text-muted" />
          <Input type="search" aria-label="Search map" placeholder="Search notes, files or sessions…" className="pr-9 pl-8 coarse:pr-12 [&::-webkit-search-cancel-button]:appearance-none"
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
              setOffset(0)
              heading.current?.focus()
            }
          }}><ArrowLeft aria-hidden /> Zoom out</Button>
        )}
        <h2 ref={heading} tabIndex={-1} className="min-w-0 flex-1 text-title wrap-anywhere outline-none">
          {focus ? 'Connections' : cluster?.title ?? (needle ? 'Search results' : 'Workspace map')}
        </h2>
        {count > pageSize && (
          <div className="flex items-center gap-1 text-ui-sm text-muted tabular-nums">
            <Button variant="ghost" size="icon" label="Previous nodes" disabled={!start} onClick={() => setOffset(start - pageSize)}><ChevronLeft /></Button>
            {start + 1}–{end} of {count}
            <Button variant="ghost" size="icon" label="Next nodes" disabled={end >= count} onClick={() => setOffset(end)}><ChevronRight /></Button>
          </div>
        )}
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
      {nodes.length ? (
        <>
          <Constellation nodes={nodes} count={focus || notes ? count : items.length} caption={focus ? 'links' : 'notes'} />
          <p className="text-ui-sm text-muted">
            {focus ? 'Each link shows a replacement, a shared session, a pull request or an exact file path.'
              : notes ? 'Select a note to see its connections, including superseded notes.'
                : 'Zoom into a group to explore notes and their history.'}
          </p>
          {focus && (
            <ul aria-label="Related notes" className="divide-y divide-seam">
              {related.slice(start, end).map(({ item, reason }) => (
                <li key={item.id} className="flex flex-wrap items-center gap-x-3 py-2">
                  <span className="min-w-0 flex-1 basis-40 text-ui-sm text-muted wrap-anywhere">{reason}</span>
                  <Button variant="link" className="min-w-0 flex-1 basis-60 justify-start text-left whitespace-normal wrap-anywhere" onClick={() => onOpen(item)}>{item.title}</Button>
                </li>
              ))}
            </ul>
          )}
        </>
      ) : focus ? (
        <EmptyState title="No connections yet">No other note cites the same file, session or pull request, or replaces this note.</EmptyState>
      ) : <EmptyState title="No matching notes" action={<Button variant="secondary" onClick={() => search('')}>Clear search</Button>} />}
    </div>
  )
}
