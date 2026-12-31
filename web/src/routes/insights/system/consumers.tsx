import { useRef, useState, type RefObject } from 'react'
import { ChevronRight } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { ProgressBar } from '@/components/ui/progress-bar'
import { StatusMark } from '@/components/ui/status-dot'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { formatBytes } from '@/lib/format'
import { useElementSize } from '@/lib/hooks'
import { presentRun, stateLabel, stateMark, stateTone } from '@/lib/status'
import type { SystemContainer } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { Swatch } from '@/routes/insights/activity-chart'
import { plural } from '@/routes/insights/model'
import { Panel } from '@/routes/insights/sections'
import { MemoryPiles, memoryUse, pileLabel } from '@/routes/insights/system/memory-piles'
import {
  breakdown,
  containerKey,
  coresText,
  cpuCapacity,
  limitShare,
  memoryPiles,
  metricLimit,
  metricValue,
  nearLimit,
  percentText,
  ranked,
  throttledAbove,
  type Metric,
  type Slice,
  type Slots,
} from '@/routes/insights/system/model'
import { useNames } from '@/routes/insights/system/names'
import { Sparkline } from '@/routes/insights/system/sparkline'
import type { SystemStats } from '@/routes/insights/system/use-system-stats'
import { useStore } from '@/store'
import { useStateContext } from '@/store/hooks'

const metrics: { id: Metric; label: string }[] = [
  { id: 'cpu', label: 'CPU' },
  { id: 'memory', label: 'Memory' },
]

const slotFill = ['bg-series-1', 'bg-series-2', 'bg-series-3', 'bg-series-4', 'bg-series-5', 'bg-series-7', 'bg-series-8']
const slotText = ['text-series-1', 'text-series-2', 'text-series-3', 'text-series-4', 'text-series-5', 'text-series-7', 'text-series-8']
const kindFill = { other: 'bg-series-other', rest: 'bg-series-rest', free: 'bg-text/(--tone-wash)' }

const cores = (value: number) => `${coresText(value)} cores`

function sliceFill(slice: Slice, slots: Slots): string {
  return slice.kind === 'run' ? slotFill[slots.get(slice.key)!] : kindFill[slice.kind]
}

function MetricToggle({ metric, onChange }: { metric: Metric; onChange: (m: Metric) => void }) {
  return (
    <Tabs value={metric} onValueChange={(value) => onChange(value as Metric)}>
      <TabsList look="segmented" aria-label="Resource">
        {metrics.map((m) => <TabsTrigger key={m.id} value={m.id}>{m.label}</TabsTrigger>)}
      </TabsList>
    </Tabs>
  )
}

export function Consumers({ stats }: { stats: SystemStats }) {
  const [metric, setMetric] = useState<Metric>('cpu')
  // The slot map lives in a ref so a run keeps its colour across polls and metric switches.
  const slotsRef = useRef<Slots>(new Map())
  return (
    <Panel title="Resources by session" note="Right now" aside={<MetricToggle metric={metric} onChange={setMetric} />}>
      {metric === 'cpu' ? <CpuUse stats={stats} slotsRef={slotsRef} /> : <MemoryUse stats={stats} />}
    </Panel>
  )
}

/** What the list below a chart is narrowed to, and the way back. */
function Showing({ text, onClear }: { text: string; onClear: () => void }) {
  return (
    <p className="flex flex-wrap items-center gap-x-2 text-ui-sm text-muted">
      <span>{text}</span>
      <Button variant="quiet" size="sm" onClick={onClear}>Show all</Button>
    </p>
  )
}

/** Opens a sandbox's session, or the viewer's own Environment; the Environment page opens nobody else's. */
function useOpen(): (c: SystemContainer) => (() => void) | undefined {
  const navigate = useStore((s) => s.navigate)
  const selfID = useStore((s) => s.info?.member?.id)
  return (c) => (c.owner_kind !== 'member' ? () => navigate('run', { runId: c.owner_id }) : c.owner_id === selfID ? () => navigate('environment') : undefined)
}

/** Room for a range's label, such as 512-768 MB. */
const pileWidth = 80

function MemoryUse({ stats }: { stats: SystemStats }) {
  const [picked, setPicked] = useState<{ from: number; to: number }>()
  const [plot, { width }] = useElementSize<HTMLDivElement>()
  const openOf = useOpen()
  const { containers, others } = stats
  const piles = memoryPiles(containers, Math.min(12, Math.max(1, Math.floor(width / pileWidth))))
  const pile = picked && piles.find((p) => p.from === picked.from && p.to === picked.to && p.containers.length > 0)
  // A poll or a resize can empty the picked range or redraw the scale without it; it must not come back on its own.
  if (picked && !pile) setPicked(undefined)
  return (
    <>
      {containers.length > 0 && <MemoryPiles plot={plot} width={width} piles={piles} openOf={openOf} picked={pile} onPick={(next) => setPicked(next === pile ? undefined : next)} />}
      {pile && <Showing text={`Showing ${plural(pile.containers.length, 'sandbox', 'sandboxes')} using ${pileLabel(pile)}`} onClear={() => setPicked(undefined)} />}
      <Rows stats={stats} metric="memory" rows={ranked(pile ? pile.containers : containers, 'memory')} />
      {others && others.containers > 0 && <p className="text-ui-sm text-muted">Not shown: {plural(others.containers, 'other sandbox', 'other sandboxes')}.</p>}
    </>
  )
}

function CpuUse({ stats, slotsRef }: { stats: SystemStats; slotsRef: RefObject<Slots> }) {
  const [picked, setPicked] = useState('')
  const names = useNames()
  const capacity = cpuCapacity(stats.host, stats.samples.at(-1))
  const { containers } = stats
  const result = breakdown(containers, capacity, stats.others?.cpu_cores ?? 0, slotsRef.current, names.container)
  slotsRef.current = result.slots
  const selected = result.slices.find((s) => s.key === picked && (s.kind === 'run' || s.kind === 'other'))
  const toggle = (slice: Slice) => setPicked(selected?.key === slice.key ? '' : slice.key)
  const rows = ranked(containers, 'cpu')
  const shown = selected ? rows.filter((c) => selected.containers.some((s) => containerKey(s) === containerKey(c))) : rows
  const used = capacity.capacity > 0 ? (capacity.used / capacity.capacity) * 100 : 0
  const total = result.slices.reduce((sum, s) => sum + s.value, 0) || 1

  return (
    <>
      <p className="flex flex-wrap items-baseline gap-x-2">
        <span className="text-stat tabular-nums">{percentText(used)}</span>
        <span className="text-ui text-muted">used</span>
        <span className="text-ui-sm text-muted tabular-nums">
          {coresText(capacity.used)} of {stats.host.cpu_cores} cores
        </span>
      </p>
      <div aria-hidden className="flex h-2 min-w-0 gap-0.5">
        {result.slices.filter((s) => s.value > 0).map((slice) => (
          <span
            key={slice.key}
            className={cn('h-full min-w-0.5 rounded-xs transition-opacity motion-reduce:transition-none', sliceFill(slice, result.slots), selected && selected.key !== slice.key && 'opacity-40')}
            style={{ width: `${(slice.value / total) * 100}%` }}
          />
        ))}
      </div>
      <ul aria-label="Slices" className="-mx-1.5 flex min-w-0 flex-wrap gap-x-1 gap-y-0.5">
        {result.slices.map((slice) => {
          const content = (
            <>
              <Swatch fill={sliceFill(slice, result.slots)} />
              <span className="max-w-48 min-w-0 truncate text-left">{slice.label}</span>
              <span className="shrink-0 text-muted tabular-nums in-aria-pressed:text-text">{cores(slice.value)}</span>
            </>
          )
          return (
            <li key={slice.key} className="max-w-full min-w-0">
              {slice.kind === 'run' || slice.kind === 'other' ? (
                <Button
                  variant="ghost"
                  size="sm"
                  aria-pressed={selected?.key === slice.key}
                  onClick={() => toggle(slice)}
                  className="max-w-full min-w-0 justify-start gap-1.5 px-1.5 font-normal text-text"
                >
                  {content}
                </Button>
              ) : (
                <div className="flex h-7 min-w-0 items-center gap-1.5 px-1.5 text-ui-sm">{content}</div>
              )}
            </li>
          )
        })}
      </ul>
      {selected && (
        <Showing
          text={selected.kind === 'other' ? `Showing ${plural(selected.containers.length, 'session')} in ${selected.label}` : `Showing ${selected.label}`}
          onClear={() => setPicked('')}
        />
      )}
      <Rows stats={stats} metric="cpu" rows={shown} result={result} />
      {!selected && containers.length > 0 && <EverythingElse rest={result.rest} stats={stats} />}
    </>
  )
}

/** `result` colours each row as its slice of the CPU bar. */
function Rows({ stats, metric, rows, result }: { stats: SystemStats; metric: Metric; rows: SystemContainer[]; result?: ReturnType<typeof breakdown> }) {
  const names = useNames()
  const ctx = useStateContext()
  const openOf = useOpen()
  if (stats.containersError && stats.containers.length === 0) {
    return <Callout tone="failed" role="alert" className="whitespace-pre-wrap">{stats.containersError}</Callout>
  }
  if (stats.containersAt === 0) return <p className="text-ui text-muted">Measuring sandboxes…</p>
  if (stats.containers.length === 0) return <p className="text-ui text-muted">No sandboxes are running.</p>
  return (
    <div className="flex min-w-0 flex-col gap-2">
      {stats.containersError && <p className="text-ui-sm whitespace-pre-wrap break-words text-state-failed">{stats.containersError}</p>}
      <ul aria-label="Sandboxes by usage" className="-mx-2.5 flex max-h-96 min-w-0 flex-col overflow-y-auto overscroll-contain">
        {rows.map((c) => {
          const key = containerKey(c)
          const slot = result?.slots.get(key)
          const own = slot !== undefined && !result!.folded.has(key)
          const run = c.owner_kind === 'member' ? undefined : names.runs[c.owner_id]
          const present = run ? presentRun(run, ctx) : undefined
          const value = metricValue(c, metric)
          const limit = metricLimit(c, metric)
          const share = limitShare(c, metric)
          const near = nearLimit(share)
          const history = stats.history.get(key)?.[metric] ?? []
          const sub = c.owner_kind === 'member' ? 'Environment sandbox' : names.member(c.member_id)
          const open = openOf(c)
          const throttled = metric === 'cpu' && (c.cpu_throttled_percent ?? 0) > throttledAbove
          const content = (
            <>
              {result && <Swatch fill={own ? slotFill[slot] : 'bg-series-other'} />}
              <span className="flex min-w-0 flex-1 flex-col">
                <span className="truncate text-ui text-text">{names.container(c)}</span>
                <span className="flex min-w-0 items-center gap-1.5 text-ui-sm text-muted">
                  {sub && <span className="truncate">{sub}</span>}
                  {(present || c.status) && (
                    <>
                      {sub && <span aria-hidden className="text-icon-faint">/</span>}
                      {present && <StatusMark tone={stateTone[present.state]} mark={stateMark[present.state]} size={12} />}
                      <span className="truncate">{present ? stateLabel[present.state] : c.status}</span>
                    </>
                  )}
                </span>
              </span>
              <Sparkline points={history} max={limit > 0 ? limit : undefined} className={cn('hidden h-6 w-16 shrink-0 @min-[40rem]/insights:block', own ? slotText[slot] : result ? 'text-series-other' : 'text-series-1')} />
              <span className="flex w-full shrink-0 flex-col items-end gap-1 text-ui-sm @min-[40rem]/insights:w-44">
                <span className="text-text tabular-nums">
                  {metric === 'memory'
                    ? memoryUse(c)
                    : c.cpu_cores === undefined
                      ? 'Measuring…'
                      : [cores(value), stats.host.cpu_cores > 0 && `${percentText((value / stats.host.cpu_cores) * 100)} of host`].filter(Boolean).join(' / ')}
                </span>
                {metric === 'memory' && c.host_memory_bytes !== undefined && (
                  <span className="text-muted tabular-nums">VM holds {formatBytes(c.host_memory_bytes)} on the server</span>
                )}
                {share !== undefined && (
                  <ProgressBar value={share * 100} className="w-full" fillClassName={cn('transition-none', near ? 'bg-state-warning' : 'bg-icon-faint')} />
                )}
                {(near || throttled) && (
                  <span className="flex flex-wrap justify-end gap-1">
                    {near && <Badge tone="warning">Near limit</Badge>}
                    {throttled && <Badge>Throttled {Math.round(c.cpu_throttled_percent!)}%</Badge>}
                  </span>
                )}
              </span>
              {open && <ChevronRight aria-hidden className="absolute top-1/2 right-2.5 size-3.5 -translate-y-1/2 text-icon-faint" />}
            </>
          )
          const rowClass = 'relative flex w-full min-w-0 flex-wrap items-center gap-x-3 gap-y-1 rounded-control py-2 pr-8 pl-2.5 text-left @min-[40rem]/insights:flex-nowrap'
          return (
            <li key={key} className="border-b border-seam last:border-b-0">
              {open ? (
                <Button variant="ghost" onClick={open} className={cn(rowClass, focusRingInset, 'h-auto justify-start font-normal whitespace-normal text-text coarse:h-auto')}>{content}</Button>
              ) : (
                <div className={rowClass}>{content}</div>
              )}
            </li>
          )
        })}
      </ul>
    </div>
  )
}

function EverythingElse({ rest, stats }: { rest: number; stats: SystemStats }) {
  const others = stats.others?.cpu_cores ?? 0
  const host = Math.max(0, rest - others)
  return (
    <dl className="flex min-w-0 flex-col gap-1 border-t border-seam pt-3 text-ui-sm text-muted">
      <div className="flex justify-between gap-2 font-medium text-text">
        <dt className="flex items-center gap-2"><Swatch fill={kindFill.rest} />Everything else</dt>
        <dd className="tabular-nums">{cores(rest)}</dd>
      </div>
      {stats.others && (
        <div className="flex justify-between gap-2 pl-4">
          <dt>Other sandboxes ({stats.others.containers})</dt>
          <dd className="tabular-nums">{cores(others)}</dd>
        </div>
      )}
      <div className="flex justify-between gap-2 pl-4">
        <dt>Cloudfield server, Docker and host processes</dt>
        <dd className="tabular-nums">{cores(host)}</dd>
      </div>
    </dl>
  )
}
