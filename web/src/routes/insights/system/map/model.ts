import { formatBytes } from '@/lib/format'
import type { ResourceMapAmount, ResourceMapPart, ResourceMapResult, ResourceMapSession, ResourceMapTotal } from '@/lib/types'
import { coresText, percentText } from '@/routes/insights/system/model'

export type MapMetric = 'cpu' | 'memory' | 'disk'

export const mapMetrics: { id: MapMetric; label: string; caption: string }[] = [
  { id: 'cpu', label: 'CPU', caption: 'Cores each session VM used over about the last minute.' },
  { id: 'memory', label: 'Memory', caption: "What each session VM holds of the server's memory. A session asleep in memory still holds it; one asleep on disk holds none." },
  { id: 'disk', label: 'Disk', caption: "Each sandbox's own files, without the base its checkouts share." },
]

export interface MapEntry {
  key: string
  session: ResourceMapSession
  amount: ResourceMapAmount
}

/**
 * One resource of the map. `drawn` are the entries with an amount above zero, largest first, `idle` those at zero and
 * `missing` those with no reading. `box` is what the whole map stands for: the limit, or the use when there is no limit
 * or the use is over it.
 */
export interface MapView {
  total: ResourceMapTotal
  box: number
  over: boolean
  drawn: MapEntry[]
  idle: MapEntry[]
  missing: MapEntry[]
}

export function mapView(result: ResourceMapResult, metric: MapMetric): MapView {
  const total = result[metric]
  const entries = result.sessions.map((session, index) => ({ key: session.run_id ?? `${session.kind}-${index}`, session, amount: session[metric] }))
  const known = entries.filter((e) => e.amount.value !== undefined)
  const over = total.limit !== undefined && total.used > total.limit
  return {
    total,
    box: total.limit !== undefined && !over ? total.limit : total.used,
    over,
    drawn: known.filter((e) => e.amount.value! > 0).sort((a, b) => b.amount.value! - a.amount.value!),
    idle: known.filter((e) => e.amount.value === 0),
    missing: entries.filter((e) => e.amount.value === undefined),
  }
}

/** A session's parts in one resource, empty unless every part has a reading: a part with none leaves the session whole. */
export function mapParts(session: ResourceMapSession, metric: MapMetric): { part: ResourceMapPart; value: number }[] {
  const parts = session.parts ?? []
  if (parts.some((p) => p[metric].value === undefined)) return []
  return parts.map((part) => ({ part, value: part[metric].value! }))
}

export function amountText(metric: MapMetric, value: number): string {
  return metric === 'cpu' ? `${coresText(value)} cores` : formatBytes(value)
}

export function shareText(value: number, box: number): string {
  return box > 0 ? percentText((value / box) * 100) : ''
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
  return part.title || (part.run_id ? 'Untitled subsession' : 'A subsession you cannot open')
}

function limitText(metric: MapMetric, limit: number): string {
  if (metric !== 'cpu') return formatBytes(limit)
  return `${Number.isInteger(limit) ? limit : coresText(limit)} cores`
}

export function summaryText(view: MapView, metric: MapMetric): string {
  const { total } = view
  const verb = metric === 'cpu' ? 'used' : metric === 'memory' ? 'held' : 'taken'
  if (total.limit === undefined) return `${amountText(metric, total.used)} ${verb}. This team has no ${metric === 'cpu' ? 'CPU' : metric} limit, so the map shows use alone.`
  if (view.over) return `${amountText(metric, total.used)} ${verb}, over the limit of ${limitText(metric, total.limit)}.`
  const used = metric === 'cpu' ? coresText(total.used) : formatBytes(total.used)
  return `${used} of ${limitText(metric, total.limit)} ${verb} · ${amountText(metric, total.free ?? 0)} free`
}

export function missingText(count: number): string {
  return count === 1 ? '1 session VM has no reading and is left out of the total.' : `${count} session VMs have no reading and are left out of the total.`
}
