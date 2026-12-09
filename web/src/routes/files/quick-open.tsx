import { type ReactNode, useDeferredValue, useEffect, useMemo, useRef, useState } from 'react'
import { CommandDialog, CommandEmpty, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import { message } from '@/lib/format'
import { useReturnFocus } from '@/lib/hooks'
import type { FilesFindResult } from '@/lib/types'
import { FileIcon } from '@/routes/files/file-icon'
import type { FileOps } from '@/routes/files/ops'
import { useStore } from '@/store'

const shown = 50
const boundary = /[/_.\- ]/

export interface Ranked {
  path: string
  /** Indices of the path's characters the query matched. */
  positions: number[]
}

/** Where `query` sits in `text` as a subsequence, matched from the right so
 * that its end lands in the file name. */
function match(text: string, query: string): number[] | null {
  const positions = new Array<number>(query.length)
  let at = text.length
  for (let index = query.length - 1; index >= 0; index--) {
    at = at === 0 ? -1 : text.lastIndexOf(query[index]!, at - 1)
    if (at < 0) return null
    positions[index] = at
  }
  return positions
}

function score(path: string, positions: number[]): number {
  const name = path.lastIndexOf('/') + 1
  let total = -path.length / 100
  positions.forEach((at, index) => {
    total += at >= name ? 2 : 1
    if (index > 0 && positions[index - 1] === at - 1) total += 3
    if (at === name) total += 4
    else if (at === 0 || boundary.test(path[at - 1]!)) total += 2
  })
  return total
}

/** The best `limit` paths for `query`, a case-insensitive subsequence of the
 * path that counts most in the file name. `lower` is `paths` lowercased. */
export function rankPaths(paths: readonly string[], query: string, limit = shown, lower = paths.map((path) => path.toLowerCase())): Ranked[] {
  const wanted = query.toLowerCase().replace(/\s+/g, '')
  if (!wanted) return paths.slice(0, limit).map((path) => ({ path, positions: [] }))
  const found: (Ranked & { score: number })[] = []
  for (let index = 0; index < paths.length; index++) {
    const positions = match(lower[index]!, wanted)
    if (positions) found.push({ path: paths[index]!, positions, score: score(paths[index]!, positions) })
  }
  return found
    .sort((a, b) => b.score - a.score || a.path.length - b.path.length || (a.path < b.path ? -1 : 1))
    .slice(0, limit)
    .map(({ path, positions }) => ({ path, positions }))
}

/** `text`, which starts at `from` in the path, with the matched characters marked. */
function marked(text: string, from: number, positions: Set<number>): ReactNode[] {
  const parts: ReactNode[] = []
  let start = 0
  for (let index = 1; index <= text.length; index++) {
    if (index < text.length && positions.has(from + index) === positions.has(from + start)) continue
    const part = text.slice(start, index)
    parts.push(positions.has(from + start) ? <span key={start} className="font-medium text-accent">{part}</span> : part)
    start = index
  }
  return parts
}

/** Go to file: the location's paths from one files.find, kept in the store
 * until its checkout changes, filtered as the member types. */
export function QuickOpen({ open, onOpenChange, ops, onOpen, onOpened }: {
  open: boolean
  onOpenChange: (open: boolean) => void
  ops: FileOps
  onOpen: (path: string) => void
  /** Places focus once the dialog has closed on a file it opened. */
  onOpened: () => void
}) {
  const key = ops.key('')
  const stored = useStore((s) => s.pathLists[key])
  const filesEpoch = useStore((s) => s.filesEpoch)
  const [failed, setFailed] = useState<{ key: string; error: string } | null>(null)
  const [query, setQuery] = useState('')
  const typed = useDeferredValue(query)
  // The last list stays up while a changed checkout is listed again.
  const last = useRef<{ key: string; list: FilesFindResult } | null>(null)
  if (stored) last.current = { key, list: stored }
  const list = stored ?? (last.current?.key === key ? last.current.list : undefined)
  const find = ops.find
  const returnFocus = useReturnFocus()
  const picked = useRef(false)

  useEffect(() => {
    if (!open || stored || !find) return
    let live = true
    const epoch = useStore.getState().filesEpoch
    setFailed(null)
    find().then(
      (result) => {
        if (live && useStore.getState().filesEpoch === epoch) useStore.getState().setPathList(key, result)
      },
      (err) => live && setFailed({ key, error: message(err) }),
    )
    return () => {
      live = false
    }
  }, [open, key, Boolean(stored), filesEpoch])

  const lower = useMemo(() => list?.paths.map((path) => path.toLowerCase()) ?? [], [list])
  const ranked = useMemo(() => rankPaths(list?.paths ?? [], typed, shown, lower), [list, lower, typed])
  const error = failed?.key === key ? failed.error : undefined

  return (
    <CommandDialog
      open={open}
      onOpenChange={(next) => {
        if (!next) setQuery('')
        onOpenChange(next)
      }}
      shouldFilter={false}
      showCloseButton={false}
      onOpenAutoFocus={() => {
        picked.current = false
        returnFocus.onOpenAutoFocus()
      }}
      onCloseAutoFocus={(event) => {
        if (!picked.current) return returnFocus.onCloseAutoFocus(event)
        event.preventDefault()
        onOpened()
      }}
      title="Go to file"
      description={`Open a file of ${ops.rootLabel} by its name`}
    >
      <CommandInput placeholder="Go to file" value={query} onValueChange={setQuery} />
      <CommandList>
        {error ? (
          <p role="alert" className="px-3 py-4 text-ui text-state-failed">{error}</p>
        ) : !list ? (
          <p className="px-3 py-4 text-ui text-muted">Loading files…</p>
        ) : (
          <>
            <CommandEmpty>{list.paths.length === 0 ? 'No files yet.' : 'No file matches.'}</CommandEmpty>
            <div className="p-1">
              {ranked.map(({ path, positions }) => {
                const at = path.lastIndexOf('/') + 1
                const set = new Set(positions)
                return (
                  <CommandItem
                    key={path}
                    value={path}
                    onSelect={() => {
                      picked.current = true
                      setQuery('')
                      onOpenChange(false)
                      onOpen(path)
                    }}
                  >
                    <FileIcon name={path.slice(at)} />
                    <span className="min-w-0 truncate">
                      {marked(path.slice(at), at, set)}
                      {at > 0 && <span className="ml-2 text-ui-sm text-muted">{marked(path.slice(0, at - 1), 0, set)}</span>}
                    </span>
                  </CommandItem>
                )
              })}
            </div>
            {list.truncated && <p className="border-t border-seam px-3 py-2 text-ui-sm text-muted">Partial list: the server sent only the first {list.paths.length.toLocaleString()} files.</p>}
          </>
        )}
      </CommandList>
    </CommandDialog>
  )
}
