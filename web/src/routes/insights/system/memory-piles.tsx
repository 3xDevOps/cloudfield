import { Button } from '@/components/ui/button'
import { Tooltip } from '@/components/ui/tooltip'
import { formatBytes } from '@/lib/format'
import type { SystemContainer } from '@/lib/types'
import { cn, focusRing } from '@/lib/utils'
import { Swatch } from '@/routes/insights/activity-chart'
import { plural } from '@/routes/insights/model'
import { containerKey, dotFit, dotGap, limitShare, nearLimit, type MemoryPile } from '@/routes/insights/system/model'
import { useNames } from '@/routes/insights/system/names'
import { PointTip, usePoints, useRunFacts } from '@/routes/insights/system/points'

const isNear = (c: SystemContainer) => nearLimit(limitShare(c, 'memory'))

/** Ranges are 128 MB doubled, so these figures are exact. */
export function pileLabel({ from, to }: Pick<MemoryPile, 'from' | 'to'>): string {
  const [low, high] = [from, to].map((bytes) => (bytes >= 1024 ** 3 ? [bytes / 1024 ** 3, 'GB'] : [bytes / 1024 ** 2, 'MB']))
  return `${low![0]}${from > 0 && low![1] !== high![1] ? ` ${low![1]}` : ''}-${high!.join(' ')}`
}

export const memoryUse = (c: SystemContainer) => (c.memory_limit_bytes > 0 ? `${formatBytes(c.memory_bytes)} of ${formatBytes(c.memory_limit_bytes)} limit` : formatBytes(c.memory_bytes))

/** One dot a sandbox, piled over the memory it uses. Only the largest sandbox sets the scale. */
export function MemoryPiles({ plot, width, piles, openOf, picked, onPick }: {
  plot: (node: HTMLDivElement | null) => void
  width: number
  piles: MemoryPile[]
  openOf: (c: SystemContainer) => (() => void) | undefined
  picked?: MemoryPile
  onPick: (pile: MemoryPile) => void
}) {
  const names = useNames()
  const facts = useRunFacts()
  const points = usePoints()
  const containers = piles.flatMap((p) => p.containers)
  // The dots' room; the plot keeps a line above it for a pile that does not fit.
  const height = containers.length > 24 ? 200 : 80
  const fit = dotFit(Math.max(...piles.map((p) => p.containers.length)), width / piles.length - 12, height)
  const drawn = piles.map(({ containers: all }) => {
    // A pile with no room for all of them keeps the ones near their limit, then the largest.
    const kept = new Set([...all].sort((a, b) => Number(isNear(b)) - Number(isNear(a)) || b.memory_bytes - a.memory_bytes).slice(0, fit.room))
    return all.filter((c) => kept.has(c))
  })
  const first = drawn.flat()[0]
  const total = containers.reduce((sum, c) => sum + c.memory_bytes, 0)
  return (
    <>
      <p className="flex flex-wrap items-baseline gap-x-2">
        <span className="text-stat tabular-nums">{formatBytes(total)}</span>
        <span className="text-ui text-muted">in use by {plural(containers.length, 'sandbox', 'sandboxes')}</span>
      </p>
      <div ref={plot} role="group" aria-label="Sandboxes by memory used" {...points} className="flex w-full min-w-0">
        {width > 0 && piles.map((pile, i) => {
          const label = pileLabel(pile)
          const count = pile.containers.length
          const over = count - drawn[i]!.length
          const pressed = picked === pile
          return (
            // The range button's click lands here too; on a touch screen so does a tap on the dots, too small to aim at. A tooltip's click bubbles here from outside.
            <div key={pile.from} onClick={(event) => count > 0 && event.currentTarget.contains(event.target as Node) && onPick(pile)} className={cn('flex min-w-0 flex-1 flex-col transition-opacity motion-reduce:transition-none', picked && !pressed && 'opacity-40')}>
              <div className="flex flex-wrap-reverse content-start justify-center border-b border-seam px-1.5 pb-1" style={{ height: height + 25, gap: dotGap }}>
                {drawn[i]!.map((c) => {
                  const name = names.container(c)
                  const open = openOf(c)
                  const warn = isNear(c)
                  const lines = [(c.owner_kind !== 'member' && facts(c.owner_id)) || [c.status, names.member(c.member_id)].filter(Boolean).join(' / '), memoryUse(c), warn && 'Near its limit']
                  return (
                    <Tooltip key={containerKey(c)} content={<PointTip name={name} lines={lines} />}>
                      <button
                        type="button"
                        data-point={containerKey(c)}
                        tabIndex={c === first ? 0 : -1}
                        aria-disabled={!open}
                        aria-label={[name, ...lines].filter(Boolean).join(', ')}
                        onClick={(event) => {
                          event.stopPropagation()
                          open?.()
                        }}
                        className={cn(focusRing, 'shrink-0 coarse:pointer-events-none hover:ring-2 hover:ring-text aria-disabled:cursor-default', warn ? 'rounded-xs bg-state-warning' : 'rounded-full bg-series-1/70')}
                        style={{ width: fit.size, height: fit.size }}
                      />
                    </Tooltip>
                  )
                })}
                {over > 0 && <span className="w-full text-center text-ui-xs whitespace-nowrap text-muted tabular-nums">+{over} more</span>}
              </div>
              <Button
                variant="ghost"
                size="sm"
                disabled={count === 0}
                aria-pressed={pressed}
                aria-label={`${label}, ${plural(count, 'sandbox', 'sandboxes')}`}
                className="mt-1 h-auto min-w-0 flex-col gap-0 px-0.5 py-1 font-normal"
              >
                <span className="text-ui-sm font-medium text-text tabular-nums">{count}</span>
                <span className="text-ui-xs whitespace-nowrap text-muted tabular-nums">{label}</span>
              </Button>
            </div>
          )
        })}
      </div>
      <ul aria-label="Key" className="flex flex-wrap gap-x-3 gap-y-1 text-ui-sm text-muted">
        <li className="flex items-center gap-1.5"><span aria-hidden className="size-2 rounded-full bg-series-1/70" />One sandbox, by the memory it uses</li>
        {containers.some(isNear) && <li className="flex items-center gap-1.5"><Swatch fill="bg-state-warning" />Near its limit (80% or more)</li>}
      </ul>
    </>
  )
}
