import type * as React from 'react'
import { ChevronRight, ChevronsDownUp, ChevronsUpDown, CircleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Kbd } from '@/components/ui/kbd'
import { Shimmer } from '@/components/ui/shimmer'
import { Tooltip } from '@/components/ui/tooltip'
import { money } from '@/lib/format'
import { cn } from '@/lib/utils'
import { spanDuration, trackX } from '@/routes/run/trace-row'
import type { CostTotals, Span, TraceStats } from '@/store/trace'
import { axisAt, type Axis, type AxisMark } from '@/store/trace-axis'

/** Tree pane width and the gap right of the track, wide and narrow. */
export const treeWidth = 256
export const trackGap = 16
export const narrowGap = 10

const tokens = new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 })

/** Below this width a stats cell cuts off its label or figure. */
const minStat = 96

function Stat({ label, children, className, style }: { label: string; children: React.ReactNode; className?: string; style?: React.CSSProperties }) {
  return (
    <div className={cn('flex min-w-0 flex-col gap-0.75 border-l border-seam px-4', className)} style={style}>
      <dt className="truncate text-ui-sm text-muted">{label}</dt>
      <dd className="flex h-5.5 min-w-0 items-center text-prose font-medium text-text tabular-nums">
        {typeof children === 'string' ? <span className="truncate">{children}</span> : children}
      </dd>
    </div>
  )
}

export function TraceStatsStrip({
  root,
  stats,
  cost,
  costError,
  costCapped,
  partial,
  live,
  now,
  wide,
  width,
  onErrors,
}: {
  root: Span
  stats: TraceStats
  cost: CostTotals | undefined
  costError: string | null | undefined
  /** The status and cost history read stopped at its cap, so tokens and cost are floors. */
  costCapped: boolean
  /** Earlier history is not held, so counts are floors. */
  partial: boolean
  live: boolean
  now: number
  wide: boolean
  width: number
  onErrors: () => void
}) {
  const floor = partial ? '≥' : ''
  const cells: [string, React.ReactNode][] = [
    ['Duration', live ? <Shimmer text={spanDuration(root, now)} className="block w-fit max-w-full truncate" /> : spanDuration(root, now)],
    ['Turns', `${floor}${stats.turns}`],
    ['Tool calls', `${floor}${stats.tools}`],
  ]
  if (stats.subagents > 0) cells.push(['Subagents', `${floor}${stats.subagents}`])
  cells.push(['Errors', stats.errors.length > 0 ? (
    <Button
      variant="danger"
      size="header"
      // On touch it keeps the strip's line height and takes a 44px tall target from a pseudo-element.
      className="relative h-5.5 gap-1 rounded-full pr-1 pl-1.5 text-prose coarse:h-5.5 coarse:pr-1 coarse:pl-1.5 coarse:after:absolute coarse:after:inset-x-0 coarse:after:top-1/2 coarse:after:h-11 coarse:after:-translate-y-1/2"
      hint="Show the next failure"
      aria-label={`${floor}${stats.errors.length} ${stats.errors.length === 1 ? 'error' : 'errors'}, show the next failure`}
      onClick={onErrors}
    >
      <CircleAlert aria-hidden />
      {floor}{stats.errors.length}
      <ChevronRight aria-hidden className="size-3" />
    </Button>
  ) : `${floor}0`])
  if (costError) {
    cells.push(['Cost', <Tooltip content={costError}><span className="text-state-failed">Not read</span></Tooltip>])
  } else if (cost) {
    const costFloor = costCapped ? '≥' : ''
    cells.push(['Tokens', (
      <Tooltip content={`${tokens.format(cost.input)} in, ${tokens.format(cost.output)} out`}>
        <span>{costFloor}{tokens.format(cost.input + cost.output)}</span>
      </Tooltip>
    )])
    if (cost.cost > 0) cells.push(['Cost', `${costFloor}${money.format(cost.cost)}`])
  }
  const columns = !wide ? 3 : width === 0 || width >= cells.length * minStat ? cells.length : Math.ceil(cells.length / 2)
  // The last cell fills what is left of its row.
  const rest = columns - ((cells.length - 1) % columns)
  return (
    <dl className="grid shrink-0 gap-y-2.5 border-b border-seam py-3" style={{ gridTemplateColumns: `repeat(${columns}, minmax(0, 1fr))` }}>
      {cells.map(([label, value], i) => (
        <Stat key={label} label={label} className={cn(i % columns === 0 && 'border-l-0')} style={i === cells.length - 1 ? { gridColumn: `span ${rest}` } : undefined}>
          {value}
        </Stat>
      ))}
    </dl>
  )
}

/** The track's place in an overlay, in pixels: right of the span pane. */
function trackBox(pane: number, track: number): React.CSSProperties {
  return { left: pane, width: track }
}

export function TraceAxisHeader({
  marks,
  pane,
  track,
  shown,
  total,
  zoomed,
  onWholeRun,
  onExpand,
}: {
  marks: AxisMark[]
  pane: number
  track: number
  /** Spans in the list now and in the whole tree, the session's own row not counted. */
  shown: number
  total: number
  zoomed: boolean
  onWholeRun: () => void
  onExpand: (open: boolean) => void
}) {
  return (
    <div className="relative h-7.5 shrink-0 border-b border-seam">
      <div aria-hidden className="absolute inset-y-0 overflow-hidden" style={trackBox(pane, track)}>
        {marks.map((mark) => (
          <span
            key={`${mark.kind}:${mark.a}`}
            className={cn('absolute top-1/2 -translate-y-1/2 text-ui-xs whitespace-nowrap tabular-nums', mark.kind === 'tick' ? 'pl-1.5 text-muted' : 'pl-2.5 text-icon-faint')}
            style={{ left: trackX(mark.a) }}
          >
            {mark.label}
          </span>
        ))}
      </div>
      <div className="absolute inset-y-0 left-0 flex items-center gap-0.5 border-r border-seam bg-canvas pr-1.5 pl-4" style={{ width: pane }}>
        {zoomed ? (
          <Button variant="ghost" size="header" className="mr-auto -ml-2 text-ui-sm" onClick={onWholeRun}>
            Whole session
            <Kbd aria-hidden className="coarse:hidden">Esc</Kbd>
          </Button>
        ) : (
          <span className="mr-auto min-w-0 truncate text-ui-sm text-muted tabular-nums">{shown} of {total} spans</span>
        )}
        <Button variant="ghost" size="icon-sm" label="Expand all" onClick={() => onExpand(true)}>
          <ChevronsUpDown />
        </Button>
        <Button variant="ghost" size="icon-sm" label="Collapse all" onClick={() => onExpand(false)}>
          <ChevronsDownUp />
        </Button>
      </div>
    </div>
  )
}

/** One gridline layer behind every row, with each idle break as a band, history that is not loaded hatched, and the now line while live. */
export function TraceGrid({ marks, axis, pane, track, live }: { marks: AxisMark[]; axis: Axis; pane: number; track: number; live: boolean }) {
  return (
    <div aria-hidden className="pointer-events-none absolute inset-y-0 overflow-hidden" style={trackBox(pane, track)}>
      {marks.map((mark) => mark.kind === 'tick' && (
        <span key={mark.a} className="absolute inset-y-0 w-px bg-text/(--tone-wash)" style={{ left: trackX(mark.a) }} />
      ))}
      {axis.gaps.map((gap) => (
        <span
          key={gap.from}
          className={cn('absolute inset-y-0 border-x border-seam bg-chrome', gap.unknown && 'trace-unknown')}
          style={{ left: trackX(axisAt(axis, gap.from)), width: `calc(${axis.breakMs} * var(--trace-scale) * 1px)` }}
        />
      ))}
      {live && <span className="absolute inset-y-0 w-px bg-state-working/70" style={{ left: trackX(null) }} />}
    </div>
  )
}

/** Now's cap on the header's lower edge, above the rows; its line is in the grid behind them. */
export function TraceNowMarker({ pane, track }: { pane: number; track: number }) {
  return (
    <div aria-hidden data-testid="trace-now" className="pointer-events-none absolute inset-y-0 z-10 overflow-hidden" style={trackBox(pane, track)}>
      <span className="absolute top-6.75 size-1.5 -translate-x-[2.5px] rounded-full bg-state-working ring-2 ring-canvas" style={{ left: trackX(null) }} />
    </div>
  )
}
