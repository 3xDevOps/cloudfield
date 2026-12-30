import { NoticeActions } from '@/components/ui/notice-actions'
import { useId, useLayoutEffect, useRef, useState } from 'react'
import type * as React from 'react'
import { CircleAlert, CircleCheck, CircleX, Info, Pause, TriangleAlert } from '@/components/icons'
import { IconTile } from '@/components/ui/icon-tile'
import { Spinner } from '@/components/ui/spinner'
import { type NoticeTone, toneClasses } from '@/components/ui/status-dot'
import { WorkGroup } from '@/components/ui/timeline'
import { cn } from '@/lib/utils'

type Look = { box: string; tile: string; icon: React.ReactNode }

// Severity shows through the tile, the wash and the ring together, plus the icon's shape; the sentence stays --text.
const failed: Look = { box: 'bg-state-failed/(--tone-wash) ring-state-failed/(--tone-ring)', tile: 'bg-state-failed-soft text-state-failed shadow-none', icon: <CircleX /> }
const done: Look = { box: 'bg-state-done/(--tone-wash) ring-state-done/(--tone-ring)', tile: 'bg-state-done-soft text-state-done shadow-none', icon: <CircleCheck /> }
const neutral: Look = { box: 'bg-soft ring-seam', tile: '', icon: <Info /> }
const warning = toneClasses('warning')
const looks: Record<NoticeTone, Look> = {
  failed,
  interrupted: failed,
  'wait-fault': failed,
  'needs-you': { box: 'bg-state-needs-you/(--tone-wash) ring-state-needs-you/(--tone-ring)', tile: 'bg-state-needs-you-soft text-state-needs-you shadow-none', icon: <CircleAlert /> },
  warning: { box: 'bg-state-warning/(--tone-wash) ring-state-warning/(--tone-ring)', tile: `${warning.soft} ${warning.text} shadow-none`, icon: <TriangleAlert /> },
  review: { box: 'bg-accent/(--tone-wash) ring-accent/(--tone-ring)', tile: 'bg-accent-soft text-(--accent-mark) shadow-none', icon: <Info /> },
  working: { box: 'bg-state-working/(--tone-wash) ring-state-working/(--tone-ring)', tile: 'bg-state-working-soft text-state-working shadow-none', icon: <Spinner className="text-current" /> },
  done,
  held: done,
  paused: { box: 'bg-state-paused/(--tone-wash) ring-state-paused/(--tone-ring)', tile: 'bg-state-paused-soft text-state-paused shadow-none', icon: <Pause /> },
  neutral,
  waiting: neutral,
  'wait-unknown': neutral,
  ended: neutral,
  disconnected: neutral,
  closed: neutral,
}

/**
 * A notice about one place, or a banner about the whole app: the tone's icon tile, the sentence (`title`) with its
 * detail (`children`) beside it or under it, and at the trailing end the `actions`. Without a title, `children` is
 * the sentence. `icon={false}` drops the tile, for a notice folded to a row that draws its own leading mark.
 * `blockDetail` is for a detail that is a list: the actions drop under the text below 20rem of it instead of 12rem.
 * `actionsBelow` keeps the actions on their own line under the text at every width, for a notice that holds a well.
 */
export function Callout({
  tone,
  title,
  actions,
  icon,
  blockDetail = false,
  actionsBelow = false,
  children,
  className,
  ...props
}: Omit<React.ComponentProps<'div'>, 'title'> & {
  tone: NoticeTone
  title?: React.ReactNode
  actions?: React.ReactNode
  icon?: false
  blockDetail?: boolean
  actionsBelow?: boolean
}) {
  const tile = icon !== false
  // A neutral tile draws no box, so the first line's letters are the top edge the eye reads.
  const bareTile = tile && looks[tone] === neutral
  const row = useRef<HTMLDivElement>(null)
  const [dropped, setDropped] = useState(false)
  const watchDrop = bareTile && Boolean(actions)
  useLayoutEffect(() => {
    const el = row.current
    if (!watchDrop || !el) return
    const measure = () => setDropped(el.lastElementChild!.getBoundingClientRect().top >= el.firstElementChild!.getBoundingClientRect().bottom)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [watchDrop])
  return (
    <div
      data-slot="callout"
      data-tone={tone}
      className={cn('flex min-h-11.5 items-start rounded-card py-2.25 pr-2.25 pl-2.5 text-ui text-text shadow-lit ring-1 ring-inset forced-colors:outline-1 forced-colors:outline-solid', looks[tone].box, className)}
      {...props}
    >
      <div ref={row} data-flow className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1.5">
        {(tile || title || children) && (
          // The tile and the text are one item, so the tile stays level with the first line wherever the actions centre it;
          // the actions drop under the text when it would get narrower than 12rem, or 20rem for a block detail.
          <div className={cn('flex min-w-0 items-start gap-2.75', actionsBelow ? 'flex-[1_1_100%]' : blockDetail ? 'flex-[1_1_calc(20rem+--spacing(9.75))]' : tile ? 'flex-[1_1_calc(12rem+--spacing(9.75))]' : 'flex-[1_1_12rem]')}>
            {tile && <IconTile aria-hidden className={cn('[&_svg]:size-3.5', looks[tone].tile)}>{looks[tone].icon}</IconTile>}
            {/* One flow: the detail follows the sentence and wraps under it; block content starts its own line. */}
            {/* Under a filled tile the margin hands back the last line's leading (the glyph box is 1.25em), so wrapped text ends as
                far from the edge as the tile starts; beside a neutral tile a line centres on it. */}
            <div className={cn('min-w-0 flex-1 break-words', tile && (bareTile ? 'py-[calc((1.75rem-1lh)/2)]' : 'pt-1 mb-[calc(0.625em-0.5lh)]'))}>
              {title && <span data-slot="callout-title" className="font-medium">{title}</span>}
              {title && children && ' '}
              {children && (title ? <span className="text-ui-sm text-muted">{children}</span> : children)}
            </div>
          </div>
        )}
        {/* Dropped under the text beside a bare tile, the buttons keep as much room below them as the first line keeps above its letters. */}
        {actions && <div className={cn('ml-auto flex flex-wrap items-center justify-end gap-2', watchDrop && dropped && 'pb-[calc((1.75rem-1.25em)/2)]')}>{actions}</div>}
      </div>
    </div>
  )
}

/** A callout folded to one row: the title, then `inline` while folded, then the actions. `children` open behind the row's arrow, above the row unless `opensUp` is false; `note` stays shown under the row. */
export function CalloutRow({ mark, tone, title, inline, actions, menuLabel, note, defaultOpen = false, opensUp = true, children }: {
  tone: NoticeTone
  title: React.ReactNode
  mark?: React.ReactNode
  inline?: React.ReactNode
  actions: React.ReactNode
  menuLabel?: string
  note?: React.ReactNode
  defaultOpen?: boolean
  opensUp?: boolean
  children?: React.ReactNode
}) {
  const [open, setOpen] = useState(defaultOpen)
  const panelID = useId()
  const { text } = toneClasses(tone)
  if (mark && opensUp) {
    return (
      <Callout tone={tone} role={tone === 'failed' ? 'alert' : undefined} icon={false} className="@container/notice min-h-0 bg-soft px-2 py-1">
        <div id={panelID} hidden={!open} className="max-h-[35dvh] overflow-auto py-2 pl-6 text-ui-sm wrap-anywhere">
          {children}
        </div>
        <div className="flex min-h-8 items-center gap-2">
          <span aria-hidden className={cn('shrink-0 [&_svg]:size-4', text)}>{mark}</span>
          <div className="min-w-0 flex-1">
            <WorkGroup
              summary={<><span data-notice-title className={cn('font-medium', text)}>{title}</span>{!open && inline && <> / {inline}</>}</>}
              expanded={open}
              controls={panelID}
              opensUp
              onToggle={() => setOpen(!open)}
            />
          </div>
          {actions && <NoticeActions label={menuLabel}>{actions}</NoticeActions>}
        </div>
        {note && <p className="text-ui-sm text-muted">{note}</p>}
      </Callout>
    )
  }
  const summary = <span className="line-clamp-2 @max-xl:line-clamp-3"><span className={cn('font-medium', text === 'text-muted' ? 'text-text' : text)}>{title}</span>{!open && inline && <> / {inline}</>}</span>
  // A fixed room above the first line, whatever the line count, so the room under the buttons can match it.
  const line = 'min-h-0 py-1 coarse:min-h-0 coarse:py-3.5'
  const panel = children && <div id={panelID} hidden={!open} className={cn('w-full text-ui-sm', opensUp ? 'pt-1 pointer-fine:mb-2' : 'pb-1 pl-5.5 pointer-fine:mt-2')}>{children}</div>
  return (
    <Callout tone={tone} icon={false} className="@container min-h-0 rounded-control px-2 py-1.5">
      <div data-flow className="flex flex-wrap items-center gap-x-3">
        {opensUp && panel}
        <div className="min-w-48 flex-1">
          {children ? (
            <WorkGroup summary={summary} expanded={open} controls={panelID} wrap opensUp={opensUp} className={line} onToggle={() => setOpen(!open)} />
          ) : (
            <p className={cn('flex items-center text-ui-sm text-muted', line)}><span className="min-w-0 break-words">{summary}</span></p>
          )}
        </div>
        {/* Narrow, the buttons come last, under the row, with as much room below them as the row leaves above its letters; wide, the header keeps the folded row's two-line height, so opening the row does not move them. */}
        {/* On touch a wrapped line of text buttons keeps its 44px targets clear of the buttons above. */}
        {actions && <div className={cn('flex flex-wrap items-center gap-2 text-ui-sm coarse:gap-y-3.5 @max-xl:order-last @max-xl:w-full @max-xl:pt-2 @max-xl:pb-1.25 coarse:@max-xl:pb-3.5 @xl:min-h-[calc(2lh+--spacing(1))]', children && !opensUp && '@max-xl:pl-5.5')}>{actions}</div>}
        {note && <p className={cn('w-full pb-1 text-ui-sm text-muted', !opensUp && 'pl-5.5')}>{note}</p>}
        {!opensUp && panel}
      </div>
    </Callout>
  )
}
