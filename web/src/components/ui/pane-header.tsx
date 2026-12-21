import type * as React from 'react'
import { useLayoutEffect, useRef } from 'react'
import { PanelLeft } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { shortcutLabel } from '@/lib/keybindings'
import { cn } from '@/lib/utils'

/** A parent crumb is a link, or a control of its own such as the workspace switcher. */
export type Crumb = { label: string; onClick: () => void } | { node: React.ReactNode }

export const crumbLook = 'max-w-40 rounded-control-sm px-1.5 leading-7 font-normal text-icon-faint hover:not-aria-disabled:bg-hover-chrome'

/**
 * A panel's toolbar: Show sidebar while the sidebar is hidden, the crumbs ending in the title, the view switch, a
 * quiet state line, the actions, then the frame's `status` at the far right. Short of room, parent crumbs drop first
 * and the title truncates last.
 */
export function PaneHeader({
  title,
  level = 1,
  parents = [],
  stateLine,
  viewSwitch,
  actions,
  actionsLabel = 'View actions',
  status,
  onOpenSidebar,
  titleRef,
  className,
}: {
  title: React.ReactNode
  /** A pane beside the page's own header titles itself one level below it. */
  level?: 1 | 2
  parents?: Crumb[]
  stateLine?: React.ReactNode
  viewSwitch?: React.ReactNode
  actions?: React.ReactNode
  actionsLabel?: string
  status?: React.ReactNode
  onOpenSidebar?: () => void
  titleRef?: React.Ref<HTMLHeadingElement>
  className?: string
}) {
  const Heading = level === 1 ? 'h1' : 'h2'
  const crumbs = useRef<HTMLDivElement>(null)
  // A parent on the clipped second line is out of sight, so it leaves the tab order too.
  useLayoutEffect(() => {
    const row = crumbs.current
    if (!row || parents.length === 0) return
    const observer = new ResizeObserver(() => {
      const bottom = row.getBoundingClientRect().bottom
      for (const crumb of row.querySelectorAll('[data-crumb]')) crumb.toggleAttribute('inert', crumb.getBoundingClientRect().top >= bottom)
    })
    for (const child of [row, ...row.children]) observer.observe(child)
    return () => observer.disconnect()
  }, [parents.length])
  return (
    <header
      data-slot="pane-header"
      // Short of room the owner filter keeps its icon or avatar, as the phone's head does, and its name stays its tooltip.
      className={cn('@container/toolbar flex h-(--toolbar-height) shrink-0 items-center gap-0.5 bg-canvas pr-2 pl-2.5 coarse:pl-2 @max-[40rem]/toolbar:[&_[data-slot=owner-name]]:sr-only', className)}
    >
      {onOpenSidebar && (
        <Button variant="ghost" size="icon" label="Show sidebar" hint={`Show sidebar / ${shortcutLabel('sidebar')}`} onClick={onOpenSidebar}>
          <PanelLeft />
        </Button>
      )}
      {/* Reversed and wrapping, so the parents nearest the root fall onto the clipped second line first. */}
      <div ref={crumbs} className="flex h-7 min-w-0 flex-row-reverse flex-wrap content-start items-center justify-end gap-x-px gap-y-3 overflow-clip [overflow-clip-margin:4px]">
        <Heading ref={titleRef} tabIndex={-1} style={{ order: -parents.length - 1 }} className="max-w-full min-w-0 truncate px-1.5 text-ui leading-7 font-medium text-text outline-none">
          {title}
        </Heading>
        {parents.map((parent, index) => (
          <span key={index} data-crumb style={{ order: -index }} className="flex shrink-0 items-center gap-px">
            {'node' in parent ? parent.node : (
              <Button variant="ghost" size="sm" hint={parent.label} onClick={parent.onClick} className={cn(crumbLook, 'block truncate')}>
                {parent.label}
              </Button>
            )}
            <span aria-hidden className="text-icon-faint">/</span>
          </span>
        ))}
      </div>
      {viewSwitch && <div className="ml-2.5 flex shrink-0">{viewSwitch}</div>}
      {/* After the view switch, so a connection problem never moves it. */}
      {stateLine && <div className="ml-1 flex min-w-0 shrink-[4] grow items-center text-ui-sm text-icon-faint">{stateLine}</div>}
      {actions && (
        <div role="toolbar" aria-label={actionsLabel} className="ml-auto flex shrink-0 items-center gap-1.5">
          {actions}
        </div>
      )}
      {/* Beside actions it keeps the room of three counts, words included once they show, so a count never moves them.
          That spare room goes before the title's; the pill's own width never does. */}
      {status && <div className={cn('flex justify-end', actions ? 'ml-2 shrink-[100] basis-38 @min-[880px]/toolbar:basis-72' : 'ml-auto shrink-0')}>{status}</div>}
    </header>
  )
}
