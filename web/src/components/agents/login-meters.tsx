import { TriangleAlert } from '@/components/icons'
import { ProgressBar } from '@/components/ui/progress-bar'
import type { UsageWindow } from '@/lib/types'
import { cn } from '@/lib/utils'
import { type LoginLimit, startWindows } from '@/routes/settings/usage'

const warnFrom = 80

function resetIn(at: string, now: number): string {
  const minutes = Math.ceil((Date.parse(at) - now) / 60_000)
  if (minutes < 60) return `${minutes}m`
  const hours = Math.floor(minutes / 60)
  if (hours >= 24) return `${Math.floor(hours / 24)}d${hours % 24 ? ` ${hours % 24}h` : ''}`
  return `${hours}h${minutes % 60 ? ` ${minutes % 60}m` : ''}`
}

/** A login's run-out, a warning unless it is only at the limit its owner set. */
export function LimitLine({ name, limit }: { name?: string; limit: LoginLimit }) {
  const own = limit.own !== undefined
  return (
    <span className={cn('flex items-center gap-1.5 text-ui-sm wrap-anywhere', own ? 'text-muted' : 'text-text')}>
      {!own && <TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" />}
      {name ? `${name}: ${limit.words}` : limit.words}
    </span>
  )
}

/**
 * One meter per usage window of a login, reading the share used; `compact` sets two to a row in a narrow panel. `limit` is the
 * login's usage_limit, marked below 100 on the windows it counts.
 */
export function LoginMeters({ label, windows, now, compact, limit = 100 }: { label: string; windows: UsageWindow[]; now: number; compact?: boolean; limit?: number }) {
  return (
    <ul className={cn('grid min-w-0 gap-x-5 gap-y-3 text-ui-sm tabular-nums', compact ? 'grid-cols-2' : 'grid-cols-[repeat(auto-fill,minmax(10rem,1fr))]')}>
      {windows.map((window) => {
        const used = window.used_percent
        const rounded = Number(used.toFixed(2))
        const percent = rounded === 0 && used > 0 ? '<0.01' : rounded === 100 && used < 100 ? '>99.99' : rounded
        const warn = used >= warnFrom
        const marked = limit < 100 && startWindows.includes(window.id)
        const bar = (
          <ProgressBar
            role="meter"
            aria-label={`${label} ${window.label} used`}
            aria-valuetext={`${percent}% used${marked ? `; use only up to ${limit}%` : ''}`}
            value={used}
            className={warn ? 'bg-state-warning/(--tone-ring)' : 'bg-accent/(--tone-ring)'}
            fillClassName={warn ? 'bg-state-warning' : undefined}
          />
        )
        return (
          <li key={window.id} className="flex min-w-0 flex-col gap-1.5">
            <div aria-hidden className="flex items-baseline justify-between gap-2">
              <span className="min-w-0 truncate text-muted">{window.label}</span>
              <span className="whitespace-nowrap text-muted">
                <span className={cn('font-medium', warn ? 'text-state-warning' : 'text-text')}>{percent}%</span> used
              </span>
            </div>
            {marked ? (
              <div className="relative">
                {bar}
                <span aria-hidden data-slot="limit-line" className="absolute -top-0.5 h-2 w-0.5 -translate-x-1/2 rounded-full bg-text ring-1 ring-canvas" style={{ left: `${limit}%` }} />
              </div>
            ) : bar}
            {window.resets_at && <span className="text-muted">resets in {resetIn(window.resets_at, now)}</span>}
          </li>
        )
      })}
    </ul>
  )
}
