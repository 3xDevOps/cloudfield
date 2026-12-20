import type * as React from 'react'
import { CircleX, Info, TriangleAlert } from '@/components/icons'
import { cn } from '@/lib/utils'

type Tone = 'failed' | 'warning' | 'neutral'

const looks: Record<Tone, { icon: React.ReactNode; colour: string }> = {
  failed: { icon: <CircleX />, colour: 'text-state-failed' },
  warning: { icon: <TriangleAlert />, colour: 'text-state-warning' },
  neutral: { icon: <Info />, colour: 'text-icon-faint' },
}

/** The notices about one diff, in one card, a row each. With no row to show it draws nothing. */
export function Notices({ children }: { children: React.ReactNode }) {
  return (
    <div className="mx-2 mt-2 divide-y divide-seam overflow-clip rounded-card bg-canvas shadow-card empty:hidden forced-colors:outline-1 forced-colors:outline-solid">
      {children}
    </div>
  )
}

/** One row of `Notices`: the tone's icon, the sentence (`title`) with its detail (`children`) in one flow, then the
 * `actions`. Without a title, `children` is the sentence. The real error stays in the row, never folded away. */
export function Notice({
  tone,
  title,
  icon,
  actions,
  children,
  ...props
}: Omit<React.ComponentProps<'div'>, 'title'> & {
  tone: Tone
  title?: React.ReactNode
  /** In place of the tone's icon, for a neutral fact that has its own, such as a branch. */
  icon?: React.ReactNode
  actions?: React.ReactNode
}) {
  return (
    <div data-slot="notice" data-tone={tone} className="flex min-h-9 items-start gap-2.5 px-3 py-2 text-ui text-text" {...props}>
      <span aria-hidden className={cn('flex h-5 shrink-0 items-center [&_svg]:size-3.5', looks[tone].colour)}>{icon ?? looks[tone].icon}</span>
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1.5">
        <div className="min-w-0 flex-[1_1_12rem] break-words">
          {title && <span className="font-medium">{title}</span>}
          {title && children && ' '}
          {children && (title ? <span className="text-ui-sm text-muted">{children}</span> : children)}
        </div>
        {actions && <div className="ml-auto flex shrink-0 flex-wrap items-center gap-2">{actions}</div>}
      </div>
    </div>
  )
}
