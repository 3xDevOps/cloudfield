import { TriangleAlert } from '@/components/icons'
import { cn } from '@/lib/utils'

/** The run's warning, on a line of its own beside wherever its reason shows. */
export function ReasonWarning({ warning, className, textClassName }: { warning?: string; className?: string; textClassName?: string }) {
  if (!warning) return null
  return (
    <p className={cn('flex gap-1.5 text-ui-sm text-text', className)}>
      <TriangleAlert aria-hidden className="mt-0.5 size-3.5 shrink-0 text-state-warning" />
      <span className={cn('min-w-0 break-words', textClassName)}>{warning}</span>
    </p>
  )
}
