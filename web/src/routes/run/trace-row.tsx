import { createContext, memo, useContext } from 'react'
import type * as React from 'react'
import {
  Bot,
  ChevronRight,
  MessageCircleQuestion,
  MessageSquare,
  Play,
  Snail,
  TriangleAlert,
  Users,
  Wrench,
  type LucideIcon,
} from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Badge } from '@/components/ui/badge'
import { CountBadge } from '@/components/ui/count-badge'
import { IconTile } from '@/components/ui/icon-tile'
import { StatusMark, type Tone } from '@/components/ui/status-dot'
import { toolIcon } from '@/components/ui/timeline'
import { Tooltip } from '@/components/ui/tooltip'
import { formatDuration } from '@/lib/format'
import { chevronTurn, cn, focusRingInset } from '@/lib/utils'
import { quietDuration } from '@/store/session-rows'
import type { Span, SpanKind, SpanStatus } from '@/store/trace'
import { axisAt, type Axis } from '@/store/trace-axis'
import { barSegments, type SegmentTone, type TraceRow } from '@/store/trace-rows'

/** The live clock, as server time and its place on the axis; only running rows read it. */
export const TraceClock = createContext({ now: 0, nowA: 0 })

export interface TraceGeometry {
  axis: Axis
  /** Axis time at the track's left edge. */
  origin: number
  /** Pixels per axis millisecond. */
  scale: number
  track: number
  pane: number
  wide: boolean
}

export const kindLabel: Record<SpanKind, string> = {
  run: 'Session',
  turn: 'Turn',
  agent: 'Subagent',
  tool: 'Tool call',
  wait: 'Waiting for you',
  notice: 'Error',
  workers: 'Subsessions',
  worker: 'Subsession',
}

export const statusLabel: Record<SpanStatus, string> = {
  running: 'Running',
  done: 'Done',
  failed: 'Failed',
  stopped: 'Stopped',
  waiting: 'Needs you',
}

export const statusTone: Record<SpanStatus, Tone> = {
  running: 'working',
  done: 'done',
  failed: 'failed',
  stopped: 'paused',
  waiting: 'needs-you',
}

const kindIcon: Partial<Record<SpanKind, LucideIcon>> = {
  run: Play,
  turn: MessageSquare,
  agent: Bot,
  wait: MessageCircleQuestion,
  notice: TriangleAlert,
  workers: Users,
  worker: Bot,
}

/** A span's kind: its agent's logo on the session and a subsession, otherwise the kind's or the tool's icon. */
export function SpanGlyph({ span }: { span: Span }) {
  if (span.harness) return <AgentGlyph agent={span.harness} />
  const Icon = kindIcon[span.kind] ?? toolIcon[span.tool?.toLowerCase() ?? ''] ?? Wrench
  return <Icon aria-hidden />
}

/** The span's length so far: "6.9s", "instant" under 50ms, or nothing for a marker. */
export function spanDuration(span: Span, now: number): string {
  if (span.kind === 'notice') return ''
  const ms = (span.end ?? Math.max(now, span.start)) - span.start
  return span.end !== null && ms < quietDuration ? 'instant' : formatDuration(ms)
}

const leafTone: Record<SpanStatus, string> = {
  running: 'working',
  done: 'step',
  failed: 'failed',
  stopped: 'paused',
  waiting: 'needs-you',
}

function barTone(span: Span): string {
  if (span.kind === 'wait') return 'needs-you'
  if (span.kind === 'run') return 'group'
  if (span.children.length > 0) return span.status === 'failed' ? 'failed' : 'group'
  return span.kind === 'worker' && span.status === 'done' ? 'done' : leafTone[span.status]
}

const segmentClass: Record<SegmentTone, string> = {
  model: 'bg-text/(--tone-soft)',
  tool: 'bg-accent/50',
  overlap: 'bg-accent/75',
  dense: 'bg-accent',
  failed: 'bg-state-failed',
  wait: 'bg-state-needs-you',
}

/** Where an axis time sits in the track, as CSS: zoom and scale steps glide through the list's variables. */
export function trackX(a: number | null): string {
  return `calc((${a ?? 'var(--trace-now)'} - var(--trace-origin)) * var(--trace-scale) * 1px)`
}

function placed(axis: Axis, from: number, to: number | null): React.CSSProperties {
  const a0 = axisAt(axis, from)
  const a1 = to === null ? 'var(--trace-now)' : axisAt(axis, to)
  // An instant at the track's end keeps its 2px mark inside the clipped track.
  return { left: `min(${trackX(a0)}, calc(100% - 2px))`, width: `max(2px, calc((${a1} - ${a0}) * var(--trace-scale) * 1px))` }
}

function Bar({ span, axis }: { span: Span; axis: Axis }) {
  const tone = barTone(span)
  return (
    <>
      <span aria-hidden data-bar data-tone={tone} className={cn('trace-bar absolute inset-y-0 rounded-[4px] forced-colors:outline-1 forced-colors:-outline-offset-1 forced-colors:outline-solid', tone === 'working' && 'trace-live')} style={placed(axis, span.start, span.end)} />
      {span.lane?.map((segment, i) => (
        <span
          key={i}
          aria-hidden
          className={cn('absolute inset-y-px rounded-[2px]', laneClass[segment.tone] ?? 'bg-text/(--tone-soft)')}
          style={placed(axis, segment.from, segment.to)}
        />
      ))}
      {span.children.length > 0 && span.kind !== 'run' && barSegments(span).map((segment, i) => (
        <span
          key={i}
          aria-hidden
          className={cn('absolute top-1/2 h-1.5 -translate-y-1/2 rounded-[2px]', segmentClass[segment.tone])}
          style={placed(axis, segment.from, segment.to)}
        />
      ))}
    </>
  )
}

const laneClass: Partial<Record<Tone, string>> = {
  working: 'bg-state-working-soft',
  waiting: 'bg-text/(--tone-soft)',
  ended: 'bg-text/(--tone-soft)',
  'needs-you': 'bg-state-needs-you-soft',
  review: 'bg-accent-soft',
  failed: 'bg-state-failed-soft',
  interrupted: 'bg-state-failed-soft',
  done: 'bg-state-done-soft',
  paused: 'bg-state-paused-soft',
}

const labelGap = 6

/** The duration after the bar; near the track's end it slides back by its own width, over the bar's end. A bar that
 * starts past the track's end, as a zoom leaves the later ones, gets none; the pixel spares a bar at the very end. */
function EndLabel({ span, geometry, slowest, end, text }: { span: Span; geometry: TraceGeometry; slowest: boolean; end: number; text: string }) {
  const { axis, origin, scale, track } = geometry
  if ((axisAt(axis, span.start) - origin) * scale > track + 1) return null
  const at = trackX(span.end === null ? null : end)
  return (
    <span
      className={cn(
        'absolute top-1/2 flex items-center gap-1.5 text-ui-sm whitespace-nowrap tabular-nums',
        span.status === 'failed' ? 'text-state-failed' : 'text-muted group-data-selected/row:text-text',
      )}
      style={{ left: `calc(${at} + ${labelGap}px)`, translate: `min(0px, calc(${track}px - ${at} - ${labelGap + 2}px - 100%)) -50%` }}
    >
      {text}
      {slowest && <Badge>Slowest</Badge>}
    </span>
  )
}

function LiveEndLabel({ span, geometry }: { span: Span; geometry: TraceGeometry }) {
  const { now, nowA } = useContext(TraceClock)
  return <EndLabel span={span} geometry={geometry} slowest={false} end={nowA} text={spanDuration(span, now)} />
}

function Duration({ span }: { span: Span }) {
  const { now } = useContext(TraceClock)
  return <>{spanDuration(span, now)}</>
}

const maxIndentLevel = 6

function Trailing({ row }: { row: TraceRow }) {
  const { span } = row
  if (row.expanded === false && span.size > 0) return <CountBadge aria-hidden>+{span.size}</CountBadge>
  if (span.status === 'waiting') return <StatusMark tone="needs-you" />
  if (span.status === 'failed') return <StatusMark tone="failed" />
  if (span.status === 'running' && span.children.length === 0) return <StatusMark tone="working" />
  return null
}

interface RowProps {
  row: TraceRow
  geometry: TraceGeometry
  active: boolean
  selected: boolean
  slowest: boolean
  fresh: boolean
  onActivate: (row: TraceRow) => void
  onToggle: (row: TraceRow) => void
  register: (key: string, element: HTMLElement | null) => void
}

function RowLabel({ row, wide }: { row: TraceRow; wide: boolean }) {
  const { span } = row
  return (
    <>
      {row.expanded === undefined ? (
        <span aria-hidden className="w-4.5 shrink-0" />
      ) : (
        <span aria-hidden data-chevron className="flex h-5.5 w-4.5 shrink-0 items-center justify-center rounded-chip text-icon-faint hover:bg-hover hover:text-text">
          <ChevronRight className={cn('size-3.5', chevronTurn, row.expanded && 'rotate-90')} />
        </span>
      )}
      <IconTile aria-hidden className="size-5 rounded-chip [&_svg]:size-3">
        <SpanGlyph span={span} />
      </IconTile>
      <span className={cn('min-w-0 truncate text-ui text-text group-data-selected/row:font-medium', (span.children.length > 0 || row.surfaced) && 'font-medium')}>{span.label}</span>
      {wide && span.sub && <span className="max-w-[30%] shrink-0 truncate text-ui-sm text-muted group-data-selected/row:text-text">{span.sub}</span>}
    </>
  )
}

function sameRow(a: RowProps, b: RowProps): boolean {
  return a.row.key === b.row.key && a.row.span === b.row.span && a.row.expanded === b.row.expanded && a.row.level === b.row.level &&
    a.row.posinset === b.row.posinset && a.row.setsize === b.row.setsize && a.geometry === b.geometry && a.active === b.active &&
    a.selected === b.selected && a.slowest === b.slowest && a.fresh === b.fresh && a.onActivate === b.onActivate &&
    a.onToggle === b.onToggle && a.register === b.register
}

export const TraceRowItem = memo(function TraceRowItem({ row, geometry, active, selected, slowest, fresh, onActivate, onToggle, register }: RowProps) {
  const { span } = row
  const { wide, axis, pane, track } = geometry
  const duration = span.end === null ? undefined : spanDuration(span, 0)
  const pad = (Math.min(row.level, maxIndentLevel) - 1) * (wide ? 14 : 10) + (wide ? 8 : 6)
  return (
    <div
      ref={(element) => register(row.key, element)}
      role="treeitem"
      aria-level={row.level}
      aria-posinset={row.posinset}
      aria-setsize={row.setsize}
      aria-expanded={row.expanded}
      aria-selected={selected}
      aria-label={[span.label, kindLabel[span.kind], statusLabel[span.status], duration, slowest && 'slowest'].filter(Boolean).join(', ')}
      tabIndex={active ? 0 : -1}
      data-key={row.key}
      data-selected={selected ? '' : undefined}
      onClick={(event) => {
        if (event.target instanceof Element && event.target.closest('[data-chevron]')) onToggle(row)
        else onActivate(row)
      }}
      className={cn(
        focusRingInset,
        'group/row relative flex h-7.5 cursor-default hover:bg-hover data-selected:bg-selection coarse:h-11',
        fresh && 'animate-entrance motion-reduce:animate-none',
      )}
    >
      <div className="flex h-full min-w-0 shrink-0 items-center gap-1.5 pr-3" style={{ width: pane, paddingLeft: pad }}>
        <RowLabel row={row} wide={wide} />
        <span className="ml-auto flex shrink-0 items-center gap-1.5 pl-1.5">
          <Trailing row={row} />
          {!wide && slowest && (
            <Tooltip content="Slowest">
              <Snail aria-hidden className="size-3.5 text-icon-faint" />
            </Tooltip>
          )}
          {!wide && span.kind !== 'notice' && (
            <span className={cn('min-w-11 text-right text-ui-sm tabular-nums', span.status === 'failed' ? 'text-state-failed' : 'text-muted')}>
              {duration ?? <Duration span={span} />}
            </span>
          )}
        </span>
      </div>
      <div className="absolute inset-y-0 overflow-hidden" style={{ left: pane, width: track }}>
        <div className="absolute inset-x-0 top-1/2 h-3.5 -translate-y-1/2">
          <Bar span={span} axis={axis} />
        </div>
        {wide && span.laneError && (
          <span className="absolute inset-y-0 left-1.5 flex max-w-[60%] items-center text-ui-sm text-state-failed">
            <span className="truncate">Status history not read: {span.laneError}</span>
          </span>
        )}
        {wide && span.kind !== 'notice' && (duration === undefined
          ? <LiveEndLabel span={span} geometry={geometry} />
          : <EndLabel span={span} geometry={geometry} slowest={slowest} end={axisAt(axis, span.end!)} text={duration} />)}
      </div>
    </div>
  )
}, sameRow)
