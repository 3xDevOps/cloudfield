import type * as React from 'react'
import { ResponsiveContainer, type TooltipContentProps } from 'recharts'
import { cn, surface } from '@/lib/utils'

export function ChartContainer({
  height,
  className,
  children,
  ...props
}: Omit<React.ComponentProps<'div'>, 'children'> & { height: number; children: React.ReactElement }) {
  return (
    <div
      data-slot="chart"
      className={cn(
        'w-full min-w-0 text-ui-xs tabular-nums',
        '[&_.recharts-cartesian-axis-tick_text]:fill-[var(--text-muted)] [&_.recharts-cartesian-grid_line]:stroke-seam [&_.recharts-cartesian-grid_line]:[stroke-dasharray:3_3]',
        '[&_.recharts-cartesian-axis-line]:stroke-seam [&_.recharts-cartesian-axis-tick-line]:stroke-seam',
        '[&_.recharts-sector]:outline-none [&_.recharts-surface]:outline-none',
        className,
      )}
      style={{ height }}
      {...props}
    >
      <ResponsiveContainer width="100%" height="100%">
        {children}
      </ResponsiveContainer>
    </div>
  )
}

export interface ChartSeries {
  name: string
  color: string
}

export function ChartTooltipContent({
  active,
  payload,
  label,
  formatLabel,
  formatValue,
}: Partial<TooltipContentProps<number, string>> & {
  formatLabel?: (label: number) => string
  formatValue: (value: number, name: string) => string
}) {
  if (!active || !payload?.length) return null
  return (
    <div className={cn(surface, 'min-w-36 px-3 py-2 text-ui-sm')}>
      {formatLabel && <p className="mb-1.5 border-b border-seam pb-1.5 font-medium tabular-nums">{formatLabel(Number(label))}</p>}
      <ul className="flex flex-col gap-1">
        {payload.map((item) => (
          <li key={String(item.dataKey)} className="flex items-center gap-2">
            {item.color && <span aria-hidden className="size-2 shrink-0 rounded-xs" style={{ background: item.color }} />}
            <span className="text-muted">{item.name}</span>
            <span className="ml-auto pl-3 font-medium tabular-nums">{formatValue(Number(item.value), String(item.name))}</span>
          </li>
        ))}
      </ul>
    </div>
  )
}

export function ChartLegend({ series }: { series: ChartSeries[] }) {
  return (
    <ul className="flex flex-wrap gap-x-3 gap-y-1 text-ui-sm text-muted">
      {series.map((s) => (
        <li key={s.name} className="flex items-center gap-1.5">
          <span aria-hidden className="size-2 rounded-xs" style={{ background: s.color }} />
          {s.name}
        </li>
      ))}
    </ul>
  )
}
