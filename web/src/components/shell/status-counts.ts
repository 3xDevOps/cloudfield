import type { NeedsYouID } from '@/lib/needs-you'
import { endedBadly, runLabel } from '@/lib/status'
import type { RunRow, SidebarGroup } from '@/store/selectors'

/** Where a session stands in the status pill. */
export type Standing = 'needs' | 'failed' | 'working' | 'done'

export interface StatusCounts {
  needs: number
  failed: number
  working: number
}

export interface Arrival {
  kind: 'needs' | 'failed' | 'finished'
  runId: string
  title: string
  /** What happened: Needs you, Failed or Finished. */
  words: string
}

export type Standings = Map<string, { standing: Standing; row: RunRow }>

/** A failure the viewer has not opened waits in Needs you; the pill also counts it as failed. */
export const failureKinds = new Set<string>(['failed', 'ended'] satisfies NeedsYouID[])

/** The rows the Needs you group counts: a session that asks itself, and each subsession that asks. */
export function waitingRows(groups: SidebarGroup[]): RunRow[] {
  return (groups.find((group) => group.key === 'needs-you')?.runs ?? []).flatMap((tree) => [
    ...(tree.needsYou ? [tree] : []),
    ...tree.children.filter((row) => row.needsYou),
  ])
}

/**
 * The pill's three numbers from the sidebar's groups: the Needs you tab's count (the Needs you group and the
 * Assistant's waiting cards), the failures among them, and the Working group.
 */
export function statusCounts(groups: SidebarGroup[], cards: number): StatusCounts {
  return {
    needs: (groups.find((group) => group.key === 'needs-you')?.count ?? 0) + cards,
    failed: waitingRows(groups).filter((row) => failureKinds.has(row.needsYou!)).length,
    working: groups.find((group) => group.key === 'working')?.count ?? 0,
  }
}

export function standingsOf(groups: SidebarGroup[]): Standings {
  const standings: Standings = new Map()
  for (const row of waitingRows(groups)) standings.set(row.run.id, { standing: failureKinds.has(row.needsYou!) ? 'failed' : 'needs', row })
  for (const group of groups) {
    if (group.key === 'needs-you') continue
    for (const tree of group.runs) standings.set(tree.run.id, { standing: group.key === 'working' ? 'working' : 'done', row: tree })
  }
  return standings
}

const urgency: Arrival['kind'][] = ['needs', 'failed', 'finished']

/** The most urgent session that started needing the viewer, failed or finished between two readings. */
export function arrivalBetween(before: Standings, after: Standings): Arrival | undefined {
  const found: Arrival[] = []
  for (const [runId, { standing, row }] of after) {
    const was = before.get(runId)?.standing
    const title = runLabel(row.run)
    if (standing === 'needs' && was !== 'needs') found.push({ kind: 'needs', runId, title, words: 'Needs you' })
    else if (standing === 'failed' && was !== 'failed') found.push({ kind: 'failed', runId, title, words: 'Failed' })
    else if (standing === 'done' && was === 'working' && !endedBadly(row.state)) found.push({ kind: 'finished', runId, title, words: 'Finished' })
  }
  return found.sort((a, b) => urgency.indexOf(a.kind) - urgency.indexOf(b.kind))[0]
}

const one = { needs: 'needs you', failed: 'failed', working: 'working' }
const many = { needs: 'need you', failed: 'failed', working: 'working' }

/** Each non-zero count with its words, most urgent first: 2 "need you", 1 "failed", 3 "working". */
export function countWords(counts: StatusCounts): { key: keyof StatusCounts; count: number; noun: string }[] {
  return (['needs', 'failed', 'working'] as const)
    .filter((key) => counts[key] > 0)
    .map((key) => ({ key, count: counts[key], noun: counts[key] === 1 ? one[key] : many[key] }))
}
