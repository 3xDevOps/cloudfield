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

/** A callout folded to one row: the title, then `inline` while folded, then the actions. `children` open behind the row's arrow, above the row unless `opensUp` is false; `note` stays shown under the row. */
export function CalloutRow({ tone, title, inline, actions, note, defaultOpen = false, opensUp = true, children }: {
  tone: Tone
  title: React.ReactNode
  inline?: React.ReactNode
  actions: React.ReactNode
  note?: React.ReactNode
  defaultOpen?: boolean
  opensUp?: boolean
  children?: React.ReactNode
}) {
  const [open, setOpen] = useState(defaultOpen)
  const panelID = useId()
  const { text } = toneClasses(tone)
  const summary = <span className="line-clamp-2 @max-xl:line-clamp-3"><span className={cn('font-medium', text === 'text-muted' ? 'text-text' : text)}>{title}</span>{!open && inline && <> · {inline}</>}</span>
  const panel = children && <div id={panelID} hidden={!open} className={cn('w-full pl-5.5 text-ui-sm', opensUp ? 'pt-1 pointer-fine:mb-2' : 'pb-1 pointer-fine:mt-2')}>{children}</div>
  return (
    <Callout tone={tone} className="@container rounded-control border border-transparent px-2 py-0 coarse:pt-1">
      <div className="flex flex-wrap items-center gap-x-3 coarse:@xl:pb-1">
        {opensUp && panel}
        <div className="min-w-48 flex-1">
          {children ? (
            <WorkGroup summary={summary} expanded={open} controls={panelID} wrap opensUp={opensUp} onToggle={() => setOpen(!open)} />
          ) : (
            <p className="flex min-h-6 items-center py-0.5 text-ui-sm text-muted coarse:min-h-11"><span className="min-w-0 break-words">{summary}</span></p>
          )}
        </div>
        {/* Narrow, the buttons come last, under the row; wide, the header keeps the folded row's two-line height, so opening the row does not move them. */}
        {actions && <div className={cn('flex flex-wrap items-center gap-2 text-ui-sm @max-xl:order-last @max-xl:w-full @max-xl:pt-2 @max-xl:pb-3 @xl:min-h-[calc(2lh+--spacing(1))]', children && '@max-xl:pl-5.5')}>{actions}</div>}
        {note && <p className="w-full pb-1 pl-5.5 text-ui-sm text-muted">{note}</p>}
        {!opensUp && panel}
      </div>
    </Callout>
  )
}
