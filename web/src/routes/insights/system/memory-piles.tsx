import { Button } from '@/components/ui/button'
import { Tooltip } from '@/components/ui/tooltip'
import { formatBytes } from '@/lib/format'
import { useElementSize } from '@/lib/hooks'
import type { SystemContainer } from '@/lib/types'
import { cn, focusRing } from '@/lib/utils'
import { Swatch } from '@/routes/insights/activity-chart'
import { plural } from '@/routes/insights/model'
import { containerKey, dotFit, dotGap, limitShare, memoryPiles, nearLimit, type MemoryPile } from '@/routes/insights/system/model'
import { useNames } from '@/routes/insights/system/names'
import { movePoint, PointTip, useRunFacts } from '@/routes/insights/system/points'

/** The dots' room; the plot keeps a line above it for a pile that does not fit. */
const plotHeight = 200
/** Room for a range's label, such as 512-768 MB. */
const pileWidth = 80

export function pileLabel({ from, to }: Pick<MemoryPile, 'from' | 'to'>): string {
  const [low, lowUnit] = formatBytes(from).split(' ')
  const [high, unit] = formatBytes(to).split(' ')
  const short = (n: string) => n.replace(/\.0$/, '')
  return `${short(low!)}${from > 0 && lowUnit !== unit ? ` ${lowUnit}` : ''}-${short(high!)} ${unit}`
}

export const memoryUse = (c: SystemContainer) => (c.memory_limit_bytes > 0 ? `${formatBytes(c.memory_bytes)} of ${formatBytes(c.memory_limit_bytes)} limit` : formatBytes(c.memory_bytes))

/** One dot a sandbox, piled over the memory it uses. Only the largest sandbox sets the scale. */
export function MemoryPiles({ containers, openOf, picked, onPick }: {
  containers: SystemContainer[]
  openOf: (c: SystemContainer) => (() => void) | undefined
  picked?: MemoryPile
  onPick: (pile: MemoryPile) => void
}) {
  const names = useNames()
  const facts = useRunFacts()
  const [ref, { width }] = useElementSize<HTMLDivElement>()
  const piles = memoryPiles(containers, Math.min(12, Math.max(1, Math.floor(width / pileWidth))))
  const fit = dotFit(Math.max(...piles.map((p) => p.containers.length)), width / piles.length - 12, plotHeight)
  const first = piles.find((p) => p.containers.length > 0)?.containers[0]
  const total = containers.reduce((sum, c) => sum + c.memory_bytes, 0)
  const near = containers.some((c) => nearLimit(limitShare(c, 'memory')))
  return (
    <>
      <p className="flex flex-wrap items-baseline gap-x-2">
        <span className="text-stat tabular-nums">{formatBytes(total)}</span>
        <span className="text-ui text-muted">in use by {plural(containers.length, 'sandbox', 'sandboxes')}</span>
      </p>
      <div ref={ref} role="group" aria-label="Sandboxes by memory used" onKeyDown={movePoint} className="flex w-full min-w-0">
        {width > 0 && piles.map((pile) => {
          const label = pileLabel(pile)
          const count = pile.containers.length
          const over = count - fit.room
          const dots = over > 0 ? pile.containers.slice(over) : pile.containers
          const pressed = picked?.from === pile.from
          return (
            <div key={pile.from} className={cn('flex min-w-0 flex-1 flex-col transition-opacity motion-reduce:transition-none', picked && !pressed && 'opacity-40')}>
              <div className="flex flex-wrap-reverse content-start justify-center border-b border-seam px-1.5 pb-1" style={{ height: plotHeight + 25, gap: dotGap }}>
                {dots.map((c) => {
                  const name = names.container(c)
                  const open = openOf(c)
                  const warn = nearLimit(limitShare(c, 'memory'))
                  const lines = [c.owner_kind === 'member' ? '' : facts(c.owner_id), memoryUse(c)]
                  return (
                    <Tooltip key={containerKey(c)} content={<PointTip name={name} lines={lines} />}>
                      <button
                        type="button"
                        data-point
                        tabIndex={c === first ? 0 : -1}
                        aria-disabled={!open}
                        aria-label={[name, ...lines].filter(Boolean).join(', ')}
                        onClick={open}
                        className={cn(focusRing, 'shrink-0 hover:ring-2 hover:ring-text aria-disabled:cursor-default', warn ? 'rounded-xs bg-state-warning' : 'rounded-full bg-series-1')}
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
                onClick={() => onPick(pile)}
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
        <li className="flex items-center gap-1.5"><span aria-hidden className="size-2 rounded-full bg-series-1" />One sandbox, by the memory it uses</li>
        {near && <li className="flex items-center gap-1.5"><Swatch fill="bg-state-warning" />At 80% or more of its own limit</li>}
      </ul>
    </>
  )
}
