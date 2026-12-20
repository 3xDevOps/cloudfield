import { createContext, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { message } from '@/lib/format'
import type { Touched } from '@/routes/files/explorer'
import type { FileOps } from '@/routes/files/ops'
import { childPath, type Selection, sourceKey } from '@/routes/files/sources'
import { useStore } from '@/store'
import { followKey, type FileTreeState } from '@/store/files'

interface Expansion {
  open: (key: string, fallback: boolean) => boolean
  set: (key: string, open: boolean) => void
  /** Keeps a renamed folder, and the folders under it, as open as they were. */
  move: (from: string, to: string) => void
  collapseAll: () => void
}

const ExpansionContext = createContext<Expansion>({ open: (_, fallback) => fallback, set: () => {}, move: () => {}, collapseAll: () => {} })

/** Keeps folder expansion across the narrow layout's swap, and opens the
 * folders above `reveal`, a file that was opened from outside the tree. */
export function TreeExpansion({ reveal, children }: { reveal?: Selection | null; children: ReactNode }) {
  const [state, setState] = useState<Record<string, boolean>>({})
  const revealed = reveal ? sourceKey(reveal, reveal.path) : null
  useEffect(() => {
    if (!reveal) return
    const folders = reveal.path.split('/').slice(0, -1)
    const above = folders.map((_, depth) => sourceKey(reveal, folders.slice(0, depth + 1).join('/')))
    setState((s) => ({ ...s, ...Object.fromEntries(above.map((key) => [key, true])) }))
  }, [revealed])
  const value: Expansion = {
    open: (key, fallback) => state[key] ?? fallback,
    set: (key, open) => setState((s) => ({ ...s, [key]: open })),
    move: (from, to) =>
      setState((s) =>
        Object.fromEntries(
          Object.entries(s).flatMap(([key, open]) => {
            const moved = followKey([{ from, to }], key)
            return moved === null ? [] : [[moved, open]]
          }),
        ),
      ),
    collapseAll: () => setState({}),
  }
  return <ExpansionContext.Provider value={value}>{children}</ExpansionContext.Provider>
}

export const useExpansion = () => useContext(ExpansionContext)

export const indent = (depth: number) => ({ paddingLeft: 8 + depth * 12 })

/** The files of the session's last current snapshot, or of the one stored before this page loaded, kept up to date
 * as snapshots arrive. */
export function useTouched(runID: string): Touched {
  const files = useStore((s) => {
    const diff = s.diffs[runID]
    const current = diff?.snapshots.find((snapshot) => !snapshot.notCurrent)
    return (current ?? (diff?.persisted?.notCurrent ? undefined : diff?.persisted))?.files
  })
  return useMemo(() => touchedBy(files ?? []), [files])
}

export function touchedBy(files: { path: string; additions: number; deletions: number }[]): Touched {
  return new Map(files.map(({ path, additions, deletions }) => [path, { additions, deletions }]))
}

/** Reads one directory while it is expanded and whenever its cached listing
 * is dropped. The last listing this member read of the same key stays up
 * while it is reread, so an open folder does not blink; it leaves out what
 * was moved or deleted since, so no row acts on a path that is gone. */
export function useListing(ops: FileOps, path: string, expanded: boolean): FileTreeState | undefined {
  const key = ops.key(path)
  const cached = useStore((s) => s.trees[key])
  const identityEpoch = useStore((s) => s.identityEpoch)
  const pathMoves = useStore((s) => s.pathMoves)
  const read = useRef<{ key: string; identity: number; tree: FileTreeState; moves: number } | null>(null)
  if (cached && !cached.loading) read.current = { key, identity: identityEpoch, tree: cached, moves: pathMoves.length }
  const setTree = useStore((s) => s.setTree)
  const requestID = useRef(0)
  // The key names the source and the path, so the listing it asks for is the same whichever ops render.
  const list = ops.list
  useEffect(() => {
    if (!expanded || cached?.loading || cached?.entries || cached?.error) return
    setTree(key, { entries: [], loading: true, error: undefined })
    const pending = useStore.getState().trees[key]
    const requestToken = ++requestID.current
    const stale = () =>
      requestID.current !== requestToken ||
      useStore.getState().identityEpoch !== identityEpoch ||
      useStore.getState().trees[key] !== pending
    void list(path)
      .then((entries) => {
        if (!stale()) setTree(key, { entries, loading: false, error: undefined })
      })
      .catch((err) => {
        if (!stale()) setTree(key, { entries: [], loading: false, error: message(err) })
      })
  }, [cached, expanded, identityEpoch, key, setTree])
  if ((cached && !cached.loading) || read.current?.key !== key || read.current.identity !== identityEpoch) return cached
  const since = pathMoves.slice(read.current.moves)
  const stays = (name: string) => {
    const child = ops.key(childPath(path, name))
    return followKey(since, child) === child
  }
  return since.length === 0 ? read.current.tree : { ...read.current.tree, entries: read.current.tree.entries.filter((entry) => stays(entry.name)) }
}
