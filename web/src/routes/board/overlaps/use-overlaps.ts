import { useEffect, useMemo, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { resolveMember } from '@/lib/member-name'
import { overlapFileCount, type Event, type FileDiffStat } from '@/lib/types'
import { lastEnded, overlapGrid, pairKey, sameBase, sharedLines, touchedLines, type EndedOverlap, type OverlapGrid, type SharedFile } from '@/routes/board/overlaps/model'
import { useStore } from '@/store'
import { currentFiles, readPersistedDiff } from '@/store/diff'
import type { RunRecord } from '@/store/runs'

/** Reads in flight at once, so a workspace with many live sessions asks a few at a time. */
const parallel = 4

/** Every file a pair shares, read once per overlap the server reported. */
const pairCache = new Map<string, string[] | Error>()
const pairReading = new Set<string>()
const diffReading = new Set<string>()
const cacheKey = (a: string, b: string, count: number) => `${pairKey(a, b)} ${count}`

export interface OverlapData {
  grid: OverlapGrid
  /** The first read that failed: the overlap list's, a session's changes or a pair's files. */
  error: string | null
  /** Nothing to draw until the first reads land. */
  loading: boolean
  retry: () => void
}

/** The edits behind each `run.overlaps` pair: one `run.diff` read per session without a live snapshot, one pair read when the server counts more shared files than both sessions' changes show. */
export function useOverlaps(workspace: string, owner: string, focus?: string): OverlapData {
  const runs = useStore((s) => s.runs)
  const overlaps = useStore((s) => s.overlaps)
  const diffs = useStore((s) => s.diffs)
  const names = useStore(useShallow((s) => ({ members: s.members, mergedInto: s.mergedInto })))
  const viewer = useStore((s) => s.info?.member.id ?? '')
  const listError = useStore((s) => s.overlapsError)
  const hydrated = useStore((s) => s.hydrated)
  const [landed, setLanded] = useState(0)

  const grid = useMemo(() => {
    const changes = (id: string): FileDiffStat[] | undefined => {
      const diff = diffs[id]
      return currentFiles(diff) ?? (diff?.persisted === null || diff?.persistedError ? [] : undefined)
    }
    const pairFiles: Record<string, string[]> = {}
    for (const [id, peers] of Object.entries(overlaps)) {
      for (const peer of peers) {
        const files = pairCache.get(cacheKey(id, peer.run_id, overlapFileCount(peer)))
        if (Array.isArray(files)) pairFiles[pairKey(id, peer.run_id)] = files
      }
    }
    const ownerOf = (run: RunRecord) => resolveMember(names, run.member_id).member?.id ?? run.member_id
    return overlapGrid({ workspace, runs, overlaps, changes, pairFiles, ownerOf, viewer, owner, focus })
    // `landed` counts reads that finished, the pair reads among them landing in the module cache.
  }, [workspace, runs, overlaps, diffs, names, viewer, owner, focus, landed])

  const unreadKey = grid.unread.join(' ')
  const shortKey = grid.short.map(([a, b]) => pairKey(a, b)).join('\n')
  useEffect(() => {
    for (const id of grid.unread) {
      if (diffReading.size >= parallel) break
      const run = runs[id]
      if (!run || diffReading.has(id)) continue
      diffReading.add(id)
      void readPersistedDiff(useStore, api, run).finally(() => {
        diffReading.delete(id)
        setLanded((n) => n + 1)
      })
    }
    // Pairs wait until both sessions' changes are read: those usually name every shared file.
    if (grid.unread.length > 0) return
    for (const [a, b] of grid.short) {
      const peer = overlaps[a]?.find((other) => other.run_id === b)
      const key = cacheKey(a, b, peer ? overlapFileCount(peer) : 0)
      if (pairReading.size >= parallel) break
      if (pairCache.has(key) || pairReading.has(key)) continue
      pairReading.add(key)
      api.runOverlapFiles(a, b).then(
        (files) => pairCache.set(key, files),
        (err: unknown) => pairCache.set(key, new Error(message(err))),
      ).finally(() => {
        pairReading.delete(key)
        setLanded((n) => n + 1)
      })
    }
  }, [unreadKey, shortKey, landed])

  const diffError = grid.sessions.map((run) => diffs[run.id]?.persistedError).find(Boolean)
  const pairError = grid.short.map(([a, b]) => pairCache.get(cacheKey(a, b, overlapFileCount(overlaps[a]?.find((peer) => peer.run_id === b) ?? { files: [] })))).find((files): files is Error => files instanceof Error)
  return {
    grid,
    error: listError ?? diffError ?? pairError?.message ?? null,
    loading: !hydrated || (grid.files.length > 0 && grid.unread.length === grid.sessions.length),
    retry: () => {
      if (listError) {
        api.runOverlaps().then(useStore.getState().setOverlaps, (err: unknown) => useStore.getState().setOverlapsError(message(err)))
      }
      for (const run of grid.sessions) if (diffs[run.id]?.persistedError) void readPersistedDiff(useStore, api, run, true)
      for (const [key, files] of pairCache) if (files instanceof Error) pairCache.delete(key)
      setLanded((n) => n + 1)
    },
  }
}

/** The last overlap that ended in `workspace`, from its newest `run.overlap` events; read once per visit. */
export function useLastEnded(workspace: string, enabled: boolean): EndedOverlap | undefined {
  const runs = useStore((s) => s.runs)
  const [events, setEvents] = useState<Event[]>([])
  useEffect(() => {
    if (!enabled || !workspace) return
    let current = true
    api.workspaceTimeline({ workspace_id: workspace, types: ['run.overlap'], newest: true, limit: 100 }).then(
      (page) => current && setEvents(page.events),
      // The last overlap is a footnote: without its history the view says nothing about it.
      () => undefined,
    )
    return () => {
      current = false
    }
  }, [workspace, enabled])
  return useMemo(() => lastEnded(events, (id) => runs[id]?.workspace_id === workspace), [events, runs, workspace])
}

export type LineVerdict = { kind: 'bases' } | { kind: 'added' } | { kind: 'lines'; lines: number[] } | { kind: 'error'; error: string }

/**
 * Whether the sessions changing `file` touch the same lines of their base: read
 * once a file is open and again after each new snapshot of its sessions, one
 * `files.diff` per session. Sessions on different bases
 * get no line numbers, since those do not line up; a patch with no lines to compare,
 * such as a binary file's, leaves the verdict out.
 */
export function useLineVerdict(file: SharedFile, sessions: RunRecord[]): LineVerdict | undefined {
  const [verdict, setVerdict] = useState<{ key: string; value: LineVerdict | null }>()
  const bases = sessions.map((run) => sameBase(sessions[0], run))
  const added = sessions.length > 1 && sessions.every((run) => file.edits[run.id]?.status === 'added')
  const key = `${file.path}\n${sessions.map((run) => `${run.id}:${run.base_commit ?? ''}`).join(' ')}`
  // Outside the key, so the last verdict stays up while a new snapshot's lines are read.
  const revisions = useStore((s) => sessions.map((run) => s.diffs[run.id]?.revision).join(' '))
  const lined = sessions.length > 1 && !added && bases.every((same) => same === true)
  useEffect(() => {
    if (!lined) return
    let current = true
    Promise.all(sessions.map((run) => api.filesDiff(run.id, file.path))).then(
      (diffs) => {
        const patches = diffs.map((diff) => diff.patch)
        if (current) setVerdict({ key, value: patches.some((patch) => touchedLines(patch).size === 0) ? null : { kind: 'lines', lines: sharedLines(patches) } })
      },
      (err: unknown) => current && setVerdict({ key, value: { kind: 'error', error: message(err) } }),
    )
    return () => {
      current = false
    }
  }, [key, lined, revisions])
  if (bases.some((same) => same === false)) return { kind: 'bases' }
  if (added) return { kind: 'added' }
  return lined && verdict?.key === key ? verdict.value ?? undefined : undefined
}
