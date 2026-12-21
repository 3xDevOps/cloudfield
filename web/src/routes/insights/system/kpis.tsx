import { ProgressBar } from '@/components/ui/progress-bar'
import { StatTile, StatUnit } from '@/components/ui/stat-tile'
import { formatBytes } from '@/lib/format'
import type { DiskUsage, SystemContainer } from '@/lib/types'
import { cn } from '@/lib/utils'
import { busyPercent, percentText, rateText, uptimeText, type Point } from '@/routes/insights/system/model'
import { Sparkline } from '@/routes/insights/system/sparkline'
import type { SystemStats } from '@/routes/insights/system/use-system-stats'

const high = (percent: number | undefined) => percent !== undefined && percent >= 80
/** A reading the host could not give, such as memory of a zero total, shows as none. */
const finite = (value: number | undefined) => (value !== undefined && Number.isFinite(value) ? value : undefined)

function Spark({ points, max, warning = false }: { points: Point[]; max?: number; warning?: boolean }) {
  return <Sparkline points={points} max={max} className={cn('h-6 w-full', warning ? 'text-state-warning' : 'text-accent')} />
}

export function Kpis({ stats, samples, disk }: { stats: SystemStats; samples: SystemStats['samples']; disk: DiskUsage | undefined }) {
  const { host } = stats
  const last = stats.samples.at(-1)
  const series = (pick: (s: SystemStats['samples'][number]) => number): Point[] => samples.map((s) => ({ t: s.t_ms, v: pick(s) }))
  const pressure = last?.pressure_cpu !== undefined && last.pressure_memory !== undefined && last.pressure_io !== undefined ? last : undefined
  const count = (kind: SystemContainer['owner_kind']) => stats.containers.filter((c) => c.owner_kind === kind).length
  const runs = count('run')
  const browsers = count('browser')
  const environments = count('member')
  const diskTotal = disk?.total_bytes ?? 0
  const diskUsed = disk && diskTotal > 0 ? (disk.used_bytes / diskTotal) * 100 : undefined
  const cpu = finite(last && busyPercent(last))
  const memory = finite(last && (last.memory_used_bytes / host.memory_total_bytes) * 100)
  return (
    <div className="grid grid-cols-1 gap-4 @min-[30rem]/insights:grid-cols-2 @min-[48rem]/insights:grid-cols-3">
      <StatTile role="group" label="CPU" value={cpu === undefined ? '-' : percentText(cpu)} warning={high(cpu)} spark={<Spark points={series(busyPercent)} max={100} warning={high(cpu)} />}>
        {last && `${host.cpu_cores} cores / load ${last.load1.toFixed(2)}`}
      </StatTile>
      <StatTile
        role="group"
        label="Memory"
        value={memory === undefined ? '-' : percentText(memory)}
        warning={high(memory)}
        spark={<Spark points={series((s) => s.memory_used_bytes)} max={host.memory_total_bytes} warning={high(memory)} />}
      >
        {last && <span className="truncate">{formatBytes(last.memory_used_bytes)} of {formatBytes(host.memory_total_bytes)} / swap {formatBytes(last.swap_used_bytes)} of {formatBytes(host.swap_total_bytes)}</span>}
      </StatTile>
      <StatTile
        role="group"
        label="Disk"
        value={diskUsed === undefined ? '-' : percentText(diskUsed)}
        warning={high(diskUsed)}
        spark={disk && diskTotal > 0
          ? <ProgressBar role="meter" aria-label="Data filesystem used" value={disk.used_bytes} max={diskTotal} className="h-1.5" fillClassName={high(diskUsed) ? 'bg-state-warning' : undefined} />
          : undefined}
      >
        {disk && diskTotal > 0 ? `${formatBytes(disk.used_bytes)} of ${formatBytes(diskTotal)} / data filesystem` : 'Data filesystem usage unavailable'}
      </StatTile>
      <StatTile
        role="group"
        label="Network"
        value={last ? <>↓ {rateText(last.net_rx_bps)}<StatUnit>↑ {rateText(last.net_tx_bps)}</StatUnit></> : '-'}
        spark={<Spark points={series((s) => s.net_rx_bps + s.net_tx_bps)} />}
      >
        Physical interfaces
      </StatTile>
      <StatTile role="group" label="Sandboxes" value={stats.containersAt === 0 ? '-' : `${stats.containers.length} running`} className={cn(!pressure && '@min-[48rem]/insights:col-span-2')}>
        {stats.containersAt === 0
          ? 'Measuring sandboxes…'
          : [
              `${runs} ${runs === 1 ? 'session' : 'sessions'}`,
              browsers > 0 && `${browsers} ${browsers === 1 ? 'browser' : 'browsers'}`,
              `${environments} ${environments === 1 ? 'environment' : 'environments'}`,
              `up ${uptimeText(host.uptime_seconds)}`,
            ].filter(Boolean).join(' / ')}
      </StatTile>
      {pressure && (
        <StatTile
          role="group"
          label="Pressure"
          value={percentText(Math.max(pressure.pressure_cpu!, pressure.pressure_memory!, pressure.pressure_io!))}
          spark={<Spark points={series((s) => Math.max(s.pressure_cpu ?? 0, s.pressure_memory ?? 0, s.pressure_io ?? 0))} max={100} />}
        >
          <span className="truncate">CPU {percentText(pressure.pressure_cpu!)}, memory {percentText(pressure.pressure_memory!)}, I/O {percentText(pressure.pressure_io!)}</span>
          <span className="truncate">Share of the last 10 s some task waited</span>
        </StatTile>
      )}
    </div>
  )
}
