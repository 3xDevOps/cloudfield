import { TriangleAlert } from '@/components/icons'
import { reasonWarning } from '@/lib/reasons'
import { cn } from '@/lib/utils'

/** The warning a run's reason carries, on a line of its own beside wherever the reason shows. */
export function ReasonWarning({ reason, className, textClassName }: { reason?: string; className?: string; textClassName?: string }) {
  const warning = reasonWarning(reason)
  if (!warning) return null
  return (
    <p className={cn('flex gap-1.5 text-ui-sm text-state-needs-you', className)}>
      <TriangleAlert aria-hidden className="mt-0.5 size-3.5 shrink-0" />
      <span className={cn('min-w-0 break-words', textClassName)}>{warning}</span>
    </p>
  )
}
