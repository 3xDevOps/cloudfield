import { resolveMember } from '@/lib/member-name'
import type { NeedsYouID, StateContext } from '@/lib/needs-you'
import {
  endedBadly,
  groupLabel,
  groupOf,
  presentRun,
  stateLabel,
  turnEnded,
  type PresentationState,
  type RunGroup,
  type StateCause,
} from '@/lib/status'
import { extraRepoCount, repoLabel } from '@/lib/repos'
import { rootKey, runKey, runParents } from '@/routes/board/map-layout'
import type { Member, RunWait } from '@/lib/types'
import type { RootState } from '@/store'
import { isTerminal, type RunRecord } from '@/store/runs'

/** An empty workspace scopes nothing, as before hydration names one; an empty owner, a member id, filters nobody. */
export interface RunsInput {
  workspace: string
  owner: string
  ctx: StateContext
}

/** Whether `run` is `owner`'s, following merges; every run is when `owner` is empty. */
export function ownedBy(ctx: Pick<StateContext, 'members' | 'mergedInto'>, run: Pick<RunRecord, 'member_id'>, owner: string): boolean {
  return !owner || resolveMember(ctx, run.member_id).member?.id === owner
}

/** An owner is chosen and at least one session in scope is someone else's. */
export function hiddenByOwner(s: RunsInput): boolean {
  return Object.values(s.ctx.runs).some(
    (run) => (!s.workspace || run.workspace_id === s.workspace) && !ownedBy(s.ctx, run, s.owner),
  )
}

export interface RunRow {
  run: RunRecord
  state: PresentationState
  reason: string
  next?: string
  cause?: StateCause
  wait?: RunWait
  needsYou?: NeedsYouID
  ignoredWait?: boolean
  group: RunGroup
  /** When the row began what it shows: its wait when it needs the viewer, else its last status change. */
  since: string
  /** The Needs you sort key: `since`. */
  waitingSince: string
  owner?: Member
  workspaceName?: string
}

/** The runs under a tree's root, at any depth. */
export interface TreeSummary {
  /** Over `members` and the `unread` ones, which are all finished. */
  counts: { working: number; needsYou: number; waiting: number; ended: number; done: number; failed: number }
  members: RunRow[]
  /** The finished ones the server counts and the store has not read. */
  unread: number
}

export function childRunCount({ members, unread }: TreeSummary): number {
  return members.length + unread
}

export function childRunsText(summary: TreeSummary): string {
  const count = childRunCount(summary)
  return `${count} ${count === 1 ? 'subsession' : 'subsessions'}`
}

/** `children` are the members that need the viewer, which a folded tree still shows. */
export interface RunTree extends RunRow {
  children: RunRow[]
  /** The sidebar's finished subsessions, which it lists only on request. */
  settled?: RunRow[]
  /** Child runs of a run. */
  childRuns?: TreeSummary
}

interface RunGroups {
  'needs-you': RunTree[]
  working: RunTree[]
  review: RunTree[]
  finished: RunTree[]
}

export interface SidebarGroup {
  key: RunGroup
  label: string
  runs: RunTree[]
  count: number
}

export function stateContextOf(s: RootState, now: number): StateContext {
  return {
    viewerID: s.info?.member.id ?? null,
    viewerRole: s.info?.member.role ?? null,
    members: s.members,
    mergedInto: s.mergedInto,
    runs: s.runs,
    workspaces: s.workspaces,
    roomMessages: s.roomMessages,
    roomStatus: s.roomStatus,
    pausedRuns: s.pausedRuns,
    terminals: s.terminals,
    startingRuns: s.startingRuns,
    askItems: s.askItems,
    blockedItems: s.blockedItems,
    ignoredItems: s.ignoredItems,
    attentionCounts: s.attentionCounts,
    now,
  }
}

export function runRows(ctx: StateContext): RunRow[] {
  const rows: RunRow[] = []
  for (const run of Object.values(ctx.runs)) {
    // A live run can never be hidden.
    if (run.archived_at && isTerminal(run.status)) continue
    const shown = presentRun(run, ctx)
    const since = shown.needsYou?.since(run, ctx) ?? run.stateChangedAt
    rows.push({
      run,
      state: shown.state,
      reason: shown.reason,
      next: shown.next,
      cause: shown.cause,
      wait: shown.wait,
      needsYou: shown.needsYou?.id,
      ignoredWait: !shown.needsYou && (shown.state === 'waiting' || shown.state === 'disconnected' || shown.state === 'not-running') && Boolean(ctx.ignoredItems?.[run.id]?.length),
      group: groupOf(shown),
      since,
      waitingSince: since,
      owner: resolveMember(ctx, run.member_id).member,
    })
  }
  return rows
}

function childRunTree(root: RunRow, members: RunRow[]): RunTree {
  const children = members.filter((row) => row.needsYou)
  const left = root.run.subsessionsLeft ?? { finished: 0, failed: 0 }
  const counts = { working: 0, needsYou: 0, waiting: 0, ended: 0, done: left.finished - left.failed, failed: left.failed }
  for (const row of members) {
    if (row.ignoredWait) counts.waiting++
    else if (row.needsYou) counts.needsYou++
    else if (row.group === 'working') counts.working++
    else if (turnEnded(row)) counts.ended++
    else if (endedBadly(row.state)) counts.failed++
    else counts.done++
  }
  const waits = [root, ...children].filter((row) => row.needsYou)
  const pending = turnEnded(root) && counts.working + counts.waiting > 0
  return {
    ...root,
    group: children.length > 0 ? 'needs-you' : pending ? 'working' : root.group,
    ignoredWait: root.ignoredWait || (pending && counts.working === 0),
    waitingSince: waits.map((row) => row.waitingSince).sort()[0] ?? root.waitingSince,
    children,
    childRuns: { counts, members, unread: left.finished },
  }
}

/** A run and every run below it form one tree. */
export function runTrees(rows: RunRow[]): RunTree[] {
  const parents = runParents(rows)
  const byKey = new Map(rows.map((row) => [runKey(row), row]))
  const families = new Map<RunRow, RunRow[]>()
  for (const row of rows) {
    const root = byKey.get(rootKey(runKey(row), parents))!
    const family = families.get(root) ?? []
    families.set(root, family)
    if (root !== row) family.push(row)
  }
  const trees: RunTree[] = []
  for (const [root, members] of families) {
    trees.push(members.length > 0 || root.run.subsessionsLeft ? childRunTree(root, members) : { ...root, children: [] })
  }
  return trees
}

/** A subsession that finished with nothing left for a person: its result went to its parent, which still lists it. */
const settled = (row: RunRow) => row.group === 'finished' && !turnEnded(row) && !endedBadly(row.state)

/** `rows` without the settled subsessions whose parent is among them; one with sessions of its own stays, so they keep their place. */
export function withoutSettled<T extends RunRow>(rows: T[]): T[] {
  const parents = runParents(rows)
  const withChildren = new Set(parents.values())
  return rows.filter((row) => {
    const key = runKey(row)
    return !parents.has(key) || withChildren.has(key) || !settled(row)
  })
}

/** Every child run below `rootIDs`, nearest first. */
export function descendantRuns(runs: Record<string, RunRecord>, rootIDs: string[]): RunRecord[] {
  const below = new Map<string, RunRecord[]>()
  for (const run of Object.values(runs)) {
    if (!run.parent_run_id) continue
    const siblings = below.get(run.parent_run_id) ?? []
    siblings.push(run)
    below.set(run.parent_run_id, siblings)
  }
  const found: RunRecord[] = []
  const seen = new Set(rootIDs)
  for (let i = 0, frontier = [...rootIDs]; i < frontier.length; i++) {
    for (const child of (below.get(frontier[i]) ?? []).sort((a, b) => a.created_at.localeCompare(b.created_at))) {
      if (seen.has(child.id)) continue
      seen.add(child.id)
      found.push(child)
      frontier.push(child.id)
    }
  }
  return found
}

export const byWait = (a: RunRow, b: RunRow) =>
  a.waitingSince.localeCompare(b.waitingSince) || a.run.id.localeCompare(b.run.id)
export const byChange = (a: RunRow, b: RunRow) =>
  b.run.stateChangedAt.localeCompare(a.run.stateChangedAt) || a.run.id.localeCompare(b.run.id)
const failedFirst = (a: RunRow, b: RunRow) =>
  Number(endedBadly(b.state)) - Number(endedBadly(a.state)) || byChange(a, b)
const inGroup: Record<RunGroup, (a: RunRow, b: RunRow) => number> = {
  'needs-you': byWait,
  working: byChange,
  review: byChange,
  finished: failedFirst,
}
const groupOrder: RunGroup[] = ['needs-you', 'review', 'working', 'finished']

function located(row: RunRow, s: RunsInput): RunRow {
  const elsewhere = s.workspace && row.run.workspace_id !== s.workspace
  if (!elsewhere && extraRepoCount(row.run) === 0) return row
  const name = s.ctx.workspaces[row.run.workspace_id]?.name ?? row.run.workspace_id
  return { ...row, workspaceName: repoLabel(name, row.run) }
}

export function runGroups(s: RunsInput): RunGroups {
  const groups: RunGroups = { 'needs-you': [], working: [], review: [], finished: [] }
  for (const tree of runTrees(runRows(s.ctx))) {
    if (tree.group !== 'needs-you') {
      if (s.workspace && tree.run.workspace_id !== s.workspace) continue
      if (!ownedBy(s.ctx, tree.run, s.owner)) continue
    }
    groups[tree.group].push({
      ...(located(tree, s) as RunTree),
      children: tree.children.map((row) => located(row, s)),
    })
  }
  for (const key of groupOrder) groups[key].sort(inGroup[key])
  return groups
}

export function listedRuns(workspace: string, ctx: StateContext): RunRow[] {
  return runRows(ctx)
    .filter((row) => !workspace || row.run.workspace_id === workspace)
    .sort((a, b) => groupOrder.indexOf(a.group) - groupOrder.indexOf(b.group) || inGroup[a.group](a, b))
}

/** Compact lists need separators only when a quiet turn would otherwise look like a completed task. */
export function finishedGroups(runs: RunTree[], compact: boolean) {
  if (compact && !runs.some(turnEnded)) return null
  const failed: RunTree[] = [], review: RunTree[] = [], ended: RunTree[] = [], done: RunTree[] = []
  for (const row of runs) {
    if (row.group === 'review') review.push(row)
    else if (endedBadly(row.state)) failed.push(row)
    else if (turnEnded(row)) ended.push(row)
    else done.push(row)
  }
  return [
    { label: 'Failed', repeats: stateLabel.failed, runs: failed },
    { label: 'To review', repeats: stateLabel.ready, review: true, runs: review },
    { label: stateLabel.ended, repeats: stateLabel.ended, runs: ended },
    { label: 'Done', repeats: stateLabel.completed, runs: done },
  ].filter((group) => group.runs.length > 0)
}

/** `besides` counts what joins the runs in Needs you: merge proposals and mentions. */
export function sidebarGroups(s: RunsInput, besides = 0): SidebarGroup[] {
  const groups = runGroups(s)
  return groupOrder
    .filter((key) => groups[key].length > 0 || (key === 'needs-you' && besides > 0))
    .map((key) => ({
      key,
      label: key === 'working' && groups[key].some((tree) => tree.ignoredWait) ? 'Open sessions' : groupLabel[key],
      runs: groups[key].map((tree) => {
        if (!tree.childRuns) return tree
        const members = tree.childRuns.members
          .filter((row) => key === 'needs-you' || ownedBy(s.ctx, row.run, s.owner))
          .sort((a, b) => a.run.created_at.localeCompare(b.run.created_at) || a.run.id.localeCompare(b.run.id))
          .map((row) => located(row, s))
        return { ...tree, children: members.filter((row) => !settled(row)), settled: members.filter(settled) }
      }),
      count:
        key === 'needs-you'
          ? groups[key].reduce(
              (n, tree) => n + (tree.needsYou ? s.ctx.attentionCounts?.[tree.run.id] ?? 1 : 0) +
                tree.children.reduce((count, row) => count + (s.ctx.attentionCounts?.[row.run.id] ?? 1), 0),
              besides,
            )
          : groups[key].length,
    }))
}

export function needsYouByWorkspace(ctx: StateContext): Record<string, number> {
  const counts: Record<string, number> = {}
  for (const row of runRows(ctx)) {
    if (!row.needsYou) continue
    counts[row.run.workspace_id] = (counts[row.run.workspace_id] ?? 0) + 1
  }
  return counts
}
