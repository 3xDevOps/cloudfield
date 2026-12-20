import { ProgressBar } from '@/components/ui/progress-bar'

/** GiB, as `cloudfield-server status` prints it. */
export const gib = (bytes: number) => `${(bytes / 2 ** 30).toFixed(1)}\u00a0GiB`

/**
 * Free space on a track of the total, marked at a line: what the machine keeps free, plus what is booked by its
 * writes under way and what a launch needs when `need` is given.
 */
export function Room({ label, free, total, keep, booked = 0, need }: { label: string; free: number; total: number; keep: number; booked?: number; need?: number }) {
  const line = keep + booked + (need ?? 0)
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="relative">
        <ProgressBar
          role="meter"
          aria-label={label}
          aria-valuetext={`${gib(free)} free of ${gib(total)}; ${need === undefined ? 'kept free' : 'the launch line is'} ${gib(line)}`}
          value={free}
          max={total}
          className="h-2"
          fillClassName={free >= line ? 'bg-state-done' : 'bg-state-failed'}
        />
        <span aria-hidden className="absolute -top-1 h-4 w-0.5 -translate-x-1/2 rounded-full bg-text ring-1 ring-canvas" style={{ left: `${Math.min(100, (line / Math.max(total, 1)) * 100)}%` }} />
      </div>
      <p className="flex items-start gap-1 text-ui-xs text-muted tabular-nums">
        <span aria-hidden className="mt-0.5 h-3 w-0.5 shrink-0 rounded-full bg-text" />
        {need === undefined ? `Kept free ${gib(keep)}` : `Launch line ${gib(line)}: ${gib(keep)} kept free${booked > 0 ? `, ${gib(booked)} booked by writes under way,` : ''} plus at least ${gib(need)} for the launch`}
      </p>
    </div>
  )
}
