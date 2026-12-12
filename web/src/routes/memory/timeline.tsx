import { useMemo, useRef, useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { CardControls, CardTitle } from '@/components/ui/card'
import { EmptyState } from '@/components/ui/empty-state'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import type { MemoryItem } from '@/lib/types'
import { cn } from '@/lib/utils'
import { kindLabel, sourceLabel, superseded } from '@/routes/memory/model'
import { Byline, PRLink, RunLink } from '@/routes/memory/note'

const day = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })
const clock = new Intl.DateTimeFormat(undefined, { timeStyle: 'short' })
const limit = 48

type Group = { date: string; part: number; notes: MemoryItem[] }

export function MemoryTimeline({ items, agents, onOpen }: { items: MemoryItem[]; agents: Record<string, string>; onOpen: (item: MemoryItem) => void }) {
  const top = useRef<HTMLDivElement>(null)
  const [filter, setFilter] = useState('all')
  const [start, setStart] = useState(0)
  const { byID, replaces } = useMemo(() => {
    const byID = new Map<string, MemoryItem>()
    const replaces = new Map<string, MemoryItem[]>()
    for (const item of items) {
      byID.set(item.id, item)
      if (!item.superseded_by) continue
      const previous = replaces.get(item.superseded_by)
      if (previous) previous.push(item)
      else replaces.set(item.superseded_by, [item])
    }
    return { byID, replaces }
  }, [items])

  // Split busy days so even a single date can't mount the whole workspace.
  const groups = useMemo(() => {
    const groups: Group[] = []
    for (const item of items) {
      if (filter === 'decisions' && item.kind !== 'decision') continue
      const date = day.format(new Date(item.created_at))
      const last = groups.at(-1)
      if (last?.date === date && last.notes.length < limit) last.notes.push(item)
      else groups.push({ date, part: last?.date === date ? last.part + 1 : 1, notes: [item] })
    }
    return groups
  }, [items, filter])

  if (!items.length) return <EmptyState title="No notes yet" />
  const index = Math.min(start, groups.length - 1)
  const current = groups[index]
  let end = index
  let count = 0
  while (groups[end] && count + groups[end].notes.length <= limit) count += groups[end++].notes.length

  function jump(next: number) {
    setStart(next)
    top.current?.scrollIntoView?.({ block: 'start' })
  }

  return (
    <div ref={top} className="mx-auto min-w-0 max-w-3xl pb-4">
      <nav aria-label="Timeline" className="sticky top-0 z-20 flex flex-wrap items-center gap-2 border-b border-seam bg-canvas py-2">
        <RadioPills aria-label="Show notes" value={filter} onValueChange={(value) => { setFilter(value); jump(0) }}>
          <RadioPillsItem value="all">All notes</RadioPillsItem>
          <RadioPillsItem value="decisions">Decisions</RadioPillsItem>
        </RadioPills>
        {current && groups.length > 1 && (
          <div className="flex min-w-0 flex-1 basis-64 items-center gap-1">
            <Button variant="ghost" size="sm" disabled={index === 0} onClick={() => jump(index - 1)}>Newer</Button>
            <input
              type="range" aria-label="Jump to date" aria-valuetext={`${current.date}, part ${current.part}`}
              className="h-7 min-w-0 flex-1 cursor-pointer accent-accent coarse:h-11"
              min={0} max={groups.length - 1} value={index} onChange={(e) => jump(e.target.valueAsNumber)}
            />
            <Button variant="ghost" size="sm" disabled={index === groups.length - 1} onClick={() => jump(index + 1)}>Older</Button>
          </div>
        )}
      </nav>
      {!current && <EmptyState title="No decisions yet" />}
      {groups.slice(index, end).map(({ date, part, notes }) => (
        <section key={`${date}-${part}`} className="ml-1 border-l border-seam pl-3 sm:pl-5">
          <h2 className="pt-4 pb-1 text-ui font-semibold text-text">
            {date}{part > 1 && <span className="font-normal text-muted"> · Part {part}</span>}
          </h2>
          {notes.map((item) => {
            const past = superseded(item)
            const next = item.superseded_by && byID.get(item.superseded_by)
            return (
              <article key={item.id} className="relative flex min-w-0 flex-col gap-1 rounded-control py-2 pr-1 hover:bg-hover">
                <span aria-hidden className={cn(
                  'absolute top-3 -left-3 size-2 -translate-x-1/2 rounded-full ring-2 ring-canvas sm:-left-5',
                  past ? 'border border-control bg-canvas' : 'bg-icon-faint',
                )} />
                <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-ui-sm text-muted">
                  <time dateTime={item.created_at} className="tabular-nums">{clock.format(new Date(item.created_at))}</time>
                  <span className={cn(item.kind === 'decision' && 'font-medium text-text')}>{kindLabel[item.kind]}</span>
                  <span className="min-w-0 truncate">{sourceLabel[item.source]} · <Byline item={item} agents={agents} /></span>
                  {past && <Badge tone="closed">Superseded</Badge>}
                  {item.run_id && <CardControls className="max-w-full"><RunLink id={item.run_id} className="block min-w-0 shrink truncate" /></CardControls>}
                  {item.pr_url && <CardControls><PRLink item={item} className="truncate" /></CardControls>}
                </div>
                <CardTitle onOpen={() => onOpen(item)} className={cn('text-prose after:rounded-control', past && 'text-muted')}>
                  {item.title}
                </CardTitle>
                {next && (
                  <CardControls className="text-ui-sm text-muted">
                    <span className="shrink-0">Replaced by</span>
                    <Button variant="link" size="sm" className="block min-w-0 shrink truncate" onClick={() => onOpen(next)}>{next.title}</Button>
                  </CardControls>
                )}
                {replaces.get(item.id)?.map((previous) => (
                  <CardControls key={previous.id} className="text-ui-sm text-muted">
                    Replaces
                    <Button variant="quiet" size="sm" className="block min-w-0 shrink truncate" onClick={() => onOpen(previous)}>{previous.title}</Button>
                  </CardControls>
                ))}
              </article>
            )
          })}
        </section>
      ))}
      {current && end < groups.length && (
        <Button variant="secondary" className="mt-3" onClick={() => jump(end)}>Older notes · {groups[end].date}</Button>
      )}
    </div>
  )
}
