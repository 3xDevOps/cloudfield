import { CircleAlert, Gauge } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { ProgressBar } from '@/components/ui/progress-bar'
import { api } from '@/lib/api'
import { formatBytes } from '@/lib/format'
import type { RunDisk, SystemContainer } from '@/lib/types'
import { cn } from '@/lib/utils'
import { coresText } from '@/routes/insights/system/model'
import { useSystemStats } from '@/routes/insights/system/use-system-stats'
import { trayItem } from '@/routes/run/session-bars'
import { useStore } from '@/store'
import { isTerminal, type RunRecord } from '@/store/runs'

export type MeterTone = 'muted' | 'warning' | 'failed'

export interface Meter {
  label: 'Memory' | 'CPU' | 'Disk'
  used: number
  limit: number
  figures: string
  line: string
  tone: MeterTone
}

export const meterTone = (share: number): MeterTone => (share >= 0.95 ? 'failed' : share >= 0.8 ? 'warning' : 'muted')

/** Each resource the server limits, against its limit; a resource with no limit has no meter. */
export function sessionMeters(box: SystemContainer | undefined, disk: RunDisk | undefined): Meter[] {
  const meter = (label: Meter['label'], used: number, limit: number, figures: string): Meter => ({ label, used, limit, figures, line: `${label} ${figures}`, tone: meterTone(used / limit) })
  const meters: Meter[] = []
  if (box && box.memory_limit_bytes > 0) {
    meters.push(meter('Memory', box.memory_bytes, box.memory_limit_bytes, `${formatBytes(box.memory_bytes)} of ${formatBytes(box.memory_limit_bytes)}`))
  }
  if (box?.cpu_cores !== undefined && box.cpu_limit_cores) {
    meters.push(meter('CPU', box.cpu_cores, box.cpu_limit_cores, `${coresText(box.cpu_cores)} of ${+box.cpu_limit_cores.toFixed(2)} cores`))
  }
  if (disk?.limit_bytes) {
    meters.push(meter('Disk', disk.bytes, disk.limit_bytes, `${formatBytes(disk.bytes, true)} of ${formatBytes(disk.limit_bytes, true)}`))
  }
  return meters
}

const fill: Record<MeterTone, string> = { muted: 'bg-(--text-muted)', warning: 'bg-state-warning', failed: 'bg-state-failed' }
export const toneText: Record<MeterTone, string | undefined> = { muted: undefined, warning: 'text-state-warning', failed: 'text-state-failed' }

/** The session's own sandbox in the page's shared stats reader, read only while it is awake, the session open and `on`. */
export function useSandboxReading(run: RunRecord, on: boolean) {
  const connection = useStore((s) => s.connection)
  const live = run.sandbox?.state === 'awake' && !isTerminal(run.status)
  const { stats, error } = useSystemStats(api, connection, live && on)
  return { box: live ? stats?.containers.find((c) => c.owner_kind === 'run' && c.owner_id === run.id) : undefined, error: error || (stats?.containersHeld ? stats.containersError : '') }
}

/**
 * Memory and CPU are read only while Chat is on screen; disk comes from the session's record whenever Details shows it.
 * The cell is a size container: the meters fold by the width the tray's other items leave.
 */
export function SessionMeters({ run, active, onOpen }: { run: RunRecord; active: boolean; onOpen: () => void }) {
  const { box, error } = useSandboxReading(run, active)
  const state = run.sandbox?.state
  const meters = sessionMeters(box, state === 'awake' || state === 'asleep' ? run.sandbox?.disk : undefined)
  if (meters.length === 0) return null
  const stale = Boolean(box && error)
  const worst = meters.some((m) => m.tone === 'failed') ? 'failed' : meters.some((m) => m.tone === 'warning') ? 'warning' : 'muted'
  // The alert mark and its gap take 26px, so the words and bars fold that much sooner while it shows.
  const [folded, bars, words] = stale
    ? ['@max-[170px]/meters:px-1.5', '@min-[170px]/meters:flex', '@min-[23.25em]/meters:inline']
    : ['@max-[144px]/meters:px-1.5', '@min-[144px]/meters:flex', '@min-[21em]/meters:inline']
  return (
    <div data-slot="resource-meters" className="@container/meters col-start-4 row-start-2 flex h-9 min-w-0 items-center justify-end text-ui-sm">
      <Button
        variant="ghost"
        size="card"
        aria-label={[...meters.map((m) => m.line), ...(stale ? [error] : [])].join(', ')}
        hint={
          <>
            {meters.map((m) => <span key={m.label} className="block tabular-nums">{m.line}</span>)}
            {stale && <span className="block text-state-failed">{error}</span>}
          </>
        }
        className={cn(trayItem, 'hidden gap-3 @min-[28px]/meters:inline-flex', folded)}
        onClick={onOpen}
      >
        {stale
          ? <CircleAlert aria-hidden className="text-state-failed" />
          : <Gauge aria-hidden className={cn('@min-[144px]/meters:hidden', toneText[worst] ?? 'text-icon-faint')} />}
        {meters.map((m) => (
          <span key={m.label} className={cn('hidden items-center gap-1.5', bars, stale && 'opacity-muted')}>
            <span className={cn('hidden', words, toneText[m.tone])}>{m.label}</span>
            <ProgressBar value={m.used} max={m.limit} className="w-8 bg-seam" fillClassName={cn('transition-none', fill[m.tone])} />
          </span>
        ))}
      </Button>
    </div>
  )
}
