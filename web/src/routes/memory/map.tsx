import { useLayoutEffect, useMemo, useRef, useState } from 'react'
import { MessageCircleQuestion, Pencil, Pin, ScrollText, X } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { CountBadge } from '@/components/ui/count-badge'
import { EmptyState } from '@/components/ui/empty-state'
import { SearchField } from '@/components/ui/input'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { RelativeTime } from '@/components/ui/relative-time'
import { useElementSize } from '@/lib/hooks'
import type { MemoryItem } from '@/lib/types'
import { cn } from '@/lib/utils'
import { clusters, sourceKey, sources, type Cluster, type Source } from '@/routes/memory/connections'
import { kindLabel, superseded } from '@/routes/memory/model'
import { kindIcons } from '@/routes/memory/row'
import { useStore } from '@/store'

/** Notes a cluster shows before "n more". */
const folded = 5
/** Below this width the clusters share one column beside the sources. */
const twoColumns = 760
/** Below this width, as on a phone, the sources sit above the clusters and no lines are drawn. */
const beside = 560

type Wire = { id: string; from: string; d: string; past: boolean }

const sourceIcons = { member: Pencil, answer: MessageCircleQuestion, report: ScrollText }

function NoteCard({ item, from, dim, lit, selected, onOpen, onPoint }: {
  item: MemoryItem
  from: string
  dim: boolean
  lit: boolean
  selected: boolean
  onOpen: (item: MemoryItem) => void
  onPoint: (id: string | null) => void
}) {
  const Icon = kindIcons[item.kind]
  const past = superseded(item)
  return (
    <Button
      variant="ghost"
      data-note={item.id}
      data-from={from}
      data-past={past || undefined}
      onClick={() => onOpen(item)}
      onPointerEnter={() => onPoint(item.id)}
      onPointerLeave={() => onPoint(null)}
      onFocus={() => onPoint(item.id)}
      onBlur={() => onPoint(null)}
      className={cn(
        'h-auto min-h-15 w-full items-start justify-start gap-2 rounded-control bg-canvas px-2.5 py-2 text-left font-normal whitespace-normal shadow-card hover:not-aria-disabled:bg-canvas hover:shadow-card-hover coarse:h-auto',
        'transition-[opacity,box-shadow,background-color] duration-200 motion-reduce:transition-none',
        selected && 'bg-selection hover:not-aria-disabled:bg-selection',
        dim && !lit && !selected && 'opacity-muted',
        past && 'opacity-muted',
      )}
    >
      <span className="flex h-lh shrink-0 items-center text-ui"><Icon aria-hidden className="size-3.5 shrink-0 text-icon-faint" /></span>
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className={cn('line-clamp-2 text-ui break-words', past ? 'text-muted' : 'text-text')}>{item.title}</span>
        <span className="truncate text-ui-sm text-muted">
          {past && <>Superseded <span className="text-icon-faint">/</span> </>}
          {kindLabel[item.kind]} <span className="text-icon-faint">/</span> <RelativeTime at={item.created_at} compact />
        </span>
      </span>
      {item.pinned_at && <span className="flex h-lh shrink-0 items-center text-ui"><Pin role="img" aria-label="Pinned" className="size-3 shrink-0 fill-current text-muted" /></span>}
    </Button>
  )
}

function ClusterBox({ cluster, dim, lit, selected, onOpen, onPoint }: {
  cluster: Cluster
  dim: (item: MemoryItem) => boolean
  lit: (item: MemoryItem) => boolean
  selected: string | null
  onOpen: (item: MemoryItem) => void
  onPoint: (id: string | null) => void
}) {
  const [open, setOpen] = useState(false)
  const shown = open ? cluster.items : cluster.items.slice(0, folded)
  return (
    <section aria-label={cluster.title} className="flex min-w-0 flex-col gap-1.5 rounded-panel bg-soft p-1.5 ring-1 ring-seam">
      <h3 className="flex min-w-0 items-baseline gap-1.5 px-1.5 pt-0.5 text-ui font-medium text-text">
        <span className={cn('truncate', cluster.key.includes('/') || cluster.key.includes('.') ? 'font-code text-ui-sm' : 'text-ui')}>{cluster.title}</span>
        <span className="text-ui-sm font-normal text-muted tabular-nums">{cluster.items.length}</span>
      </h3>
      {shown.map((item) => (
        <NoteCard key={item.id} item={item} from={sourceKey(item)} dim={dim(item)} lit={lit(item)} selected={item.id === selected} onOpen={onOpen} onPoint={onPoint} />
      ))}
      {cluster.items.length > folded && (
        <Button variant="quiet" size="sm" className="self-start px-1.5" onClick={() => setOpen(!open)}>
          {open ? 'Show fewer' : `${cluster.items.length - folded} more`}
        </Button>
      )}
    </section>
  )
}

/** Clusters over two columns, each to the shorter one, by the cards it shows. */
function balance(list: Cluster[]): [Cluster[], Cluster[]] {
  const columns: [Cluster[], Cluster[]] = [[], []]
  const heights = [0, 0]
  for (const cluster of list) {
    const side = heights[0] <= heights[1] ? 0 : 1
    columns[side].push(cluster)
    heights[side] += Math.min(folded, cluster.items.length) + 1
  }
  return columns
}

/**
 * Where notes came from: the sessions and people that wrote them in the
 * middle, the notes clustered by the place in the repository they cite (or
 * by kind) on both sides, and a line from each note to its source. Pointing
 * at a source lights its notes; pointing at a note lights the notes that
 * cite its files. Search dims what does not match.
 */
export function MemoryMap({ items, selected, agents, onOpen }: {
  items: MemoryItem[]
  selected: string | null
  agents: Record<string, string>
  onOpen: (item: MemoryItem) => void
}) {
  const [byKind, setByKind] = useState(false)
  const [query, setQuery] = useState('')
  const [pointed, setPointed] = useState<string | null>(null)
  const [source, setSource] = useState<string | null>(null)
  const [wires, setWires] = useState<Wire[]>([])
  const box = useRef<HTMLDivElement>(null)
  const [sizer, { width }] = useElementSize<HTMLDivElement>()
  const runs = useStore((s) => s.runs)
  const self = useStore((s) => s.info?.member.id)
  const needle = query.trim().toLowerCase()

  const matches = useMemo(() => new Set(needle ? items.filter((item) =>
    [item.title, item.body, item.pr_url, item.run_id, ...(item.files ?? [])].some((text) => text?.toLowerCase().includes(needle)),
  ).map((item) => item.id) : []), [items, needle])
  const groups = useMemo(() => clusters(items, byKind), [items, byKind])
  const two = width >= twoColumns
  const stacked = width < beside
  const [left, right] = useMemo(() => (two ? balance(groups) : [[], groups]), [groups, two])

  const origins = useMemo(() => {
    // Each source sits beside the middle of its notes, by their place down the columns.
    const place = new Map<string, number>()
    for (const column of [left, right]) {
      let y = 0
      for (const cluster of column) {
        y += 1
        for (const item of cluster.items.slice(0, folded)) place.set(item.id, y++)
      }
    }
    const list = sources(items, (id) => runs[id]?.title, (item) => (item.author_id && item.author_id === self ? 'you' : item.author_name || 'an unknown member'), agents)
    const mean = (s: Source) => {
      const ys = s.items.flatMap((item) => (place.has(item.id) ? [place.get(item.id)!] : []))
      return ys.length ? ys.reduce((a, b) => a + b, 0) / ys.length : Number.MAX_SAFE_INTEGER
    }
    return list.sort((a, b) => mean(a) - mean(b))
  }, [items, left, right, runs, self, agents])

  const point = items.find((item) => item.id === pointed)
  const files = new Set(point?.files)
  const lit = (item: MemoryItem) => item.id === pointed || item.id === selected || (source !== null && sourceKey(item) === source)
    || Boolean(point && item.files?.some((file) => files.has(file)))
  const focusing = Boolean(pointed || source || needle)
  const dim = (item: MemoryItem) => (needle ? !matches.has(item.id) : focusing)

  useLayoutEffect(() => {
    const root = box.current
    if (!root) return
    const measure = () => {
      const base = root.getBoundingClientRect()
      const anchors = new Map([...root.querySelectorAll<HTMLElement>('[data-source]')].map((el) => [el.dataset.source, el]))
      const next: Wire[] = []
      for (const card of root.querySelectorAll<HTMLElement>('[data-note]')) {
        const from = anchors.get(card.dataset.from)
        if (!from) continue
        const a = card.getBoundingClientRect()
        const b = from.getBoundingClientRect()
        const before = a.right <= b.left
        const x1 = (before ? a.right : a.left) - base.left
        const x2 = (before ? b.left : b.right) - base.left
        const y1 = a.top + a.height / 2 - base.top
        const y2 = b.top + b.height / 2 - base.top
        const mid = (x1 + x2) / 2
        next.push({ id: card.dataset.note!, from: card.dataset.from!, past: card.dataset.past !== undefined, d: `M${x1} ${y1}C${mid} ${y1} ${mid} ${y2} ${x2} ${y2}` })
      }
      setWires(next)
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(root)
    return () => observer.disconnect()
  }, [left, right, origins])

  if (!items.length) {
    return <EmptyState framed title="No notes to map yet">Notes appear here beside the session or person that wrote them.</EmptyState>
  }
  const shownCount = items.length
  const litWire = (wire: Wire) => {
    const item = items.find((note) => note.id === wire.id)
    return Boolean(item && lit(item)) && (!needle || matches.has(wire.id))
  }
  return (
    <div ref={sizer} className="flex min-w-0 flex-col gap-4">
      <div role="toolbar" aria-label="Map controls" className="@container flex min-w-0 items-center gap-2 max-md:flex-col max-md:items-stretch">
        <SearchField aria-label="Search map" placeholder="Search map" className="w-56 min-w-36 shrink-[100] max-md:w-full" value={query} onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== 'Escape' || !query || e.nativeEvent.isComposing) return
            e.preventDefault()
            e.stopPropagation()
            setQuery('')
          }}>
          {query && <Button variant="ghost" size="icon-sm" label="Clear map search" className="absolute right-0.5" onClick={() => setQuery('')}><X /></Button>}
        </SearchField>
        <div className="flex min-w-0 flex-auto items-center gap-2">
        <RadioPills aria-label="Cluster by" value={byKind ? 'kind' : 'file'} onValueChange={(value) => setByKind(value === 'kind')} className="min-w-0">
          <RadioPillsItem value="file">Topic and file</RadioPillsItem>
          <RadioPillsItem value="kind">Kind</RadioPillsItem>
        </RadioPills>
        <span className="ml-auto shrink-0 text-ui-sm text-icon-faint tabular-nums">
          {`${shownCount} ${shownCount === 1 ? 'note' : 'notes'}`}
          {/* The map's own source column names the sources when the row is short. */}
          <span className="@max-[36rem]:hidden">{` from ${origins.length} ${origins.length === 1 ? 'source' : 'sources'}`}</span>
          {needle && ` / ${matches.size} ${matches.size === 1 ? 'match' : 'matches'}`}
        </span>
        </div>
      </div>
      {needle && matches.size === 0 && (
        <EmptyState title="No notes match" action={<Button variant="quiet" onClick={() => setQuery('')}>Clear search</Button>} className="py-8" />
      )}
      <div ref={box} className={cn('relative grid items-start gap-x-14 gap-y-4', stacked ? 'grid-cols-1' : two ? 'grid-cols-[minmax(0,1fr)_minmax(11rem,15rem)_minmax(0,1fr)]' : 'grid-cols-[minmax(10rem,13rem)_minmax(0,1fr)]')}>
        {!stacked && (
          <svg aria-hidden className="pointer-events-none absolute inset-0 size-full overflow-visible" fill="none">
            {wires.map((wire) => (
              <path key={wire.id} d={wire.d} strokeWidth={1}
                strokeDasharray={wire.past ? '3 3' : undefined}
                className={cn('transition-[stroke] duration-200 motion-reduce:transition-none', litWire(wire) ? 'stroke-text' : focusing ? 'stroke-seam' : 'stroke-icon-faint')} />
            ))}
          </svg>
        )}
        {two && (
          <div className="flex min-w-0 flex-col gap-4">
            {left.map((cluster) => <ClusterBox key={cluster.key} cluster={cluster} dim={dim} lit={lit} selected={selected} onOpen={onOpen} onPoint={setPointed} />)}
          </div>
        )}
        <div className="flex min-w-0 flex-col gap-2">
          <h3 className="text-center text-eyebrow text-icon-faint">Where notes came from</h3>
          {origins.map((origin) => {
            const Icon = origin.harness ? undefined : sourceIcons[origin.items[0].source as keyof typeof sourceIcons] ?? Pencil
            const chosen = source === origin.key
            return (
              <Button
                key={origin.key}
                variant="ghost"
                data-source={origin.key}
                aria-pressed={chosen}
                onClick={() => setSource(chosen ? null : origin.key)}
                onPointerEnter={() => setSource((current) => current ?? origin.key)}
                onPointerLeave={() => setSource((current) => (current === origin.key && !chosen ? null : current))}
                className={cn(
                  'h-auto min-h-15 w-full items-start justify-start gap-2 rounded-control bg-canvas px-2.5 py-2 text-left font-normal whitespace-normal shadow-card hover:not-aria-disabled:bg-canvas hover:shadow-card-hover coarse:h-auto aria-pressed:bg-selection',
                  focusing && source !== origin.key && !origin.items.some((item) => lit(item)) && 'opacity-muted',
                )}
              >
                {origin.harness ? <span className="flex h-lh shrink-0 items-center text-ui"><AgentGlyph agent={origin.harness} className="size-3.5 shrink-0 text-muted" /></span> : Icon && <span className="flex h-lh shrink-0 items-center text-ui"><Icon aria-hidden className="size-3.5 shrink-0 text-icon-faint" /></span>}
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="line-clamp-2 text-ui break-words text-text">{origin.title}</span>
                  {origin.meta && <span className="truncate text-ui-sm text-muted">{origin.meta}</span>}
                </span>
                <CountBadge>{origin.items.length}</CountBadge>
              </Button>
            )
          })}
        </div>
        <div className="flex min-w-0 flex-col gap-4">
          {right.map((cluster) => <ClusterBox key={cluster.key} cluster={cluster} dim={dim} lit={lit} selected={selected} onOpen={onOpen} onPoint={setPointed} />)}
        </div>
      </div>
    </div>
  )
}
