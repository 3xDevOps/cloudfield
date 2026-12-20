import { Check, X } from '@/components/icons'
import { cn } from '@/lib/utils'

/**
 * Where a flow of a few named steps is: the steps before `current` are done, the current one is ringed in the accent, or
 * crossed out with `failed`.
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
            <span
              aria-hidden
              className={cn(
                'grid size-5 shrink-0 place-items-center rounded-full border text-ui-xs tabular-nums',
                done && 'border-transparent bg-chrome text-state-done',
                now && !cross && 'border-accent text-accent',
                cross && 'border-state-failed text-state-failed',
                !done && !now && 'border-seam text-muted',
              )}
            >
              {done ? <Check className="size-3" /> : cross ? <X className="size-3" /> : index + 1}
            </span>
            <span className={cn('truncate text-ui', now ? 'text-text' : 'text-muted')}>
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
