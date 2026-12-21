import { useId, useLayoutEffect, useRef, useState } from 'react'
import type * as React from 'react'
import { Button } from '@/components/ui/button'
import { ProgressBar } from '@/components/ui/progress-bar'
import { StatusMark, type Tone } from '@/components/ui/status-dot'
import { cn, focusRingInset } from '@/lib/utils'

/** A request card's lift and its 1.5px Needs you ring; any other tone keeps the card's own edge. */
export const requestLift = 'shadow-[0_0_0_1.5px_var(--state-needs-you),var(--lit-shadow),var(--overlay-drop)]'

export function RequestCard({
  title,
  avatar,
  source,
  meta,
  tone = 'needs-you',
  badge,
  lineage,
  description,
  timeBar,
  footer,
  children,
  className,
  ...props
}: Omit<React.ComponentProps<'div'>, 'title'> & {
  title: React.ReactNode
  avatar?: React.ReactNode
  /** Server-written, under the title: kept out of the description, which holds the agent's own words. */
  lineage?: React.ReactNode
  source?: React.ReactNode
  meta?: React.ReactNode
  tone?: Tone
  /** The state badge that names what is asked, in place of the bare mark. */
  badge?: React.ReactNode
  description?: React.ReactNode
  /** A 2px bar along the top edge that drains toward a deadline. */
  timeBar?: React.ReactNode
  footer?: React.ReactNode
}) {
  const titleID = useId()
  const descriptionID = useId()
  const lineageID = useId()
  const centered = avatar && source === undefined
  const describedBy = [lineage && lineageID, description && descriptionID].filter(Boolean).join(' ')
  return (
    <div
      data-slot="request-card"
      role="group"
      tabIndex={-1}
      aria-labelledby={props['aria-label'] ? undefined : titleID}
      aria-describedby={describedBy || undefined}
      className={cn(
        'group/request @container flex flex-col overflow-clip rounded-card bg-canvas text-ui text-text outline-none',
        tone === 'needs-you' ? requestLift : 'shadow-card',
        focusRingInset,
        className,
      )}
      {...props}
    >
      {timeBar}
      <div className="p-3.5">
        <div className="flex min-w-0 items-start gap-3">
          {avatar && <span className="flex size-8 shrink-0 items-center justify-center [&>[data-slot=icon-tile]]:size-8">{avatar}</span>}
          <div className={cn('min-w-0 flex-1', centered && 'pt-1.5')}>
            <p id={titleID} className="font-medium break-words">{title}</p>
            {lineage && <div id={lineageID}>{lineage}</div>}
            {source !== undefined && (
              <p className="flex min-w-0 items-center gap-1.5 text-ui-sm text-icon-faint [&_svg]:size-3.5 [&_svg]:shrink-0">{source}</p>
            )}
          </div>
          {meta !== undefined && <div className={cn('flex h-5 shrink-0 items-center gap-1 text-ui-sm text-muted tabular-nums', centered && 'mt-1.5')}>{meta}</div>}
          {(badge !== undefined || tone !== 'needs-you') && (
            <span className={cn('flex h-5 min-w-0 shrink-0 items-center', badge !== undefined && 'max-w-55 shrink', centered && 'mt-1.5')}>{badge ?? <StatusMark tone={tone} />}</span>
          )}
        </div>
        {description && (
          <div id={descriptionID} data-slot="request-description" className={cn('mt-2 min-w-0 text-ui-sm break-words whitespace-pre-wrap text-muted', avatar && '@min-[21rem]:ml-11')}>{description}</div>
        )}
      </div>
      {children}
      {footer}
    </div>
  )
}

/**
 * A request card standing in a list of them: its text full width on a phone, and only the one the keys act on (`held`)
 * carries the 1.5px Needs you ring and the overlay's lift; the rest keep the card's own edge.
 */
export function listedRequest(held: boolean): string {
  return cn('max-md:[&_[data-slot=request-description]]:ml-0', held ? requestLift : 'shadow-card')
}

export function RequestTimeBar({ left, total }: { left: number; total: number }) {
  return (
    <ProgressBar
      aria-hidden
      value={left}
      max={total}
      className="h-0.5 shrink-0 rounded-none bg-seam"
      fillClassName="rounded-none bg-state-needs-you duration-1000 ease-linear"
    />
  )
}

/** `className` must set the max height the text is cut to. */
export function Clamped({ className, children }: { className: string; children: React.ReactNode }) {
  const ref = useRef<HTMLDivElement>(null)
  const [open, setOpen] = useState(false)
  const [overflows, setOverflows] = useState(false)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el || open) return
    const measure = () => setOverflows(el.scrollHeight > el.clientHeight + 1)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [open, children])
  return (
    <>
      <div ref={ref} className={cn(!open && cn('overflow-hidden', className))}>{children}</div>
      {(overflows || open) && (
        <Button variant="quiet" size="sm" className="mt-1 self-start text-ui-sm" aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? 'Show less' : 'Show more'}
        </Button>
      )}
    </>
  )
}
