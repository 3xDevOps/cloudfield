import { useMemo } from 'react'
import { completable } from '@/lib/commands'
import { outcomeHeld, type StateContext } from '@/lib/needs-you'
import { useStore } from '@/store'
import { ownerFilterOf, useOwnerFilter, useStateContext } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'
import { byChange, ownedBy, runRows, type RunRow } from '@/store/selectors'

/** A finished session that waits for a person's decision, which Review lists: a subsession reports to its parent instead, and an archived one is out of the lists. */
export function awaitsDecision(run: RunRecord): boolean {
  return completable(run) && !(run.archived_at && isTerminal(run.status))
}

export interface ReviewQueue {
  /** Newest finished first. */
  ready: RunRow[]
  /** What a person put off with Review later, newest first. */
  later: RunRow[]
}

/** The sessions Review lists, in every workspace the viewer reaches, of `owner` when one is chosen. */
export function reviewQueue(ctx: StateContext, owner: string): ReviewQueue {
  const rows = runRows(ctx).filter((row) => awaitsDecision(row.run) && ownedBy(ctx, row.run, owner)).sort(byChange)
  return { ready: rows.filter((row) => row.run.review !== 'later'), later: rows.filter((row) => row.run.review === 'later') }
}

/** The sessions still working, which the empty Review names so a person knows what lands there next. */
export function stillWorking(ctx: StateContext, owner: string): RunRow[] {
  return runRows(ctx).filter((row) => row.group === 'working' && !outcomeHeld(row.run) && ownedBy(ctx, row.run, owner)).sort(byChange)
}

export function useReviewQueue(): ReviewQueue {
  const ctx = useStateContext()
  const owner = useOwnerFilter()
  return useMemo(() => reviewQueue(ctx, owner), [ctx, owner])
}

export function useStillWorking(): RunRow[] {
  const ctx = useStateContext()
  const owner = useOwnerFilter()
  return useMemo(() => stillWorking(ctx, owner), [ctx, owner])
}

/** The Review tab's count: what the page lists, read without presenting every session. */
export function useReviewCount(): number {
  return useStore((s) => {
    const owner = ownerFilterOf(s)
    let count = 0
    for (const run of Object.values(s.runs)) if (awaitsDecision(run) && ownedBy(s, run, owner)) count++
    return count
  })
}
