import { markBoxes, type MarkSize, Tiles } from '@/components/ui/status-dot'
import { cn } from '@/lib/utils'

/** Busy: Working's tiles in the muted colour, or the colour the caller sets. */
export function Spinner({ label, size = 14, className }: { label?: string; size?: MarkSize; className?: string }) {
  return (
    <span
      data-slot="spinner"
      {...(label ? { role: 'status', 'aria-label': label } : { 'aria-hidden': true })}
      className={cn('relative inline-block shrink-0 text-muted', markBoxes[size], className)}
    >
      <Tiles size={size} live />
    </span>
  )
}
