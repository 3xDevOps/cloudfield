import { TriangleAlert } from '@/components/icons'
import { cn } from '@/lib/utils'

/** The run's warning, on a line of its own beside wherever its reason shows. */
export function ReasonWarning({ warning, className, textClassName }: { warning?: string; className?: string; textClassName?: string }) {
  if (!warning) return null
  return (
    <p className={cn('flex gap-1.5 text-ui-sm text-text', className)}>
      <span className="flex h-lh shrink-0 items-center"><TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" /></span>
      <span className={cn('min-w-0 break-words', textClassName)}>{warning}</span>
    </p>
  )
}
