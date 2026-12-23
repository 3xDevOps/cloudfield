import { useCallback, useEffect, useState } from 'react'
import { toast } from 'sonner'
import { useShallow } from 'zustand/react/shallow'
import { api, type Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { Run, RunHistory } from '@/lib/types'
import { useStore, type RootStore } from '@/store'
import { ownerFilterOf, useOwnerFilter } from '@/store/hooks'
import { leftFor, type OwnerCounts } from '@/store/runs'
import { tileList } from '@/store/tiles'

/** The most session IDs one `run.list` takes; RunListPage in internal/protocol/wire.go. */
export const runListPage = 100

/**
 * The sessions a load holds: the current ones, the newest finished rows, the
 * archived pages this store had read, and any session a tab or the address
 * shows that those leave out. Every read asks for `ancestors`, so no
 * subsession is held without the session it is listed under. A server that
 * does not page has answered every session already, and would answer them
 * all again if asked for some by ID.
 */
export async function readRunList(store: RootStore, client: Api): Promise<{ runs: Run[]; history?: RunHistory[]; archived: RunHistory[] }> {
  const s = store.getState()
  const read = Object.keys(s.runsLeft).filter((id) => s.runsLeft[id].archivedRead)
  const [listed, ...pages] = await Promise.all([
    client.runList({ top_level: true, ancestors: true }),
    ...read.map((id) => client.runList({ workspace_id: id, archived: true, top_level: true, ancestors: true })),
  ])
  const runs = [listed, ...pages].flatMap((page) => page.runs)
  const held = new Set(runs.map((run) => run.id))
  const shown = [...new Set([s.route.params.runId, ...tileList(s.tiles.root).flatMap((tile) => tile.tabs.map((tab) => tab.runId))])]
    .filter((id) => id && !held.has(id))
  if (shown.length > 0 && listed.history) runs.push(...(await client.runList({ ids: shown.slice(0, runListPage), ancestors: true })).runs)
  return {
    runs: runs.filter((run) => !store.getState().deletedWorkspaceIDs.has(run.workspace_id)),
    history: listed.history,
    archived: pages.flatMap((page) => page.history ?? []),
  }
}

/**
 * Reads the session lists again for `runsStale`. The answer is what the
 * server held when the read started and it replaces every session, so the
 * caller keeps the event queue waiting for it, as it does for a load.
 */
export async function rereadRuns(store: RootStore, client: Api, signal: AbortSignal): Promise<void> {
  const { runs, history, archived } = await readRunList(store, client)
  if (!signal.aborted) store.getState().setRuns(runs, history, archived)
}

/** A snapshot re-read starts every list over, so an answer to a read from before it is dropped. */
function current(store: RootStore): () => boolean {
  const snapshot = store.getState().runSnapshots
  return () => store.getState().runSnapshots === snapshot
}

const reading = new Map<string, Promise<void>>()

/** One read per `key` and snapshot at a time: a second asker gets the first's promise. */
function once(store: RootStore, key: string, read: () => Promise<void>): Promise<void> {
  const id = `${store.getState().runSnapshots}\u0000${key}`
  const started = reading.get(id)
  if (started) return started
  const next = read().finally(() => reading.delete(id))
  reading.set(id, next)
  return next
}

/** Reads the next page of a workspace's finished rows, or with `archived` of its archived ones, into the store. */
function readRunPage(store: RootStore, workspaceID: string, archived: boolean, client: Api): Promise<void> {
  const left = store.getState().runsLeft[workspaceID]
  const before = archived ? left?.archivedBefore : left?.before
  if (!left || (!before && !(archived && !left.archivedRead))) return Promise.resolve()
  const same = current(store)
  return once(store, `rows\u0000${workspaceID}\u0000${archived}`, async () => {
    const page = await client.runList({ workspace_id: workspaceID, archived, top_level: true, ancestors: true, ...(before ? { before } : {}) })
    if (same()) store.getState().addRunPage(page.runs, page.history ?? [], archived)
  })
}

/**
 * The read a control asks for: the next page, and with an owner chosen the
 * pages after it until one brings a row of theirs or none of theirs is
 * left, because a page holds every member's rows.
 */
export async function readOlderRuns(store: RootStore, workspaceID: string, archived: boolean, client: Api = api): Promise<void> {
  const left = () => store.getState().runsLeft[workspaceID]
  const cursor = () => (archived ? left()?.archivedBefore : left()?.before)
  const theirs = () => {
    const s = store.getState()
    const l = left()
    return l ? leftFor(l, ownerFilterOf(s), s)[archived ? 'archived' : 'finished'] : 0
  }
  const same = current(store)
  for (;;) {
    const before = cursor()
    const hidden = theirs()
    await readRunPage(store, workspaceID, archived, client)
    const next = cursor()
    if (!same() || !ownerFilterOf(store.getState()) || !next || next === before || theirs() === 0 || theirs() < hidden) return
  }
}

/**
 * Reads a page of the finished subsessions under `parents`: one session's
 * next page, or the newest page across several whose subsessions were not
 * read yet.
 */
export function readSubsessions(store: RootStore, parents: string[], client: Api = api): Promise<void> {
  const before = parents.length === 1 ? store.getState().runs[parents[0]]?.subsessionsLeft?.before : undefined
  const same = current(store)
  return once(store, `under\u0000${parents.join(' ')}`, async () => {
    const page = await client.runList({ parents, ancestors: true, ...(before ? { before } : {}) })
    if (same()) store.getState().addRuns(page.runs, parents)
  })
}

/** How far back each workspace's finished sessions of every depth were read in one snapshot, and the read that last moved it. */
const reached = { snapshot: -1, before: new Map<string, string | null>(), reads: new Map<string, Promise<void>>() }

/**
 * Reads a workspace's finished sessions of every depth, newest first, until
 * they reach back to `since` (ms): for a view that lists subsessions as rows
 * of their own, or an action that takes every finished session.
 */
export function readFinishedSince(store: RootStore, workspaceID: string, since: number, client: Api = api): Promise<void> {
  if (!store.getState().runsPaged) return Promise.resolve()
  const read = async () => {
    const same = current(store)
    const snapshot = store.getState().runSnapshots
    if (reached.snapshot !== snapshot) {
      reached.snapshot = snapshot
      reached.before.clear()
    }
    for (let before = reached.before.get(workspaceID); before !== null && (before === undefined || reachedBack(before) > since); ) {
      const page = await client.runList({ workspace_id: workspaceID, ancestors: true, ...(before ? { before } : {}) })
      if (!same()) return
      store.getState().addRuns(page.runs)
      before = page.history?.find((h) => h.workspace_id === workspaceID)?.next_before ?? null
      reached.before.set(workspaceID, before)
    }
  }
  // After the read under way, which may stop short of this one's `since`.
  const next = (reached.reads.get(workspaceID) ?? Promise.resolve()).then(read, read)
  reached.reads.set(workspaceID, next)
  return next
}

/**
 * Holds the sessions with these IDs, each with the sessions it is listed
 * under, unless `signal` aborted while they were read. A server that does
 * not page takes no IDs: there `run.get` reads one, and refuses one it
 * does not have.
 */
export async function readRunsByID(store: RootStore, ids: string[], client: Api = api, signal?: AbortSignal): Promise<void> {
  if (store.getState().runsPaged) {
    const { runs } = await client.runList({ ids, ancestors: true })
    if (!signal?.aborted) store.getState().addRuns(runs)
    return
  }
  for (const id of ids) {
    const run = await client.runGet(id)
    if (!signal?.aborted) store.getState().upsertRun(run)
  }
}

/**
 * A load answers the newest finished rows of every workspace together, so
 * the active one may hold only older ones: its own newest page is read when
 * it becomes active and after each snapshot.
 */
export function watchActiveHistory(store: RootStore, client: Api, signal: AbortSignal): () => void {
  return store.subscribe((state, previous) => {
    if (state.activeWorkspace === previous.activeWorkspace && state.runSnapshots === previous.runSnapshots) return
    const left = state.runsLeft[state.activeWorkspace]
    if (!left || left.read) return
    readRunPage(store, state.activeWorkspace, false, client).catch((err: unknown) => {
      if (!signal.aborted) toast.error(errorSentence(err))
    })
  })
}

/**
 * The finished rows of `workspace` (every workspace when empty) that the
 * store has not read, of the owner filter's member, and a reader for
 * their next page. `failed` are the sessions of any depth it has not read
 * that ended failed or interrupted. With `archived` both count archived
 * sessions, `more` reads those, and `shown` reads their first page.
 */
export function useOlderRuns(workspace: string, archived: boolean, shown = false): { left: number; failed: number; reading: boolean; more: () => void } {
  const owner = useOwnerFilter()
  const names = useStore(useShallow((s) => ({ members: s.members, mergedInto: s.mergedInto })))
  const runsLeft = useStore((s) => s.runsLeft)
  const [busy, setBusy] = useState(false)
  const scope = Object.entries(runsLeft).filter(([id]) => !workspace || id === workspace)
  const sum = (count: (left: OwnerCounts) => number) => scope.reduce((n, [, l]) => n + count(leftFor(l, owner, names)), 0)
  const left = sum((l) => (archived ? l.archived : l.finished))
  const failed = sum((l) => (archived ? l.archivedFailed : l.failed))
  const unread = archived && scope.some(([, l]) => !l.archivedRead && l.archived > 0)
  const more = useCallback(() => {
    const ids = Object.keys(useStore.getState().runsLeft).filter((id) => !workspace || id === workspace)
    setBusy(true)
    void Promise.all(ids.map((id) => readOlderRuns(useStore, id, archived)))
      .catch((err: unknown) => toast.error(errorSentence(err)))
      .finally(() => setBusy(false))
  }, [workspace, archived])
  useEffect(() => {
    if (shown && unread) more()
  }, [shown, unread, more])
  return { left, failed, reading: busy, more }
}

/**
 * The finished subsessions under these sessions that the store has not
 * read, and a reader for one session's next page. `shown` reads the newest
 * page across those not read yet, once per snapshot.
 */
export function useSubsessions(parents: string[], shown: boolean): { left: number; reading: boolean; more: (parent: string) => void } {
  const left = useStore((s) => parents.reduce((n, id) => n + (s.runs[id]?.subsessionsLeft?.finished ?? 0), 0))
  const unread = useStore(useShallow((s) => parents.filter((id) => s.runs[id]?.subsessionsLeft?.read === false).slice(0, runListPage)))
  const [busy, setBusy] = useState(false)
  const read = useCallback((ids: string[]) => {
    setBusy(true)
    void readSubsessions(useStore, ids)
      .catch((err: unknown) => toast.error(errorSentence(err)))
      .finally(() => setBusy(false))
  }, [])
  useEffect(() => {
    if (shown && unread.length > 0) read(unread)
  }, [shown, unread, read])
  return { left, reading: busy, more: useCallback((parent: string) => read([parent]), [read]) }
}

/** When a `next_before` cursor's page ended, in ms: the cursor is `<unix nanoseconds>.<session id>`. */
function reachedBack(before: string): number {
  return Number(before.slice(0, before.indexOf('.'))) / 1e6
}

/** The snapshot each ID was last asked in: a re-read drops the sessions read here, so its IDs are asked again. */
const asked = new Map<string, number>()

/**
 * Reads the sessions with these IDs that the store does not hold, so a view
 * that names sessions by ID shows an older finished one by its title. An ID
 * the server does not answer, or whose read failed, is asked once per
 * snapshot.
 */
export function useHeldRuns(ids: string[]): void {
  const paged = useStore((s) => s.hydrated && s.runsPaged)
  const snapshot = useStore((s) => s.runSnapshots)
  const missing = useStore(useShallow((s) => ids.filter((id) => !s.runs[id] && !s.deletingRuns[id] && asked.get(id) !== s.runSnapshots).slice(0, runListPage)))
  useEffect(() => {
    if (!paged || missing.length === 0) return
    for (const id of missing) asked.set(id, snapshot)
    // An answer from before a change of access or identity would bring back what it removed, and
    // one from before an open acknowledged meanwhile would bring back the unopened mark.
    const { identityKey, openedSeq } = useStore.getState()
    const same = current(useStore)
    const stale = new AbortController()
    const stop = useStore.subscribe((s) => {
      if (!same() || s.identityKey !== identityKey) stale.abort()
    })
    readRunsByID(useStore, missing, api, stale.signal)
      .then(() => {
        if (stale.signal.aborted) return
        const s = useStore.getState()
        for (const id of missing) if (s.openedSeq[id] !== openedSeq[id]) s.applyFinishOpened(id)
      })
      .catch((err: unknown) => toast.error(errorSentence(err)))
      .finally(stop)
  }, [paged, missing, snapshot])
}
