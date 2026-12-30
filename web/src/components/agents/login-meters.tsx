import { TriangleAlert } from '@/components/icons'
import { ProgressBar } from '@/components/ui/progress-bar'
import type { UsageWindow } from '@/lib/types'
import { cn } from '@/lib/utils'
import type { LoginLimit } from '@/routes/settings/usage'

const warnFrom = 80

function resetIn(at: string, now: number): string {
  const minutes = Math.ceil((Date.parse(at) - now) / 60_000)
  if (minutes < 60) return `${minutes}m`
  const hours = Math.floor(minutes / 60)
  if (hours >= 24) return `${Math.floor(hours / 24)}d${hours % 24 ? ` ${hours % 24}h` : ''}`
  return `${hours}h${minutes % 60 ? ` ${minutes % 60}m` : ''}`
}

export function LimitLine({ name, limit, paused }: { name?: string; limit: LoginLimit; paused?: boolean }) {
  return (
    <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-ui-sm wrap-anywhere text-text">
      <span className="flex items-center gap-1.5">
        <TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" />
        {name ? `${name}: ${limit.words}` : limit.words}
      </span>
      {paused && <span className="font-medium text-state-warning">Automatic starts paused</span>}
    </span>
  )
}

/** One meter per usage window of a login, reading the share used; `compact` sets two to a row in a narrow panel. */
export function LoginMeters({ label, windows, now, compact }: { label: string; windows: UsageWindow[]; now: number; compact?: boolean }) {
  return (
    <ul className={cn('grid min-w-0 gap-x-5 gap-y-3 text-ui-sm tabular-nums', compact ? 'grid-cols-2' : 'grid-cols-[repeat(auto-fill,minmax(10rem,1fr))]')}>
      {windows.map((window) => {
        const used = window.used_percent
        const rounded = Number(used.toFixed(2))
        const percent = rounded === 0 && used > 0 ? '<0.01' : rounded === 100 && used < 100 ? '>99.99' : rounded
        const warn = used >= warnFrom
        return (
          <li key={window.id} className="flex min-w-0 flex-col gap-1.5">
            <div aria-hidden className="flex items-baseline justify-between gap-2">
              <span className="min-w-0 truncate text-muted">{window.label}</span>
              <span className="whitespace-nowrap text-muted">
                <span className={cn('font-medium', warn ? 'text-state-warning' : 'text-text')}>{percent}%</span> used
              </span>
            </div>
            <ProgressBar
              role="meter"
              aria-label={`${label} ${window.label} used`}
              aria-valuetext={`${percent}% used`}
              value={used}
              className={warn ? 'bg-state-warning/(--tone-ring)' : 'bg-accent/(--tone-ring)'}
              fillClassName={warn ? 'bg-state-warning' : undefined}
            />
            {window.resets_at && <span className="text-muted">resets in {resetIn(window.resets_at, now)}</span>}
          </li>
        )
      })}
    </ul>
  )
}
