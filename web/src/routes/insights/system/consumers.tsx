import { useRef, useState } from 'react'
import { ChevronRight } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { ProgressBar } from '@/components/ui/progress-bar'
import { StatusMark } from '@/components/ui/status-dot'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { formatBytes } from '@/lib/format'
import { presentRun, stateLabel, stateMark, stateTone } from '@/lib/status'
import type { SystemContainer } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { Swatch } from '@/routes/insights/activity-chart'
import { Panel } from '@/routes/insights/sections'
import {
  breakdown,
  capacityOf,
  containerKey,
  coresText,
  limitShare,
  metricLimit,
  metricValue,
  nearLimit,
  othersValue,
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

function amount(metric: Metric, value: number): string {
  return metric === 'cpu' ? `${coresText(value)} cores` : formatBytes(value)
}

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
  const [picked, setPicked] = useState('')
  const names = useNames()
  const slotsRef = useRef<Slots>(new Map())
  const last = stats.samples.at(-1)
  const capacity = capacityOf(stats.host, last, metric)
  const { containers } = stats
  // The slot map lives in a ref so a run keeps its colour across polls and metric switches.
  const result = breakdown(containers, capacity, othersValue(stats.others, metric), metric, slotsRef.current, names.container)
  slotsRef.current = result.slots
  const selected = result.slices.find((s) => s.key === picked && (s.kind === 'run' || s.kind === 'other'))
  const toggle = (slice: Slice) => setPicked(selected?.key === slice.key ? '' : slice.key)
  const rows = ranked(containers, metric)
  const shown = selected ? rows.filter((c) => selected.containers.some((s) => containerKey(s) === containerKey(c))) : rows
  const used = capacity.capacity > 0 ? (capacity.used / capacity.capacity) * 100 : 0
  const total = result.slices.reduce((sum, s) => sum + s.value, 0) || 1

  return (
    <Panel title="Resources by session" note="Right now" aside={<MetricToggle metric={metric} onChange={setMetric} />}>
      <p className="flex flex-wrap items-baseline gap-x-2">
        <span className="text-stat tabular-nums">{percentText(used)}</span>
        <span className="text-ui text-muted">used</span>
        <span className="text-ui-sm text-muted tabular-nums">
          {metric === 'cpu' ? `${coresText(capacity.used)} of ${stats.host.cpu_cores} cores` : `${formatBytes(capacity.used)} of ${formatBytes(capacity.capacity)}`}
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
              <span className="shrink-0 text-muted tabular-nums">{amount(metric, slice.value)}</span>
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
                  className={cn('max-w-full min-w-0 justify-start gap-1.5 px-1.5 font-normal text-text', selected?.key === slice.key && 'bg-selection')}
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
        <p className="flex flex-wrap items-center gap-x-2 text-ui-sm text-muted">
          <span>{selected.kind === 'other' ? `Showing ${selected.containers.length} ${selected.containers.length === 1 ? 'session' : 'sessions'} in ${selected.label}` : `Showing ${selected.label}`}</span>
          <Button variant="quiet" size="sm" onClick={() => setPicked('')}>Show all</Button>
        </p>
      )}
      <Rows stats={stats} metric={metric} rows={shown} result={result} capacity={capacity.capacity} />
      {!selected && containers.length > 0 && <EverythingElse rest={result.rest} stats={stats} metric={metric} />}
      {metric === 'memory' && shown.some((c) => c.host_memory_bytes !== undefined) && (
        <p className="max-w-145 text-ui-sm text-muted">
          For a sandbox in a VM, "of host" is everything its VM holds of the host's memory, its own kernel and file cache included. The limit line and its bar are what runs inside the VM, and the limit caps only that.
        </p>
      )}
    </Panel>
  )
}

function Rows({ stats, metric, rows, result, capacity }: { stats: SystemStats; metric: Metric; rows: SystemContainer[]; result: ReturnType<typeof breakdown>; capacity: number }) {
  const names = useNames()
  const ctx = useStateContext()
  const navigate = useStore((s) => s.navigate)
  const selfID = useStore((s) => s.info?.member?.id)
  if (stats.containersError && stats.containers.length === 0) {
    return <Callout tone="failed" role="alert" className="whitespace-pre-wrap">{stats.containersError}</Callout>
  }
  if (stats.containersAt === 0) return <p className="text-ui text-muted">Measuring sandboxes…</p>
  if (stats.containers.length === 0) return <p className="text-ui text-muted">No sandboxes are running.</p>
  return (
    <div className="flex min-w-0 flex-col gap-2">
      {stats.containersError && <p className="text-ui-sm whitespace-pre-wrap break-words text-state-failed">{stats.containersError}</p>}
      <ul aria-label="Sandboxes by usage" className="-mx-2.5 flex min-w-0 flex-col">
        {rows.map((c) => {
          const key = containerKey(c)
          const slot = result.slots.get(key)
          const own = slot !== undefined && !result.folded.has(key)
          const run = c.owner_kind === 'member' ? undefined : names.runs[c.owner_id]
          const present = run ? presentRun(run, ctx) : undefined
          const value = metricValue(c, metric)
          const limit = metricLimit(c, metric)
          const share = limitShare(c, metric)
          const near = nearLimit(share)
          const inVM = metric === 'memory' && c.host_memory_bytes !== undefined
          const history = stats.history.get(key)?.[metric] ?? []
          const hostShare = capacity > 0 ? percentText((value / capacity) * 100) : ''
          const sub = c.owner_kind === 'member' ? 'Environment sandbox' : names.member(c.member_id)
          // The Environment page opens only the viewer's own environment.
          const open = c.owner_kind !== 'member' ? () => navigate('run', { runId: c.owner_id }) : c.owner_id === selfID ? () => navigate('environment') : undefined
          const throttled = metric === 'cpu' && (c.cpu_throttled_percent ?? 0) > throttledAbove
          const content = (
            <>
              <Swatch fill={own ? slotFill[slot] : 'bg-series-other'} />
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
              <Sparkline points={history} max={limit > 0 && !inVM ? limit : undefined} className={cn('hidden h-6 w-16 shrink-0 @min-[40rem]/insights:block', own ? slotText[slot] : 'text-series-other')} />
              <span className="flex w-full shrink-0 flex-col items-end gap-1 text-ui-sm @min-[40rem]/insights:w-44">
                <span className="text-text tabular-nums">
                  {metric === 'cpu' && c.cpu_cores === undefined
                    ? 'Measuring…'
                    : metric === 'cpu'
                      ? `${coresText(value)} cores / ${hostShare} of host`
                      : limit > 0 && !inVM
                        ? `${formatBytes(value)} of ${formatBytes(limit)} limit`
                        : `${formatBytes(value)} / ${hostShare} of host`}
                </span>
                {inVM && limit > 0 && (
                  <span className={cn('tabular-nums', near ? 'text-state-warning' : 'text-muted')}>{formatBytes(c.memory_bytes)} of {formatBytes(limit)} limit</span>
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

function EverythingElse({ rest, stats, metric }: { rest: number; stats: SystemStats; metric: Metric }) {
  const others = othersValue(stats.others, metric)
  const host = Math.max(0, rest - others)
  return (
    <dl className="flex min-w-0 flex-col gap-1 border-t border-seam pt-3 text-ui-sm text-muted">
      <div className="flex justify-between gap-2 font-medium text-text">
        <dt className="flex items-center gap-2"><Swatch fill={kindFill.rest} />Everything else</dt>
        <dd className="tabular-nums">{amount(metric, rest)}</dd>
      </div>
      {stats.others && (
        <div className="flex justify-between gap-2 pl-4">
          <dt>Other sandboxes ({stats.others.containers})</dt>
          <dd className="tabular-nums">{amount(metric, others)}</dd>
        </div>
      )}
      <div className="flex justify-between gap-2 pl-4">
        <dt>Cloudfield server, Docker and host processes</dt>
        <dd className="tabular-nums">{amount(metric, host)}</dd>
      </div>
    </dl>
  )
}
