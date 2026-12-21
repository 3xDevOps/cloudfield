import { cn } from '@/lib/utils'
import type { Point } from '@/routes/insights/system/model'

export function Sparkline({ points, max, className }: { points: Point[]; max?: number; className?: string }) {
  if (points.length < 2) return <span aria-hidden className={cn('flex items-end', className)}><span className="w-full border-t border-dashed border-seam" /></span>
  const top = max ?? Math.max(...points.map((p) => p.v))
  const from = points[0]!.t
  const span = points.at(-1)!.t - from || 1
  const xy = points.map((p) => [((p.t - from) / span) * 100, 23 - (top > 0 ? Math.min(1, p.v / top) : 0) * 21] as const)
  const line = xy.map(([x, y]) => `${x.toFixed(1)},${y.toFixed(1)}`).join(' ')
  const [, lastY] = xy.at(-1)!
  return (
    <span aria-hidden className={cn('relative block', className)}>
      <svg viewBox="0 0 100 24" preserveAspectRatio="none" className="absolute inset-0 size-full overflow-visible">
        <polygon points={`0,24 ${line} 100,24`} fill="currentColor" style={{ fillOpacity: 'var(--tone-soft)' }} />
        <polyline points={line} fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinejoin="round" vectorEffect="non-scaling-stroke" />
      </svg>
      <span className="absolute right-0 size-1.5 translate-x-1/2 -translate-y-1/2 rounded-full bg-current" style={{ top: `${(lastY / 24) * 100}%` }} />
    </span>
  )
}
