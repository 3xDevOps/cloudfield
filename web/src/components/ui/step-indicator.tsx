import { StatusMark } from '@/components/ui/status-dot'
import { cn } from '@/lib/utils'

/**
 * A step bar: the steps before `current` are done, the current one turns, or is crossed out with `failed`; a step not
 * reached shows its number.
 */
export function StepIndicator({ steps, current, failed = false, className }: { steps: string[]; current: number; failed?: boolean; className?: string }) {
  return (
    <ol aria-label="Steps" className={cn('flex min-w-0 items-center gap-2', className)}>
      {steps.map((step, index) => {
        const done = index < current
        const now = index === current
        const cross = now && failed
        return (
          <li key={step} aria-current={now ? 'step' : undefined} className="flex min-w-0 items-center gap-2">
            {index > 0 && <span aria-hidden className="h-px w-6 shrink bg-seam" />}
            {done ? <StatusMark tone="done" mark="check" />
              : cross ? <StatusMark tone="failed" />
              : now ? <StatusMark tone="working" />
              : <span aria-hidden className="grid size-3.5 shrink-0 place-items-center text-ui-xs text-muted tabular-nums">{index + 1}</span>}
            <span className={cn('truncate text-ui', now ? 'font-medium text-text' : 'text-muted', cross && 'text-state-failed')}>
              {step}
              {done && <span className="sr-only">, done</span>}
              {cross && <span className="sr-only">, failed</span>}
            </span>
          </li>
        )
      })}
    </ol>
  )
}
