import type * as React from 'react'
import { TriangleAlert } from '@/components/icons'
import { type Tone, toneClasses } from '@/components/ui/status-dot'
import { cn } from '@/lib/utils'

const own = {
  neutral: { text: 'text-muted', soft: 'bg-soft' },
  warning: { text: 'text-state-warning', soft: 'bg-state-warning-soft' },
}

/** A tag: a short fixed label on a row or card. A warning tag leads with its triangle. */
export function Badge({
  tone = 'neutral',
  className,
  children,
  ...props
}: React.ComponentProps<'span'> & { tone?: Tone | 'warning' }) {
  const { text, soft } = tone === 'neutral' || tone === 'warning' ? own[tone] : toneClasses(tone)
  return (
    <span
      data-slot="badge"
      data-tone={tone}
      className={cn(
        'inline-flex h-4.5 max-w-full shrink-0 items-center gap-1 rounded-chip px-1.5 text-ui-xs font-medium whitespace-nowrap tabular-nums [&_svg]:size-3 [&_svg]:shrink-0',
        text,
        soft,
        className,
      )}
      {...props}
    >
      {tone === 'warning' && <TriangleAlert aria-hidden />}
      {children}
    </span>
  )
}
