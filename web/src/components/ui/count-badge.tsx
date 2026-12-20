import * as React from 'react'
import { cn } from '@/lib/utils'

/**
 * A count beside a label. It changes at once, so a ticking count never
 * reflows its row; only the Needs you count, peach on its tint, pops as it rises.
 */
export function CountBadge({ tone, className, children, ...props }: React.ComponentProps<'span'> & { tone?: 'needs-you' | 'done' }) {
  const pops = usePops(tone === 'needs-you' && typeof children === 'number' ? children : 0)
  return (
    <span
      key={pops}
      data-slot="count-badge"
      className={cn(
        'inline-flex h-4.5 min-w-4.5 shrink-0 items-center justify-center rounded-full px-1.25 text-ui-xs font-semibold whitespace-nowrap tabular-nums',
        tone === 'needs-you' ? 'bg-state-needs-you-soft text-state-needs-you' : tone === 'done' ? 'bg-state-done-soft text-state-done' : 'bg-soft text-muted',
        pops > 0 && 'animate-count-pop motion-reduce:animate-none',
        className,
      )}
      {...props}
    >
      {typeof children === 'number' && children > 99 ? '99+' : children}
    </span>
  )
}

/** Counts each rise of `value`, so a key from it replays the Needs you pop. */
export function usePops(value: number): number {
  const [pops, setPops] = React.useState(0)
  const last = React.useRef(value)
  React.useEffect(() => {
    if (value > last.current) setPops((n) => n + 1)
    last.current = value
  }, [value])
  return pops
}
