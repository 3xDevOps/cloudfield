import type { Api } from '@/lib/api'
import { clockTime, message } from '@/lib/format'
import type { Event, FileDiffStat, GitBranchPayload, NotCurrent, Overlap, OverlapPeer, Run, RunDiffPayload, RunPatch } from '@/lib/types'
import type { RootStore } from '@/store'
import type { SliceCreator } from '@/store/slice'

/**
 * One `run.diff` event: the stat set of a run's worktree at the moment the
 * server took the snapshot. The patch text beside it is a diff against the
 * comparison the reader chose.
 */
export interface DiffSnapshot {
  time: string
  files: FileDiffStat[]
  truncated?: boolean
  /** The worktree's git tree at this snapshot; absent on a server that predates them. */
  tree?: string
  historyGap?: boolean
  snapshotError?: string
  /** Set when a snapshot failed: this entry has no files, and the one before it is out of date. */
  notCurrent?: NotCurrent
  leftOut?: RunDiffPayload['left_out']
}

export function diffSnapshot(time: string, p: RunDiffPayload): DiffSnapshot {
  return {
    time,
    files: p.files ?? [],
    truncated: p.truncated,
    tree: p.tree,
    historyGap: p.history_gap,
    snapshotError: p.snapshot_error,
    notCurrent: p.not_current,
    leftOut: p.left_out,
  }
}

export function notCurrentLine(state: NotCurrent, now?: number): string {
  return `Diff not current since ${clockTime(state.since, now)}: ${state.error}`
}

export function diffTotals(files: { additions: number; deletions: number }[] | undefined) {
  if (!files) return undefined
  let additions = 0
  let deletions = 0
  for (const file of files) {
    additions += file.additions
    deletions += file.deletions
  }
  return { additions, deletions }
}

/**
 * A point in a run a person recognises, which the Compare menu offers to diff
 * from: a message someone sent it, or a commit it made. `seq` is its place in
 * the event log; the diff starts at the last snapshot recorded before it.
 */
export type Anchor = { seq: number; time: string } & (
  | { kind: 'message'; text: string; actorID: string; via?: string }
  | { kind: 'commit'; commit: string }
)

/** The anchor an event makes, or undefined: an extra repo's branch and a new branch make none. */
export function anchorOf(ev: Pick<Event, 'seq' | 'time' | 'type' | 'actor_id' | 'payload'>): Anchor | undefined {
  if (ev.type === 'git.branch') {
    const p = ev.payload as GitBranchPayload
    return p.repo || !p.previous || !p.commit ? undefined : { kind: 'commit', seq: ev.seq, time: ev.time, commit: p.commit }
  }
  if (ev.type !== 'workspace.timeline') return undefined
  const p = (ev.payload ?? {}) as { kind?: string; message?: string; via?: string }
  const text = p.message?.trim()
  if (p.kind !== 'steer' || !text) return undefined
  return { kind: 'message', seq: ev.seq, time: ev.time, text, actorID: ev.actor_id, via: p.via }
}

/** How a sentence names an anchor: "the 2:42 PM message", "commit 1a2b3c4". */
export function anchorName(anchor: Anchor): string {
  return anchor.kind === 'commit' ? `commit ${anchor.commit.slice(0, 7)}` : `the ${clockTime(anchor.time)} message`
}

/**
 * What the Changes view diffs the run's current state against: its effective
 * base, the tree it was forked from, or the snapshot `tree` recorded before an
 * anchor, '' when the run had changed nothing by then.
 */
export type Comparison = { kind: 'all' } | { kind: 'start' } | { kind: 'since'; anchor: Anchor; tree: string }

/** The `from` tree the patch endpoint takes for `comparison`; '' for all changes. */
export function comparisonFrom(comparison: Comparison, forkTree: string): string {
  if (comparison.kind === 'start') return forkTree
  return comparison.kind === 'since' ? comparison.tree : ''
}

/** Review comments belong to the comparison they were written on: '' for all changes. */
export function comparisonScope(comparison: Comparison): string {
  if (comparison.kind === 'start') return 'start'
  return comparison.kind === 'since' && comparison.tree ? `since:${comparison.tree}` : ''
}

function mergeAnchors(known: Anchor[], incoming: Anchor[]): Anchor[] {
  const seen = new Set<number>()
  return [...known, ...incoming]
    .sort((a, b) => b.seq - a.seq)
    .filter((entry) => !seen.has(entry.seq) && seen.add(entry.seq))
}

/** What the Changes view knows about one run. */
export interface RunDiffState {
  /** The commit the all-changes patch is measured against, as the server last said. */
  base: string
  /** The tree of the commit the run forked from, which "since the run started" diffs against. */
  forkTree: string
  patch: string
  /**
   * The comparison the patch, and the status and error below, answer for:
   * '' for all changes, else the snapshot tree the patch starts at.
   */
  from: string
  truncated: boolean
  recorded: boolean
  /** Loaded, loading, or the message from the attempt that failed. */
  status: 'loading' | 'ready' | 'error'
  error?: string
  /**
   * Bumped by every snapshot. The patch is behind whenever this has moved
   * past `fetched`, which is what a counter buys over a stale flag: a
   * snapshot that lands while the request is in flight still shows up as a
   * gap when the answer arrives, instead of being written over.
   */
  revision: number
  /** Bumped by every snapshot of an extra repo of a multi-repo run, which `snapshots` never holds. */
  repoRevision: number
  /** The revision the patch, or the error, answers for; -1 before the first. */
  fetched: number
  /** Live snapshots with their file lists, newest first. */
  snapshots: DiffSnapshot[]
  /** When the newest snapshot that is current was taken, which dates the file list while the diff is not current. */
  verifiedAt?: string
  /** The messages and commits the Compare menu offers, newest first: history merged with live ones. */
  anchors: Anchor[]
  /** Set once the anchors' history has been read; `before` is the cursor of the next older page. */
  history?: { more: boolean; before?: number }
  historyError?: string
  /**
   * The newest `run.diff` in the run's history, read while this page has
   * seen none: `undefined` until answered, `null` when the run has none. Any
   * live snapshot is newer.
   */
  persisted?: DiffSnapshot | null
  persistedError?: string
  /** Per extra repo, what its newest `run.diff` left out, live or else read from history; absent until either answers. */
  repoLeftOut: Record<string, { files?: RunDiffPayload['left_out']; error?: string }>
}

export const initialDiff: RunDiffState = {
  base: '',
  forkTree: '',
  patch: '',
  from: '',
  truncated: false,
  recorded: false,
  status: 'loading',
  revision: 0,
  repoRevision: 0,
  fetched: -1,
  snapshots: [],
  anchors: [],
  repoLeftOut: {},
}

const maxSnapshots = 40

export interface DiffSlice {
  diffs: Record<string, RunDiffState>
  /** Runs whose Session changes bar is expanded. */
  changesOpen: Record<string, true>
  toggleChanges: (runID: string) => void
  overlaps: Record<string, OverlapPeer[]>
  /** Per run, the distinct files it shares with its peers; absent from a server that does not count them. */
  overlapFiles: Record<string, number>
  setDiff: (runID: string, patch: Partial<RunDiffState>) => void
  applyPatch: (patch: RunPatch, revision: number, from: string) => void
  applyAnchors: (runID: string, anchors: Anchor[], history?: { more: boolean; before?: number }) => void
  noteDiffSnapshot: (runID: string, snapshot: DiffSnapshot) => void
  noteRepoDiff: (runID: string, repo: string, leftOut: RunDiffPayload['left_out']) => void
  refreshDiff: (runID: string) => void
  setOverlaps: (overlaps: Overlap[]) => void
  applyOverlap: (runID: string, peers: OverlapPeer[], fileCount?: number) => void
}

export const createDiffSlice: SliceCreator<DiffSlice> = (set, get) => ({
  diffs: {},
  changesOpen: {},
  toggleChanges: (runID) =>
    set((s) => {
      const changesOpen = { ...s.changesOpen }
      if (changesOpen[runID]) delete changesOpen[runID]
      else changesOpen[runID] = true
      return { changesOpen }
    }),
  overlaps: {},
  overlapFiles: {},
  setDiff: (runID, patch) =>
    set((s) => ({
      diffs: { ...s.diffs, [runID]: { ...(s.diffs[runID] ?? initialDiff), ...patch } },
    })),
  applyPatch: (patch, revision, from) =>
    set((s) => {
      const current = s.diffs[patch.run_id] ?? initialDiff
      return {
        diffs: {
          ...s.diffs,
          [patch.run_id]: {
            ...current,
            // A patch that starts at a snapshot names that snapshot as its base.
            base: from === '' ? patch.base : current.base,
            forkTree: patch.fork_tree ?? current.forkTree,
            patch: patch.patch,
            from,
            truncated: patch.truncated,
            recorded: patch.recorded ?? false,
            status: 'ready',
            error: undefined,
            fetched: revision,
          },
        },
      }
    }),
  applyAnchors: (runID, anchors, history) =>
    set((s) => {
      const current = s.diffs[runID] ?? initialDiff
      return {
        diffs: {
          ...s.diffs,
          [runID]: { ...current, anchors: mergeAnchors(current.anchors, anchors), ...(history && { history, historyError: undefined }) },
        },
      }
    }),
  noteDiffSnapshot: (runID, snapshot) => {
    get().invalidateRun(runID)
    set((s) => {
      const current = s.diffs[runID] ?? initialDiff
      const snapshots = [snapshot, ...current.snapshots].slice(0, maxSnapshots)
      return {
        diffs: {
          ...s.diffs,
          [runID]: {
            ...current,
            revision: current.revision + 1,
            snapshots,
            verifiedAt: snapshot.notCurrent ? current.verifiedAt : snapshot.time,
          },
        },
      }
    })
  },
  noteRepoDiff: (runID, repo, leftOut) => {
    get().invalidateRun(runID)
    set((s) => {
      const current = s.diffs[runID] ?? initialDiff
      return {
        diffs: {
          ...s.diffs,
          [runID]: { ...current, repoRevision: current.repoRevision + 1, repoLeftOut: { ...current.repoLeftOut, [repo]: { files: leftOut } } },
        },
      }
    })
  },
  // Refresh asks again by declaring the current patch one revision behind.
  refreshDiff: (runID) =>
    set((s) => {
      const current = s.diffs[runID] ?? initialDiff
      return { diffs: { ...s.diffs, [runID]: { ...current, fetched: current.revision - 1 } } }
    }),
  setOverlaps: (overlaps) =>
    set(() => ({
      overlaps: Object.fromEntries(overlaps.map((o) => [o.run_id, o.with])),
      overlapFiles: Object.fromEntries(overlaps.flatMap((o) => (o.file_count === undefined ? [] : [[o.run_id, o.file_count]]))),
    })),
  applyOverlap: (runID, peers, fileCount) =>
    set((s) => {
      const next = { ...s.overlaps }
      const files = { ...s.overlapFiles }
      // The radar reports a cleared overlap as an empty peer list; keeping
      // the key would leave a chip on the card with nothing in it.
      if (peers.length === 0) delete next[runID]
      else next[runID] = peers
      if (peers.length === 0 || fileCount === undefined) delete files[runID]
      else files[runID] = fileCount
      return { overlaps: next, overlapFiles: files }
    }),
})

const diffPage = 50

/**
 * The `run.diff` events of the run's checkout, or of its extra repo `run.repo`,
 * from the newest history page that holds one `keep` accepts, oldest first,
 * reading back from `before` when given, and the newest of its own in any
 * page read. No page holds one `keep` accepts when `own` has none.
 */
async function readDiffs(client: Api, run: Pick<Run, 'id' | 'workspace_id'> & { repo?: string }, keep: (p: RunDiffPayload) => boolean, before?: number): Promise<{ own: Event[]; newest?: Event }> {
  let newest: Event | undefined
  for (;;) {
    const page = await client.workspaceTimeline({
      workspace_id: run.workspace_id,
      run_id: run.id,
      types: ['run.diff'],
      newest: true,
      limit: diffPage,
      ...(before && { before_seq: before }),
    })
    const own = page.events.filter((ev) => (ev.payload as RunDiffPayload).repo === run.repo)
    newest ??= own.at(-1)
    if (own.some((ev) => keep(ev.payload as RunDiffPayload)) || !page.more || !page.older_seq) return { own, newest }
    before = page.older_seq
  }
}

const current = (p: RunDiffPayload) => !p.not_current

/** Runs with a read in flight, and whether a reconnect asked for another after it. */
const reading = new Map<string, boolean>()

/** Reads the newest persisted `run.diff`, which a page load has not seen.
 * `fresh` asks for an answer newer than any read already in flight. */
export async function readPersistedDiff(store: RootStore, client: Api, run: Pick<Run, 'id' | 'workspace_id'>, fresh = false): Promise<void> {
  if (reading.has(run.id)) {
    if (fresh) reading.set(run.id, true)
    return
  }
  reading.set(run.id, false)
  try {
    const { own } = await readDiffs(client, run, () => true)
    const ev = own.at(-1)
    store.getState().setDiff(run.id, {
      persisted: ev ? diffSnapshot(ev.time, ev.payload as RunDiffPayload) : null,
      persistedError: undefined,
      // Any live snapshot is newer than history.
      verifiedAt: store.getState().diffs[run.id]?.verifiedAt ?? own.filter((e) => current(e.payload as RunDiffPayload)).at(-1)?.time,
    })
  } catch (err) {
    store.getState().setDiff(run.id, { persistedError: err instanceof Error ? err.message : String(err) })
  } finally {
    const again = reading.get(run.id)
    reading.delete(run.id)
    if (again) void readPersistedDiff(store, client, run)
  }
}

/** Extra repos, as `<run id>#<workspace id>`, with a read in flight. */
const readingRepos = new Set<string>()

/** Reads what the newest persisted `run.diff` of an extra repo left out, which a page load has not seen. */
export async function readRepoLeftOut(store: RootStore, client: Api, run: Pick<Run, 'id' | 'workspace_id'> & { repo: string }): Promise<void> {
  const key = `${run.id}#${run.repo}`
  if (readingRepos.has(key)) return
  readingRepos.add(key)
  const read = await readDiffs(client, run, () => true).then(
    ({ own }) => ({ files: (own.at(-1)?.payload as RunDiffPayload | undefined)?.left_out }),
    (err: unknown) => ({ error: message(err) }),
  )
  readingRepos.delete(key)
  const known = store.getState().diffs[run.id]?.repoLeftOut ?? {}
  // Any live snapshot is newer than history.
  if (!known[run.repo]) store.getState().setDiff(run.id, { repoLeftOut: { ...known, [run.repo]: read } })
}

/**
 * The tree of the last snapshot recorded before `anchor`, which a diff since
 * it starts from; '' when the run had no snapshot by then. Rejects with the
 * reason when it had some and none recorded a tree.
 */
export async function anchorTree(client: Api, run: Pick<Run, 'id' | 'workspace_id'>, anchor: Anchor): Promise<string> {
  const recorded = (p: RunDiffPayload) => Boolean(p.tree) && current(p)
  const { own, newest } = await readDiffs(client, run, recorded, anchor.seq)
  const tree = own.map((ev) => ev.payload as RunDiffPayload).filter(recorded).at(-1)?.tree
  if (tree || !newest) return tree ?? ''
  const failed = newest.payload as RunDiffPayload
  throw new Error(failed.snapshot_error ?? failed.not_current?.error ?? 'the server recorded no tree for the snapshots before it')
}

/** Runs with a history page in flight. */
const paging = new Set<string>()

const anchorPage = 200

/**
 * Reads one page of the run's messages and commits: the newest, or with
 * `older` the page before the oldest already read.
 */
export async function readAnchors(store: RootStore, client: Api, run: Pick<Run, 'id' | 'workspace_id'>, older = false): Promise<void> {
  let before = store.getState().diffs[run.id]?.history?.before
  if (paging.has(run.id) || (older && !before)) return
  paging.add(run.id)
  try {
    // A page can hold none: most of a run's timeline entries are notes and reports.
    for (;;) {
      const page = await client.workspaceTimeline({
        workspace_id: run.workspace_id,
        run_id: run.id,
        types: ['workspace.timeline', 'git.branch'],
        newest: true,
        limit: anchorPage,
        ...(older && { before_seq: before }),
      })
      const read = page.events.flatMap((ev) => anchorOf(ev) ?? [])
      store.getState().applyAnchors(run.id, read, { more: page.more, before: page.older_seq })
      if (read.length > 0 || !page.more || !page.older_seq) break
      older = true
      before = page.older_seq
    }
  } catch (err) {
    store.getState().setDiff(run.id, { historyError: err instanceof Error ? err.message : String(err) })
  } finally {
    paging.delete(run.id)
  }
}
