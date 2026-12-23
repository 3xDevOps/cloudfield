import { useMemo } from 'react'
import { CloudOff, Server } from '@/components/icons'
import { clockTime } from '@/lib/format'
import type { Run } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { placementOf, type Placement } from '@/store/machines'

export function usePlacement(run: Pick<Run, 'machine' | 'status'>): Placement | undefined {
  const machines = useStore((s) => s.machines)
  const main = useStore((s) => s.mainServerName)
  return useMemo(() => placementOf(run, machines, main), [run, machines, main])
}

/** "big-1", or why it does not answer: "big-1 is unreachable since 14:05". */
export function placementText({ name, state, since }: Placement): string {
  if (state === 'unreachable') return `${name} is unreachable${since ? ` since ${clockTime(since)}` : ''}`
  return state === 'lost' ? `${name} is gone` : name
}

/** The machine a session is on, small, beside its other facts; `mark` leaves its name to the tooltip. Nothing on a server with no joined machine. */
export function MachineLabel({ run, mark = false, className }: { run: Pick<Run, 'machine' | 'status'>; mark?: boolean; className?: string }) {
  const placement = usePlacement(run)
  if (!placement) return null
  const away = placement.state === 'unreachable' || placement.state === 'lost'
  const Icon = away ? CloudOff : Server
  const text = `Machine: ${placementText(placement)}`
  return (
    <span data-slot="machine-label" title={text} className={cn('inline-flex max-w-40 min-w-0 items-center gap-1', className, away && 'text-state-warning')}>
      <Icon aria-hidden className="size-3 shrink-0" />
      <span className="sr-only">{text}</span>
      {!mark && <span aria-hidden className="truncate">{placement.name}</span>}
    </span>
  )
}
