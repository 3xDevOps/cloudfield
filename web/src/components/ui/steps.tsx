import type * as React from 'react'
import { Check, ChevronRight, X, type LucideIcon } from '@/components/icons'
import { StatusMark, type Tone } from '@/components/ui/status-dot'
import { TextSwap } from '@/components/ui/text-swap'
import { Tooltip } from '@/components/ui/tooltip'
import { chevronTurn, cn, focusRing, focusRingInset } from '@/lib/utils'

// The steps of an agent's turn: a work summary that folds them, then one row
// per step under an indent guide. Each row is its own virtual item, so each
// draws its own piece of the guide and a block carries no card around it.

const chevron = cn('size-3 shrink-0 text-icon-faint', chevronTurn)

/** A disclosure that fills on hover reaches past its content, so the fill does not touch the icon. */
const reach = '-mx-1.5 w-[calc(100%+12px)] rounded-control px-1.5 hover:bg-hover hover:text-text'

export function IconStack({ icons }: { icons: LucideIcon[] }) {
  return (
    <span aria-hidden className="flex shrink-0 items-center pl-1.25">
      {icons.map((Icon, index) => (
        <span key={index} className="-ml-1.25 flex size-5 items-center justify-center rounded-chip bg-canvas text-muted shadow-card">
          <Icon className="size-3" />
        </span>
      ))}
    </span>
  )
}

export function StepsHeader({
  name,
  open,
  onToggle,
  lead,
  label,
  meta,
}: {
  /** The full summary and counts, read in place of the visible parts. */
  name: string
  open: boolean
  onToggle: () => void
  lead: React.ReactNode
  label: React.ReactNode
  meta?: React.ReactNode
}) {
  return (
    <button
      type="button"
      data-slot="steps-header"
      aria-label={name}
      aria-expanded={open}
      onClick={onToggle}
      className={cn(focusRingInset, '-ml-0.5 flex h-7 max-w-[calc(100%+2px)] min-w-0 items-center gap-2 rounded-control pr-1.5 pl-0.5 text-left text-ui text-muted hover:bg-hover hover:text-text coarse:h-11')}
    >
      {lead}
      <span className="min-w-0 truncate">{label}</span>
      {meta && <span className="flex shrink-0 items-center gap-1.5 tabular-nums">{meta}</span>}
      <ChevronRight className={cn(chevron, open && 'rotate-90')} />
    </button>
  )
}

/** A live header's lead: the run-state mark in the tool stack's place. */
export function StepsLiveMark({ tone }: { tone: Tone }) {
  return (
    <span className="flex size-5 shrink-0 items-center justify-center">
      <StatusMark tone={tone} size={16} />
    </span>
  )
}

/** The " / " that joins facts on a line, in the faint colour. */
export function Sep() {
  return <span aria-hidden className="text-icon-faint">/</span>
}

/** One step, 24px in, beside its block's indent guide. */
export function StepRow({ children }: { children: React.ReactNode }) {
  return (
    <div data-slot="step" className="relative min-w-0 pl-6">
      <span aria-hidden className="absolute inset-y-0 left-2.25 w-px bg-seam" />
      {children}
    </div>
  )
}

export function StepLine({
  icon,
  expanded,
  onToggle,
  trailing,
  className,
  children,
}: {
  /** The step's 14px kind icon. */
  icon?: React.ReactNode
  expanded?: boolean
  onToggle?: () => void
  trailing?: React.ReactNode
  className?: string
  children: React.ReactNode
}) {
  const line = cn('flex min-h-7 w-full min-w-0 items-center gap-2.25 text-left text-ui-sm text-muted', className)
  const content = (
    <>
      {icon && <span aria-hidden className="flex size-3.5 shrink-0 items-center justify-center text-icon-faint [&_svg]:size-3.5">{icon}</span>}
      <span className="min-w-0 flex-1 truncate">{children}</span>
      {trailing}
      {onToggle && <ChevronRight className={cn(chevron, expanded && 'rotate-90')} />}
    </>
  )
  if (!onToggle) return <div className={line}>{content}</div>
  return (
    <button type="button" aria-expanded={expanded} onClick={onToggle} className={cn(focusRingInset, line, reach, 'coarse:min-h-11')}>
      {content}
    </button>
  )
}

export function StepStatus({ status, waiting = false, children }: { status: 'running' | 'done' | 'failed'; waiting?: boolean; children?: React.ReactNode }) {
  const state = waiting ? 'waiting' : status
  return (
    <span className={cn('flex shrink-0 items-center gap-1.5 text-ui-sm tabular-nums', state === 'waiting' ? 'font-medium text-state-needs-you' : state === 'failed' ? 'text-state-failed' : 'text-icon-faint')}>
      <TextSwap swapKey={state} mode="crossfade" layerClassName="flex items-center">
        {state === 'waiting' ? <StatusMark tone="needs-you" />
          : state === 'running' ? <StatusMark tone="working" label="Running" />
          : state === 'done' ? <Check aria-label="Done" className="size-3.5" />
          : <X aria-label="Failed" className="size-3.5" />}
      </TextSwap>
      {state === 'waiting' ? 'Waiting for you' : children}
    </span>
  )
}

const chip = 'inline-flex h-5.5 max-w-60 min-w-0 items-center gap-1.25 rounded-chip bg-soft pr-1.75 pl-1.5 font-code text-ui-sm text-text coarse:h-8 [&_svg]:size-3 [&_svg]:shrink-0 [&_svg]:text-icon-faint'

export function StepChip({ icon: Icon, tip, onOpen, href, children }: { icon: LucideIcon; tip: string; onOpen?: () => void; href?: string; children: string }) {
  const content = (
    <>
      <Icon aria-hidden />
      <span className="truncate">{children}</span>
    </>
  )
  const active = cn(focusRing, chip, 'cursor-pointer transition-colors hover:bg-hover')
  if (href) {
    return (
      <Tooltip content={tip}>
        <a href={href} target="_blank" rel="noreferrer" className={active}>{content}</a>
      </Tooltip>
    )
  }
  if (onOpen) {
    return (
      <Tooltip content={tip}>
        <button type="button" onClick={onOpen} className={active}>{content}</button>
      </Tooltip>
    )
  }
  return <span title={tip} className={chip}>{content}</span>
}

export function StepChipToggle({ open, hidden, onToggle }: { open: boolean; hidden: number; onToggle: () => void }) {
  return (
    <button
      type="button"
      aria-expanded={open}
      onClick={onToggle}
      className={cn(focusRing, 'inline-flex h-5.5 items-center rounded-chip px-1.5 text-ui-sm text-muted transition-colors hover:bg-hover hover:text-text coarse:h-8')}
    >
      {open ? 'Show less' : `+${hidden} more`}
    </button>
  )
}
