import { useId, useState } from 'react'
import type * as React from 'react'
import { type Tone, toneClasses } from '@/components/ui/status-dot'
import { WorkGroup } from '@/components/ui/timeline'
import { cn } from '@/lib/utils'

export function Callout({
  tone,
  title,
  actions,
  children,
  className,
  ...props
}: Omit<React.ComponentProps<'div'>, 'title'> & {
  tone: Tone
  title?: React.ReactNode
  actions?: React.ReactNode
}) {
  const { text, soft } = toneClasses(tone)
  return (
    <div
      data-slot="callout"
      data-tone={tone}
      className={cn('flex flex-col gap-1 rounded-panel px-3 py-2 text-ui text-text', soft, className)}
      {...props}
    >
      {title && <p className={cn('font-medium', text)}>{title}</p>}
      {children && <div className="min-w-0 break-words">{children}</div>}
      {actions && <div className="mt-1 flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  )
}

/** A callout folded to one row: the title, then `inline` while folded, then the actions. `children` open behind the row's arrow; `note` stays shown under the row. */
export function CalloutRow({ tone, title, inline, actions, note, defaultOpen = false, children }: {
  tone: Tone
  title: React.ReactNode
  inline?: React.ReactNode
  actions: React.ReactNode
  note?: React.ReactNode
  defaultOpen?: boolean
  children?: React.ReactNode
}) {
  const [open, setOpen] = useState(defaultOpen)
  const panelID = useId()
  const summary = <span className="line-clamp-2"><span className={cn('font-medium', toneClasses(tone).text)}>{title}</span>{!open && inline && <> · {inline}</>}</span>
  return (
    <Callout tone={tone} className="rounded-control border border-transparent px-2 py-0 coarse:py-1">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <div className="min-w-48 flex-1">
          {children ? (
            <WorkGroup summary={summary} expanded={open} controls={panelID} wrap onToggle={() => setOpen(!open)} />
          ) : (
            <p className="flex min-h-6 items-center py-0.5 text-ui-sm text-muted coarse:min-h-11"><span className="min-w-0 break-words">{summary}</span></p>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">{actions}</div>
      </div>
      {note && <p className="pb-1 pl-5.5 text-ui-sm text-muted">{note}</p>}
      {children && <div id={panelID} hidden={!open} className="pb-1 pl-5.5 text-ui-sm">{children}</div>}
    </Callout>
  )
}
