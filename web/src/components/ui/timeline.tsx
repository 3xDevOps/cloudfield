import { createContext, useContext, useId, useLayoutEffect, useRef, useState } from 'react'
import type * as React from 'react'
import {
  ArrowRightLeft,
  Bot,
  Brain,
  ChevronRight,
  ChevronUp,
  FileText,
  Globe,
  ListTodo,
  Pencil,
  Search,
  SquareTerminal,
  Trash2,
  TriangleAlert,
  type LucideIcon,
} from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Shimmer } from '@/components/ui/shimmer'
import { type NoticeTone, type Tone, StatusMark } from '@/components/ui/status-dot'
import { clockTime } from '@/lib/format'
import { prefersReducedMotion, useElementSize } from '@/lib/hooks'
import { cn, focusRing, focusRingInset } from '@/lib/utils'

const collapsedLines = 8

/** Set around the row a jump lands on, where a clamp that hides the viewer's own name opens. */
export const LandedRow = createContext(false)

export function ClampedBody({ children, className }: { children: React.ReactNode; className?: string }) {
  const body = useRef<HTMLDivElement>(null)
  const [long, setLong] = useState(false)
  const [open, setOpen] = useState(false)
  useLayoutEffect(() => {
    const node = body.current
    if (!node) return
    const lineHeight = Number.parseFloat(getComputedStyle(node).lineHeight) || 22
    setLong(node.scrollHeight > lineHeight * collapsedLines + 1)
  }, [children])
  const landed = useContext(LandedRow)
  useLayoutEffect(() => {
    if (!landed || !long) return
    const name = body.current!.querySelector('[data-you]')
    if (name && name.getBoundingClientRect().top >= body.current!.getBoundingClientRect().bottom) setOpen(true)
  }, [landed, long])
  return (
    <>
      <div ref={body} className={cn('text-prose break-words whitespace-pre-wrap text-text', long && !open && 'line-clamp-8', className)}>
        {children}
      </div>
      {long && (
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen(!open)}
          className={cn(focusRingInset, 'mt-1 rounded-control text-ui-sm text-accent select-none hover:underline coarse:min-h-11')}
        >
          {open ? 'Show less' : 'Show more'}
        </button>
      )}
    </>
  )
}

// The bubble's corners: rounded-dialog, and rounded-chip at the trailing foot.
const bubbleRadius = 16
const footRadius = 5
const borderWidth = 1.5

function bubbleOutline(width: number, height: number): string {
  const inset = borderWidth / 2
  const r = Math.min(bubbleRadius, width / 2, height / 2) - inset
  const f = Math.min(footRadius, width / 2, height / 2) - inset
  const [left, top, right, bottom] = [inset, inset, width - inset, height - inset]
  const arc = (radius: number, x: number, y: number) => `A${radius} ${radius} 0 0 1 ${x} ${y}`
  return `M${width / 2} ${top}H${right - r}${arc(r, right, top + r)}V${bottom - f}${arc(f, right - f, bottom)}H${left + r}${arc(r, left, bottom - r)}V${top + r}${arc(r, left + r, top)}Z`
}

/** Given `from` and `until`, the border empties clockwise from the top as that time runs out. */
function BubbleBorder({ color, from, until }: { color?: string; from?: string; until?: string }) {
  const [box, { width, height }] = useElementSize<HTMLDivElement>(false, true)
  const path = useRef<SVGPathElement>(null)
  useLayoutEffect(() => {
    if (!from || !until || prefersReducedMotion()) return
    const start = Date.parse(from)
    const animation = path.current?.animate([{ strokeDashoffset: 0 }, { strokeDashoffset: -100 }], {
      duration: Math.max(0, Date.parse(until) - start),
      delay: start - Date.now(),
      easing: 'linear',
      fill: 'forwards',
    })
    return () => animation?.cancel()
  }, [from, until])
  return (
    <div ref={box} aria-hidden className="pointer-events-none absolute inset-0">
      <svg className="absolute inset-0 size-full">
        <path
          ref={path}
          d={width > 0 ? bubbleOutline(width, height) : undefined}
          pathLength={100}
          fill="none"
          strokeWidth={borderWidth}
          strokeOpacity={0.8}
          strokeDasharray={until ? '100 100' : undefined}
          style={{ stroke: color ?? 'var(--color-seam)' }}
        />
      </svg>
    </div>
  )
}

export function MessageRow({
  author,
  meta,
  copy,
  children,
  attachments,
  border,
  actions,
  status,
}: {
  author?: React.ReactNode
  meta?: React.ReactNode
  copy?: React.ReactNode
  /** A longer delivery status, on its own line under the meta line. */
  status?: React.ReactNode
  children: React.ReactNode
  attachments?: React.ReactNode
  border?: { color?: string; from?: string; until?: string }
  actions?: React.ReactNode
}) {
  return (
    <div data-slot="message-row" className="group/message ml-auto flex w-fit max-w-[82%] min-w-0 flex-col items-end gap-1.5">
      {children && (
        <div className="relative max-w-full min-w-0 rounded-dialog rounded-br-chip bg-hover px-3.25 py-2">
          {/* Lit when a jump lands on the message. */}
          <div aria-hidden data-slot="message-flash" className="pointer-events-none absolute inset-0 rounded-[inherit]" />
          <ClampedBody>{children}</ClampedBody>
          {border && <BubbleBorder {...border} />}
        </div>
      )}
      {attachments}
      {(copy || author || meta) && (
        <div className="flex max-w-full min-w-0 items-center gap-1 text-ui-sm text-icon-faint tabular-nums">
          {copy && <span className={onMessageHover}>{copy}</span>}
          {author && <span className="min-w-0 truncate text-muted">{author}</span>}
          {meta}
        </div>
      )}
      {status && <p className="max-w-full text-right text-ui-sm text-icon-faint tabular-nums">{status}</p>}
      {actions && <div className="flex max-w-full min-w-0 flex-wrap items-center justify-end gap-2">{actions}</div>}
    </div>
  )
}

const onMessageHover = 'opacity-0 transition-opacity duration-100 group-focus-within/message:opacity-100 group-hover/message:opacity-100 coarse:opacity-100 motion-reduce:transition-none'

/** An agent's turn opens with its logo, its name and the time it started. */
export function TurnAuthor({ agent, name, at }: { agent: string; name: string; at: string }) {
  return (
    <div data-slot="turn-author" className="flex h-5 min-w-0 items-center gap-1.75 text-ui-sm text-icon-faint">
      <AgentGlyph agent={agent} colored />
      <span className="min-w-0 truncate text-ui font-medium text-text">{name}</span>
      <time dateTime={at} className="shrink-0 tabular-nums">{clockTime(at)}</time>
    </div>
  )
}

/** The row that closes a turn: how it ended and when, over a seam, with the turn's actions at the trailing end. */
export function TurnOutcome({ tone, text, at, actions }: { tone: Tone; text: string; at: string; actions?: React.ReactNode }) {
  return (
    <div data-slot="turn-outcome" className="flex min-h-7.5 min-w-0 items-start gap-1.75 border-b border-seam pb-0.5 text-ui-sm text-muted tabular-nums">
      <span className="flex h-7 shrink-0 items-center"><StatusMark tone={tone} still /></span>
      <span className="min-w-0 py-1 leading-5 break-words">
        <span>{text}</span>
        <span aria-hidden className="mx-1.75 text-icon-faint">/</span>
        <time dateTime={at} className="whitespace-nowrap text-icon-faint">{clockTime(at)}</time>
      </span>
      {actions && <span className="ml-auto flex h-7 shrink-0 items-center gap-0.5">{actions}</span>}
    </div>
  )
}

const onHover = 'opacity-0 transition-opacity duration-hover group-focus-within/assistant:opacity-100 group-hover/assistant:opacity-100 coarse:opacity-100 motion-reduce:transition-none'

/** An agent's prose. While it streams, a caret in the working colour ends it; `actions` show on hover and focus. */
export function AssistantRow({ outcome, actions, streaming = false, children }: { outcome?: React.ReactNode; actions?: React.ReactNode; streaming?: boolean; children: React.ReactNode }) {
  return (
    <div data-slot="assistant-row" data-streaming={streaming || undefined} className="group/assistant flex flex-col gap-1">
      {children}
      {outcome && <div className="mt-1.5">{outcome}</div>}
      {actions && <div className={cn('flex h-6 items-center gap-2 text-ui-sm text-icon-faint tabular-nums coarse:h-11', onHover)}>{actions}</div>}
    </div>
  )
}

export const toolIcon: Record<string, LucideIcon> = {
  read: FileText,
  edit: Pencil,
  delete: Trash2,
  move: ArrowRightLeft,
  search: Search,
  execute: SquareTerminal,
  bash: SquareTerminal,
  think: Brain,
  fetch: Globe,
  subagent: Bot,
  plan: ListTodo,
}

export function duration(ms: number | undefined): string | undefined {
  if (ms === undefined) return undefined
  if (ms < 1000) return `${Math.max(0, Math.round(ms))} ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`
  return `${Math.floor(ms / 60_000)}m ${Math.round((ms % 60_000) / 1000)}s`
}

export function WorkGroup({
  summary,
  trailing,
  expanded,
  controls,
  wrap,
  opensUp,
  className,
  onToggle,
}: {
  summary: React.ReactNode
  trailing?: React.ReactNode
  expanded: boolean
  controls?: string
  wrap?: boolean
  /** The panel sits above the row, so the row stays put as it opens; the arrow follows the summary, whose own mark leads. */
  opensUp?: boolean
  className?: string
  onToggle: () => void
}) {
  return (
    <button
      type="button"
      data-slot="work-group"
      aria-expanded={expanded}
      aria-controls={controls}
      onClick={onToggle}
      className={cn(
        focusRingInset,
        'flex w-full min-w-0 items-center gap-2 rounded-control text-left text-ui-sm text-muted hover:text-text',
        wrap ? 'min-h-6 py-0.5 coarse:min-h-11' : 'h-6 coarse:h-11',
        className,
      )}
    >
      {!opensUp && <ChevronRight className={cn('size-3.5 shrink-0 transition-transform duration-200 ease-standard motion-reduce:transition-none', expanded && 'rotate-90')} />}
      <span className={cn('min-w-0', !opensUp && 'flex-1', wrap ? 'break-words' : 'truncate')}>{summary}</span>
      {opensUp && <ChevronUp className={cn('size-3.5 shrink-0 transition-transform duration-200 ease-standard motion-reduce:transition-none', expanded && 'rotate-180')} />}
      {trailing !== undefined && <span className="shrink-0 tabular-nums">{trailing}</span>}
    </button>
  )
}

export function AgentCard({
  dot,
  label,
  type,
  meta,
  progress,
  current,
  expanded,
  accessibleName,
  onOpen,
}: {
  dot: React.ReactNode
  label: string
  type?: string
  meta?: React.ReactNode
  progress: React.ReactNode
  current: boolean
  expanded?: boolean
  accessibleName: string
  onOpen: () => void
}) {
  const progressID = useId()
  const fold = expanded !== undefined
  return (
    <button
      type="button"
      data-slot="agent-card"
      aria-label={accessibleName}
      aria-describedby={progressID}
      aria-current={current || undefined}
      aria-expanded={expanded}
      onClick={onOpen}
      // Chromium 130, in the desktop app's Electron 33, gives a button align-items: flex-start: each line would take its text's width and never truncate.
      // A fold row sits in its own clipped box, so it keeps its focus ring and hover inside its edges.
      className={cn(
        'flex min-h-12 w-full min-w-0 flex-col items-stretch justify-center gap-0.5 px-3 py-1.5 text-left text-ui-sm coarse:min-h-14',
        fold
          ? cn(focusRingInset, 'rounded-control hover:bg-hover')
          : cn(focusRing, 'rounded-card bg-canvas shadow-card transition-shadow duration-hover ease-hover hover:shadow-card-hover motion-reduce:transition-none'),
        current && 'bg-selection',
      )}
    >
      <span className="flex min-w-0 items-center gap-2">
        {dot}
        <span className="min-w-0 truncate text-ui font-medium text-text">{label}</span>
        {type && <span className="hidden shrink-0 text-muted sm:inline">{type}</span>}
        <span className="ml-auto flex shrink-0 items-center gap-2 text-muted tabular-nums">
          {meta}
          {!fold && <span className="text-text">Open</span>}
        </span>
      </span>
      <span id={progressID} className="min-w-0 truncate pl-5.5 text-muted">{progress}</span>
    </button>
  )
}

export function AgentEntry({ dot, label, state, current, onOpen }: { dot: React.ReactNode; label: string; state: React.ReactNode; current?: boolean; onOpen: () => void }) {
  return (
    <button
      type="button"
      data-slot="agent-entry"
      aria-current={current || undefined}
      onClick={onOpen}
      className={cn(focusRingInset, 'flex h-6 w-full min-w-0 items-center gap-2 rounded-control pr-2 pl-6 text-left text-ui-sm text-muted hover:bg-hover hover:text-text coarse:h-11', current && 'bg-selection')}
    >
      {dot}
      <span className="min-w-0 flex-1 truncate">{label}</span>
      <span className="flex shrink-0 items-center gap-2 tabular-nums">{state}</span>
    </button>
  )
}

/** The thinking indicator while Working: the 16px mark, then the word with the live shimmer. */
export function LiveActivityRow({ tone, children }: { tone: Tone; children: string }) {
  const working = tone === 'working'
  return (
    <div data-slot="live-row" data-tone={tone} className="flex h-7 min-w-0 items-center gap-2 text-ui-sm">
      <StatusMark tone={tone} size={16} />
      {working ? <Shimmer text={children} className="min-w-0 truncate" /> : <span className={cn('min-w-0 truncate', tone === 'needs-you' ? 'font-medium text-state-needs-you' : 'text-muted')}>{children}</span>}
    </div>
  )
}

export function EventRow({
  tone = 'neutral',
  still,
  trailing,
  detail,
  full,
  children,
}: {
  tone?: NoticeTone
  still?: boolean
  trailing?: React.ReactNode
  detail?: React.ReactNode
  /** Shows the whole detail, which a failure's reason needs. */
  full?: boolean
  children: React.ReactNode
}) {
  return (
    <div data-slot="event-row" className="flex min-w-0 flex-col text-ui-sm text-muted">
      <div className="flex min-h-7 min-w-0 items-center gap-2">
        {tone === 'warning' ? <TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" /> : <StatusMark tone={tone} still={still} />}
        <span className={cn('min-w-0 flex-1 break-words', tone !== 'neutral' && 'text-text')}>{children}</span>
        {trailing !== undefined && <span className="shrink-0 pl-2 text-icon-faint tabular-nums">{trailing}</span>}
      </div>
      {detail && <div className={cn('pl-5.5 break-words', !full && 'line-clamp-4 max-h-[4lh]', typeof detail === 'string' && 'whitespace-pre-wrap')}>{detail}</div>}
    </div>
  )
}
