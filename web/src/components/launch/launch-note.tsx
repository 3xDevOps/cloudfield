import type * as React from 'react'
import { CircleAlert, CircleX, Info, TriangleAlert } from '@/components/icons'

export type NoteTone = 'failed' | 'needs-you' | 'warning' | 'neutral'

const signs: Record<NoteTone, React.ReactNode> = {
  failed: <CircleX className="text-state-failed" />,
  'needs-you': <CircleAlert className="text-state-needs-you" />,
  warning: <TriangleAlert className="text-state-warning" />,
  neutral: <Info className="text-icon-faint" />,
}

/**
 * One line of New session's note slot under the task, which lists failures first, then what needs you, warnings and
 * facts: the tone's sign, the sentence, `children` as the detail under it, and the one action at the trailing end.
 */
export function LaunchNote({ tone, title, action, children }: {
  tone: NoteTone
  title: React.ReactNode
  action?: React.ReactNode
  children?: React.ReactNode
}) {
  return (
    <div role={tone === 'failed' ? 'alert' : 'status'} data-tone={tone} className="flex min-w-0 items-start gap-2 text-ui-sm">
      <span aria-hidden className="grid h-6.5 w-3.5 shrink-0 place-items-center [&_svg]:size-3.5">{signs[tone]}</span>
      <div className="min-w-0 flex-1 py-1 break-words">
        <p className="text-text">{title}</p>
        {children && <div className="mt-0.5 text-muted">{children}</div>}
      </div>
      {action && <div className="flex shrink-0 flex-wrap items-center justify-end gap-2">{action}</div>}
    </div>
  )
}
