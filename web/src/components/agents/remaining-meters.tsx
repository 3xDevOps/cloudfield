import { ProgressBar } from '@/components/ui/progress-bar'
import type { UsageWindow } from '@/lib/types'
import { cn } from '@/lib/utils'

function resetIn(at: string, now: number): string {
  const minutes = Math.ceil((Date.parse(at) - now) / 60_000)
  if (minutes < 60) return `${minutes}m`
  const hours = Math.floor(minutes / 60)
  if (hours >= 24) return `${Math.floor(hours / 24)}d${hours % 24 ? ` ${hours % 24}h` : ''}`
  return `${hours}h${minutes % 60 ? ` ${minutes % 60}m` : ''}`
}

export function RemainingMeters({ label, windows, now, compact }: { label: string; windows: UsageWindow[]; now: number; compact?: boolean }) {
  return (
    <ul className="@container grid min-w-0 grid-cols-[repeat(auto-fit,minmax(clamp(40%,8.5rem,100%),1fr))] gap-x-5 gap-y-3 text-ui-sm tabular-nums text-muted sm:gap-x-7">
      {windows.map((window) => {
        const left = 100 - window.used_percent
        const rounded = Number(left.toFixed(2))
        const percent = rounded === 0 && left > 0 ? '<0.01' : rounded === 100 && left < 100 ? '>99.99' : rounded
        const low = left < 10
        return (
          <li key={window.id} className="row-span-2 grid min-w-0 grid-rows-subgrid gap-1.5 last:odd:col-span-full">
            <div aria-hidden className={cn('flex items-baseline justify-between gap-1.5', !compact && '@min-[25rem]:text-ui')}>
              <span className="min-w-0 wrap-anywhere">{window.label}</span>
              <span className="whitespace-nowrap">
                <span className={cn(
                  'text-(length:--title-size) font-semibold',
                  !compact && '@min-[25rem]:text-stat @min-[25rem]:font-medium',
                  low ? 'text-state-needs-you' : 'text-text',
                )}>{percent}%</span> left
              </span>
            </div>
            <div className="flex flex-col gap-1.5">
              <ProgressBar
                role="meter"
                aria-label={`${label} ${window.label} left`}
                aria-valuetext={`${percent}% left`}
                value={left}
                className="h-[7px] rounded-xs bg-seam [--segment:5%] sm:h-[9px] sm:[--segment:4%] [mask-image:repeating-linear-gradient(90deg,black_0_calc(var(--segment)-2px),transparent_calc(var(--segment)-2px)_var(--segment))]"
                fillClassName={cn('rounded-none', low && 'bg-state-needs-you')}
              />
              {window.resets_at && <span>resets in {resetIn(window.resets_at, now)}</span>}
            </div>
          </li>
        )
      })}
    </ul>
  )
}
