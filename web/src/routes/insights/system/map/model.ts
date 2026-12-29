import { formatBytes } from '@/lib/format'
import type { ResourceMapAmount, ResourceMapPart, ResourceMapResult, ResourceMapSession, ResourceMapTotal } from '@/lib/types'

export type MapMetric = 'cpu' | 'memory' | 'disk'

export const mapMetrics: { id: MapMetric; label: string; caption: string }[] = [
  { id: 'cpu', label: 'CPU', caption: 'Every session VM on this server, sized by the cores it used over about the last minute.' },
  {
    id: 'memory',
    label: 'Memory',
    caption: 'Every session VM on this server, sized by the server memory it holds. A session asleep in memory still holds it; one asleep on disk holds none.',
  },
  {
    id: 'disk',
    label: 'Disk',
    caption:
      'Every session VM on this server, sized by its own files and saved memory on disk. The base its checkout disks share is not counted, and nothing outside session VMs is, so this total is not the filesystem figure under Storage.',
  },
]

export interface MapEntry {
  key: string
  session: ResourceMapSession
  amount: ResourceMapAmount
}

export interface MapView {
  total: ResourceMapTotal
  unavailable: number
  free?: number
  /** Percentages use the same denominator as tile areas. */
  box: number
  over: boolean
  drawn: MapEntry[]
  idle: MapEntry[]
  missing: MapEntry[]
}

export function mapView(result: ResourceMapResult, metric: MapMetric): MapView {
  const total = result[metric]
  const entries = result.sessions.map((session, index) => ({ key: session.run_id ?? `${session.kind}-${result.at_ms}-${index}`, session, amount: session[metric] }))
  const known = entries.filter((e) => e.amount.value !== undefined)
  const over = total.limit !== undefined && total.used > total.limit
  // Other session VMs can include several missing readings in one entry.
  const unavailable = total.unavailable ?? 0
  const free = total.limit !== undefined && !over && !unavailable ? total.free : undefined
  return {
    total,
    unavailable,
    free,
    box: free === undefined ? total.used : total.limit!,
    over,
    drawn: known.filter((e) => e.amount.value! > 0).sort((a, b) => b.amount.value! - a.amount.value!),
    idle: known.filter((e) => e.amount.value === 0),
    missing: entries.filter((e) => e.amount.value === undefined),
  }
}

/** A session's parts in one resource, empty unless every part has a reading: a part with none leaves the session whole. */
export function mapParts(session: ResourceMapSession, metric: MapMetric): { part: ResourceMapPart; value: number }[] {
  const parts = session.kind === 'session' ? session.parts ?? [] : []
  if (parts.some((p) => p[metric].value === undefined)) return []
  return parts.map((part) => ({ part, value: part[metric].value! }))
}

/** One decimal of a GB, so every figure on the map reads to the same precision. Zero stays a plain zero. */
function bytesText(value: number): string {
  if (value === 0) return '0 GB'
  return value < 0.05 * 1024 ** 3 ? formatBytes(value) : formatBytes(value, true)
}

export function amountText(metric: MapMetric, value: number): string {
  if (metric !== 'cpu') return bytesText(value)
  return value === 0 ? '0 cores' : `${value.toFixed(2)} cores`
}

export function shareText(value: number, box: number): string {
  if (box <= 0) return ''
  return value === 0 ? '0%' : `${((value / box) * 100).toFixed(1)}%`
}

const reasons: Record<NonNullable<ResourceMapAmount['unavailable']>, string> = {
  not_measured: 'Not measured yet',
  no_reading: 'This server does not measure it',
  read_failed: 'The last reading failed',
}

export function reasonText(amount: ResourceMapAmount): string {
  return reasons[amount.unavailable ?? 'not_measured']
}

export function stateText(session: ResourceMapSession): string {
  const state = session.state === 'paused' ? 'Asleep in memory' : session.state === 'stopped' ? 'Asleep on disk' : ''
  return [state, session.frozen ? 'Frozen' : '', session.held ? 'Held back' : ''].filter(Boolean).join(' · ')
}

export function partName(part: ResourceMapPart): string {
  if (part.kind === 'parent') return 'Agent'
  if (part.kind === 'shared') return 'Shared in the VM'
  return part.run_id ? part.title || 'Untitled subsession' : 'A subsession you cannot open'
}

function limitText(metric: MapMetric, limit: number): string {
  if (metric !== 'cpu') return bytesText(limit)
  return `${Number.isInteger(limit) ? limit : limit.toFixed(2)} cores`
}

export function freeText(view: MapView, metric: MapMetric): { amount: string; share: string } | undefined {
  if (view.free === undefined) return undefined
  return { amount: amountText(metric, view.free), share: shareText(view.free, view.box) }
}

/** The totals in words. Where a session VM has no reading the sum is a floor, and says so. */
export function summaryText(view: MapView, metric: MapMetric): string {
  const { total, unavailable, free } = view
  if (unavailable && !view.drawn.length && !view.idle.length) return 'No readings available.'
  const verb = metric === 'memory' ? 'held' : 'used'
  const used = `${unavailable ? 'At least ' : ''}${amountText(metric, total.used)}`
  if (total.limit === undefined) return `${used} ${verb}. This team has no ${metric === 'cpu' ? 'CPU' : metric} limit, so the map shows use alone.`
  if (view.over) return `${used} ${verb}, over the limit of ${limitText(metric, total.limit)}.`
  const summary = `${metric === 'cpu' ? used.replace(' cores', '') : used} of ${limitText(metric, total.limit)} ${verb}`
  return free === undefined ? `${summary}. Shares show measured use only.` : `${summary} · ${amountText(metric, free)} free`
}

export function missingText(count: number): string {
  return count === 1 ? '1 session VM has no reading and is left out of the total.' : `${count} session VMs have no reading and are left out of the total.`
}
