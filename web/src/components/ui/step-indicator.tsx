import { StatusMark } from '@/components/ui/status-dot'
import { cn, focusRingInset } from '@/lib/utils'

/**
 * A step bar: the steps before `current` are done, the current one holds the Working mark still, or is crossed out
 * with `failed`; any other step shows its number, as does a done step in `skipped`, which reads skipped wherever it
 * sits. With `onJump`, every step up to `reached` other than the current one is a button that goes to it. `results`
 * puts a line under each label.
 */
export function StepIndicator({
  steps,
  current,
  failed = false,
  results,
  reached,
  skipped,
  onJump,
  className,
}: {
  steps: string[]
  current: number
  failed?: boolean
  results?: string[]
  reached?: number
  skipped?: number[]
  onJump?: (step: number) => void
  className?: string
}) {
  return (
    <ol aria-label="Steps" className={cn('flex min-w-0 gap-2', results ? 'items-start' : 'items-center', className)}>
      {steps.map((step, index) => {
        const now = index === current
        const passed = !now && (index < current || (reached !== undefined && index <= reached))
        const skip = !now && !!skipped?.includes(index)
        const done = index < current && !skip
        const cross = now && failed
        const result = results?.[index]
        const body = (
          <>
            <span className="flex min-w-0 items-center gap-2">
              {done ? <StatusMark tone="done" mark="check" />
                : cross ? <StatusMark tone="failed" />
                : now ? <StatusMark tone="working" still />
                : <span aria-hidden className="grid size-3.5 shrink-0 place-items-center text-ui-xs text-muted tabular-nums">{index + 1}</span>}
              <span className={cn('truncate text-ui', now ? 'font-medium text-text' : 'text-muted', cross && 'text-state-failed')}>
                {step}
                {done && <span className="sr-only">, done</span>}
                {skip && <span className="sr-only">, skipped</span>}
                {cross && <span className="sr-only">, failed</span>}
              </span>
            </span>
            {result && <span className="block truncate pl-5.5 text-ui-sm text-muted">{result}</span>}
          </>
        )
        return (
          <li key={step} aria-current={now ? 'step' : undefined} className={cn('flex min-w-0 gap-2', results ? 'items-start' : 'items-center')}>
            {index > 0 && <span aria-hidden className={cn('h-px w-6 shrink bg-seam', results && 'mt-3.5')} />}
            {onJump && passed ? (
              <button
                type="button"
                aria-label={`${index + 1}. ${step}, ${skip ? 'skipped' : 'visited'} - go to this step`}
                onClick={() => onJump(index)}
                className={cn(focusRingInset, '-mx-1.5 -my-1 min-w-0 rounded-control px-1.5 py-1 text-left transition-colors hover:bg-hover motion-reduce:transition-none coarse:min-h-11')}
              >
                {body}
              </button>
            ) : (
              <span className="block min-w-0">{body}</span>
            )}
          </li>
        )
      })}
    </ol>
  )
}
