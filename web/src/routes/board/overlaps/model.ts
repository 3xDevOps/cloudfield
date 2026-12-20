import type { Event, FileDiffStat, OverlapPayload, OverlapPeer, Run } from '@/lib/types'
import { overlapFileCount } from '@/lib/types'
import { parsePatch } from '@/routes/diff/parse'
import { isTerminal, type RunRecord } from '@/store/runs'

/** A session's edit to a shared file; null when its size is not read yet. */
export type Edit = FileDiffStat | null

export interface SharedFile {
  path: string
  /** By session id, every live session that changes the file. */
  edits: Record<string, Edit>
  people: number
}

export interface OverlapGrid {
  /** Live sessions that share a file, owners together: the viewer's first. */
  sessions: RunRecord[]
  /** Each session's owner, after merges. */
  owners: Record<string, string>
  files: SharedFile[]
  /** Shared files the owner filter hides: only other people's sessions change them. */
  hidden: number
  /** Live sessions of the workspace the member can see. */
  live: number
  /** Sessions whose changed files are not read yet. */
  unread: string[]
  /** Pairs the server counts more shared files for than the client knows, as `[a, b]` with `a < b`. */
  short: [string, string][]
}

export interface GridInput {
  workspace: string
  runs: Record<string, RunRecord>
  overlaps: Record<string, OverlapPeer[]>
  /** A session's newest changed files; undefined until read. */
  changes: (runID: string) => FileDiffStat[] | undefined
  /** Every file a pair shares, by `pairKey`, once read. */
  pairFiles: Record<string, string[]>
  /** The owner a run counts as, after merges. */
  ownerOf: (run: RunRecord) => string
  viewer: string
  /** The owner filter: '' for everyone. */
  owner: string
  /** Narrows the grid to the files this session shares, itself first. */
  focus?: string
}

/** "a, b, and c". */
export const words = new Intl.ListFormat('en')

export const pairKey = (a: string, b: string) => (a < b ? `${a} ${b}` : `${b} ${a}`)

/**
 * The files more than one live session of `workspace` changes. Only sessions the
 * member can see count: a peer missing from `runs` is left out, as is one that ended
 * or belongs to another workspace.
 */
export function overlapGrid(input: GridInput): OverlapGrid {
  const live = (id: string) => {
    const run = input.runs[id]
    return run && run.workspace_id === input.workspace && !isTerminal(run.status) ? run : undefined
  }
  const byPath = new Map<string, Set<string>>()
  const short: [string, string][] = []
  const seen = new Set<string>()
  for (const [id, peers] of Object.entries(input.overlaps)) {
    if (!live(id)) continue
    for (const peer of peers) {
      if (!live(peer.run_id) || (input.focus && id !== input.focus && peer.run_id !== input.focus)) continue
      const key = pairKey(id, peer.run_id)
      if (seen.has(key)) continue
      seen.add(key)
      const mine = input.changes(id)
      const theirs = input.changes(peer.run_id)
      const known = new Set(input.pairFiles[key] ?? peer.files)
      if (mine && theirs) {
        const other = new Set(theirs.map((file) => file.path))
        for (const file of mine) if (other.has(file.path)) known.add(file.path)
      }
      if (!input.pairFiles[key] && known.size < overlapFileCount(peer)) short.push(id < peer.run_id ? [id, peer.run_id] : [peer.run_id, id])
      for (const path of known) {
        const runs = byPath.get(path) ?? new Set()
        runs.add(id).add(peer.run_id)
        byPath.set(path, runs)
      }
    }
  }
  const edit = (id: string, path: string): Edit => input.changes(id)?.find((file) => file.path === path) ?? null
  const all: SharedFile[] = [...byPath].map(([path, ids]) => ({
    path,
    edits: Object.fromEntries([...ids].map((id) => [id, edit(id, path)])),
    people: new Set([...ids].map((id) => input.ownerOf(input.runs[id]))).size,
  }))
  const files = all.filter((file) => !input.owner || Object.keys(file.edits).some((id) => input.ownerOf(input.runs[id]) === input.owner))
  files.sort((a, b) => Object.keys(b.edits).length - Object.keys(a.edits).length || b.people - a.people || a.path.localeCompare(b.path))
  const ids = new Set(files.flatMap((file) => Object.keys(file.edits)))
  const owners = (run: RunRecord) => (run.id === input.focus ? 0 : input.ownerOf(run) === input.viewer ? 1 : 2)
  const sessions = [...ids].map((id) => input.runs[id]).sort((a, b) =>
    owners(a) - owners(b) || input.ownerOf(a).localeCompare(input.ownerOf(b)) || a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id))
  return {
    sessions,
    owners: Object.fromEntries(sessions.map((run) => [run.id, input.ownerOf(run)])),
    files,
    hidden: all.length - files.length,
    live: Object.keys(input.runs).filter(live).length,
    unread: sessions.filter((run) => !input.changes(run.id)).map((run) => run.id),
    short,
  }
}

/** Whether two sessions' line numbers line up: true on the same base commit, false on different bases, undefined when unknown. */
export function sameBase(a: Pick<Run, 'base_commit' | 'base_branch'>, b: Pick<Run, 'base_commit' | 'base_branch'>): boolean | undefined {
  if (a.base_commit && b.base_commit) return a.base_commit === b.base_commit
  if (a.base_branch && b.base_branch && a.base_branch !== b.base_branch) return false
  return undefined
}

/** The base's lines a one-file patch removes, or inserts after (line 1 for the top of the file). */
export function touchedLines(patch: string): Set<number> {
  const lines = new Set<number>()
  for (const file of parsePatch(patch)) {
    let before = 0
    for (const line of file.lines) {
      if (line.kind === 'hunk') before = Math.max(0, Number(/^@@ -(\d+)/.exec(line.text)?.[1] ?? 1) - 1)
      else if (line.kind === 'del' && line.old !== undefined) lines.add(line.old)
      else if (line.kind === 'add') lines.add(Math.max(1, before))
      if (line.old !== undefined) before = line.old
    }
  }
  return lines
}

/** The base's lines two or more of `patches` change, in order. */
export function sharedLines(patches: string[]): number[] {
  const counts = new Map<number, number>()
  for (const patch of patches) for (const line of touchedLines(patch)) counts.set(line, (counts.get(line) ?? 0) + 1)
  return [...counts].filter(([, n]) => n > 1).map(([line]) => line).sort((a, b) => a - b)
}

export interface EndedOverlap {
  time: string
  runs: [string, string]
  files: string[]
}

/** The newest pair in `events` (oldest first) that stopped sharing files, among the sessions `visible` keeps. */
export function lastEnded(events: Pick<Event, 'run_id' | 'time' | 'payload'>[], visible: (runID: string) => boolean): EndedOverlap | undefined {
  const sets = new Map<string, Map<string, string[]>>()
  let ended: EndedOverlap | undefined
  for (const ev of events) {
    if (!ev.run_id) continue
    const now = new Map(((ev.payload as OverlapPayload).with ?? []).map((peer) => [peer.run_id, peer.files]))
    for (const [peer, files] of sets.get(ev.run_id) ?? []) {
      if (!now.has(peer) && visible(ev.run_id) && visible(peer)) ended = { time: ev.time, runs: [ev.run_id, peer], files }
    }
    sets.set(ev.run_id, now)
  }
  return ended
}
