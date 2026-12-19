import { BookMarked, ClipboardCheck, FileText, Network, ScrollText, SlidersHorizontal, TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import type { MemoryKind } from '@/lib/types'
import { cn } from '@/lib/utils'

const glyphs = {
  decision: ClipboardCheck, convention: BookMarked, gotcha: TriangleAlert,
  outcome: ScrollText, preference: SlidersHorizontal, file: FileText,
}
const series = { decision: 1, convention: 3, gotcha: 4, outcome: 7, preference: 5, file: 2 }

export type Node = {
  key: string
  label: string
  detail: string
  kind: MemoryKind | 'file'
  onSelect: () => void
  highlight?: boolean
}

// Mirror two columns around the hub. The chart and the keyboard controls
// share percentage coordinates, so labels don't shrink with the viewport.
function position(i: number, length: number) {
  const side = i % 2
  const rows = Math.ceil((length - side) / 2)
  const y = ((Math.floor(i / 2) + 0.5) * 100) / rows
  const x = y === 50 ? 18 : 19
  return { x: side ? 100 - x : x, y }
}

export function Constellation({ nodes, count, caption, title }: { nodes: Node[]; count: number; caption: string; title?: string }) {
  return (
    <div className={cn('@container relative isolate overflow-hidden rounded-panel border border-seam bg-chrome', nodes.length > 4 ? 'h-80' : 'h-56')}>
      <svg aria-hidden className="absolute inset-0 size-full" viewBox="0 0 100 100" preserveAspectRatio="none" fill="none">
        {[16, 31, 45].map((r) => (
          <ellipse key={r} cx="50" cy="50" rx={r} ry={r} stroke="var(--seam)" strokeDasharray="3 5" vectorEffect="non-scaling-stroke" />
        ))}
        {nodes.map((node, i) => {
          const { x, y } = position(i, nodes.length)
          return <path key={node.key} d={`M50 50 C ${x} 50, 50 ${y}, ${x} ${y}`} stroke={`var(--series-${series[node.kind]})`}
            strokeOpacity={node.highlight ? 1 : 0.6} strokeWidth={node.highlight ? 2.5 : 1.5} vectorEffect="non-scaling-stroke" />
        })}
      </svg>
      <div className="absolute top-1/2 left-1/2 flex min-h-16 w-[24%] max-w-36 -translate-1/2 flex-col items-center justify-center gap-0.5 rounded-panel border border-transparent bg-canvas px-1.5 py-2 text-center shadow-card ring-2 ring-seam">
        <Network aria-hidden className="size-4 text-muted" />
        {title && <span className="line-clamp-2 text-ui-sm font-medium wrap-anywhere">{title}</span>}
        <span className="text-ui-sm text-muted tabular-nums">{count.toLocaleString()} {caption}</span>
      </div>
      {nodes.map((node, i) => {
        const { x, y } = position(i, nodes.length)
        const Icon = glyphs[node.kind]
        return (
          <div key={node.key} className="absolute w-[32%] max-w-80 -translate-1/2" style={{ left: `${x}%`, top: `${y}%` }}>
            <Button variant="secondary" hint={node.label} aria-label={`${node.label}, ${node.detail}`}
              className={cn('h-auto min-h-16 w-full flex-col items-start gap-1 px-2 py-2 text-left whitespace-normal coarse:h-auto coarse:px-2 @md:flex-row @md:items-center @md:justify-start @md:gap-2 @md:px-3', node.highlight && 'border-accent bg-selection')}
              onClick={node.onSelect}>
              <Icon aria-hidden className="size-3.5 @md:size-4" style={{ color: `var(--series-${series[node.kind]})` }} />
              <span className="flex w-full min-w-0 flex-col gap-0.5">
                <span className="line-clamp-2 text-ui wrap-anywhere">{node.label}</span>
                <span className="flex items-center gap-1.5 text-ui-sm font-normal text-muted tabular-nums">
                  <span className="truncate">{node.detail}</span>
                </span>
              </span>
            </Button>
          </div>
        )
      })}
    </div>
  )
}
