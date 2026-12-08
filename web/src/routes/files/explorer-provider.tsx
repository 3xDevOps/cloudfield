import { createContext, useContext, useEffect, useRef, useState, type ComponentProps, type DragEvent, type ReactNode, type RefObject } from 'react'
import { toast } from 'sonner'
import { useRefuseStrayFileDrops } from '@/lib/file-drag'
import type { FileTreeEntry } from '@/lib/types'
import { errorSentence } from '@/lib/format'
import { DeleteDialog, MoveDialog, ReplaceDialog } from '@/routes/files/dialogs'
import { useExpansion } from '@/routes/files/explorer-state'
import type { FileOps } from '@/routes/files/ops'
import { baseName, childPath, parentPath } from '@/routes/files/sources'
import { droppedUploads, useTransfers } from '@/routes/files/transfers'
import type { Item } from '@/routes/files/zip'
import { sameIdentity, useStore } from '@/store'

/** What the tree's inline field is naming: a new entry in `parent`, or `path`. */
type Naming = { kind: 'file' | 'dir'; parent: string } | { kind: 'rename'; path: string }

/** A row's entry; `pending` marks a session folder no file has been written into yet. */
export type Entry = Item & { pending?: boolean }

/** Marks a drag of a row, as opposed to files dragged from the desktop. */
const rowDrag = 'application/x-cloudfield-path'
const expandAfterMs = 600
const undoMs = 8000

const within = (path: string, dir: string) => path === dir || path.startsWith(`${dir}/`)

/** The root and every folder above `path`. */
const folders = (path: string) => path.split('/').map((_, index, parts) => parts.slice(0, index).join('/'))

/** Drops paths inside another path of the list: moving or deleting a folder takes them along. */
const topmost = (paths: string[]) => paths.filter((path) => !paths.some((other) => other !== path && within(path, other)))

const named = (paths: string[]) => (paths.length === 1 ? baseName(paths[0]!) : `${paths.length} items`)

function useExplorerState(ops: FileOps, onOpen: (path: string) => void) {
  const scope = ops.key('')
  const expansion = useExpansion()
  const transfers = useTransfers()
  const tree = useRef<HTMLDivElement | null>(null)
  const [namingState, setNaming] = useState<{ scope: string; naming: Naming } | null>(null)
  const [selection, setSelection] = useState<{ scope: string; paths: string[]; anchor: string | null }>({ scope, paths: [], anchor: null })
  const [pending, setPending] = useState<Record<string, string[]>>({})
  const [removing, setRemoving] = useState<string[] | null>(null)
  const [moving, setMoving] = useState<string[] | null>(null)
  const [dropTarget, setDropTarget] = useState<string | null>(null)
  const filePicker = useRef<HTMLInputElement>(null)
  const folderPicker = useRef<HTMLInputElement>(null)
  const pickedFor = useRef('')
  const dragged = useRef<string[] | null>(null)
  const focus = useRef<string | null>(null)
  // What each folder shows, which stays up while a changed checkout is reread.
  const shown = useRef(new Map<string, FileTreeEntry[]>())

  const naming = namingState?.scope === scope ? namingState.naming : null
  const current = selection.scope === scope ? selection : { scope, paths: [], anchor: null }
  const selected: ReadonlySet<string> = new Set(current.paths)
  const pendingHere = pending[scope] ?? []

  useEffect(() => {
    if (dropTarget === null) return
    const timer = window.setTimeout(() => expansion.set(ops.key(dropTarget), true), expandAfterMs)
    return () => window.clearTimeout(timer)
  }, [dropTarget])

  useRefuseStrayFileDrops()

  const updatePending = (change: (paths: string[]) => string[]) => setPending((all) => ({ ...all, [scope]: change(all[scope] ?? []) }))

  const entry = (path: string): Entry | undefined => {
    const listed = shown.current.get(ops.key(parentPath(path)))?.find((item) => item.name === baseName(path))
    if (listed) return { ...listed, path }
    return pendingHere.includes(path) ? { name: baseName(path), kind: 'dir', size: 0, path, pending: true } : undefined
  }

  const select = (paths: string[], anchor: string | null = paths.at(-1) ?? null) => setSelection({ scope, paths, anchor })

  const endNaming = (focusPath: string | null) => {
    focus.current = focusPath
    setNaming(null)
  }

  const moved = (from: string, to: string) => {
    useStore.getState().movePath(ops.key(from), ops.key(to))
    expansion.move(ops.key(from), ops.key(to))
    updatePending((paths) => paths.map((path) => (within(path, from) ? to + path.slice(from.length) : path)))
    ops.changed([...folders(from), ...folders(to)])
  }

  const dropped = (path: string) => {
    useStore.getState().dropPath(ops.key(path))
    updatePending((paths) => paths.filter((item) => !within(item, path)))
  }

  const where = (dir: string) => (dir ? `${ops.shown(dir)}/` : ops.rootLabel)

  const relocate = async (from: string, to: string) => {
    if (!entry(from)?.pending) await ops.rename!(from, to)
    moved(from, to)
  }

  /** Moves `paths` into `dir` and offers Undo. A path already there, or
   * `dir` itself or a folder inside it, stays where it is. */
  const move = async (paths: string[], dir: string) => {
    const same = sameIdentity()
    const moves = topmost(paths)
      .filter((from) => parentPath(from) !== dir && !within(dir, from))
      .map((from) => ({ from, to: childPath(dir, baseName(from)) }))
    const done: typeof moves = []
    try {
      for (const step of moves) {
        await relocate(step.from, step.to)
        if (!same()) return
        done.push(step)
      }
    } finally {
      if (done.length > 0 && same()) {
        select(done.map((step) => step.to))
        toast(`Moved ${named(done.map((step) => step.from))} to ${where(dir)}`, {
          duration: undoMs,
          action: {
            label: 'Undo',
            onClick: () =>
              void (async () => {
                for (const step of [...done].reverse()) await relocate(step.to, step.from)
              })().catch((err) => toast.error(errorSentence(err))),
          },
        })
      }
    }
  }

  const commitName = async (name: string) => {
    if (!naming) return
    const same = sameIdentity()
    if (naming.kind === 'rename') {
      const to = childPath(parentPath(naming.path), name)
      if (entry(naming.path)?.pending && entry(to)) throw new Error(`${name} already exists`)
      if (to !== naming.path) {
        await relocate(naming.path, to)
        if (!same()) return
      }
      select([to])
      return endNaming(to)
    }
    const path = childPath(naming.parent, name)
    if (naming.kind === 'dir' && ops.can.mkdir === 'pending') {
      if (entry(path)) throw new Error(`${name} already exists`)
      updatePending((paths) => [...paths, path])
    } else if (naming.kind === 'dir') {
      await ops.mkdir!(path)
      if (!same()) return
    } else {
      const created = await ops.write(path, '', '')
      if (!same()) return
      useStore.getState().setDocument(ops.key(path), { ...created, loading: false, error: undefined })
      onOpen(path)
    }
    ops.changed(folders(path))
    select([path])
    endNaming(naming.kind === 'dir' ? path : null)
  }

  /** The folder a drag would land in: the folder under the pointer, or the
   * one holding the file under it. Null when the drag cannot land there. */
  const landing = (event: DragEvent): string | null => {
    const dir = (event.target as Element).closest<HTMLElement>('[data-dir]')?.dataset.dir ?? ''
    if (event.dataTransfer.types.includes(rowDrag)) {
      const from = dragged.current
      return !from || from.some((path) => within(dir, path)) || from.every((path) => parentPath(path) === dir) ? null : dir
    }
    return event.dataTransfer.types.includes('Files') && ops.can.upload && !transfers.busy ? dir : null
  }

  const target = (() => {
    const at = current.anchor === null ? undefined : entry(current.anchor)
    return !at ? '' : at.kind === 'dir' ? at.path : parentPath(at.path)
  })()

  const pick = (into: HTMLInputElement | null, dir: string) => {
    pickedFor.current = dir
    into?.click()
  }

  const api = {
    ops,
    tree: tree as RefObject<HTMLDivElement | null>,
    transfers,
    naming,
    selected,
    anchor: current.anchor,
    dropTarget,
    target,
    where,
    entry,
    open: onOpen,
    show: (dir: string, entries: FileTreeEntry[]) => shown.current.set(ops.key(dir), entries),
    pendingIn: (dir: string) => pendingHere.filter((path) => parentPath(path) === dir).map(baseName),
    /** `range` selects every visible row from the anchor; `toggle` adds or removes one. */
    select: (path: string, how: 'only' | 'toggle' | 'range' = 'only') => {
      const order = [...(tree.current?.querySelectorAll<HTMLElement>('[role=treeitem]') ?? [])].map((row) => row.dataset.path!)
      const from = current.anchor === null ? -1 : order.indexOf(current.anchor)
      if (how === 'toggle') select(selected.has(path) ? current.paths.filter((item) => item !== path) : [...current.paths, path], path)
      else if (how === 'range' && from >= 0) {
        const to = order.indexOf(path)
        select(order.slice(Math.min(from, to), Math.max(from, to) + 1), current.anchor)
      } else select([path])
    },
    clearSelection: () => select([], null),
    renamable: (item: Entry) => Boolean(item.pending || (ops.can.rename && !item.locked)),
    create: (parent: string, kind: 'file' | 'dir') => {
      if (parent) expansion.set(ops.key(parent), true)
      setNaming({ scope, naming: { kind, parent } })
    },
    rename: (path: string) => setNaming({ scope, naming: { kind: 'rename', path } }),
    cancelNaming: () => endNaming(naming === null ? null : naming.kind === 'rename' ? naming.path : naming.parent || null),
    commitName,
    remove: (paths: string[]) => setRemoving(topmost(paths)),
    discard: dropped,
    moveTo: (paths: string[]) => setMoving(paths),
    download: (paths: string[]) => transfers.download(ops, topmost(paths).flatMap((path) => entry(path) ?? [])),
    pickUpload: (dir: string, folder: boolean) => pick(folder ? folderPicker.current : filePicker.current, dir),
    /** True once, for the row that gets the keyboard back after naming ends. */
    takeFocus: (path: string) => {
      if (focus.current !== path) return false
      focus.current = null
      return true
    },
    dragStart: (path: string, event: DragEvent) => {
      dragged.current = selected.has(path) ? [...selected] : [path]
      event.dataTransfer.setData(rowDrag, path)
      event.dataTransfer.effectAllowed = 'move'
    },
    dragEnd: () => {
      dragged.current = null
      setDropTarget(null)
    },
    dropHandlers: {
      onDragOver: (event) => {
        const dir = landing(event)
        setDropTarget(dir)
        if (dir === null) return
        event.preventDefault()
        event.dataTransfer.dropEffect = dragged.current === null ? 'copy' : 'move'
      },
      onDragLeave: (event) => {
        if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDropTarget(null)
      },
      onDrop: (event) => {
        const dir = landing(event)
        setDropTarget(null)
        if (dir === null) return
        event.preventDefault()
        if (dragged.current) void move(dragged.current, dir).catch((err) => toast.error(errorSentence(err)))
        else transfers.upload(ops, dir, droppedUploads(event.dataTransfer))
      },
    } satisfies Pick<ComponentProps<'div'>, 'onDragOver' | 'onDragLeave' | 'onDrop'>,
  }

  const dialogs = (
    <>
      <input
        ref={filePicker}
        type="file"
        multiple
        hidden
        aria-label="Files to upload"
        onChange={(event) => {
          transfers.upload(ops, pickedFor.current, [...(event.target.files ?? [])].map((file) => ({ file, path: file.name })))
          event.target.value = ''
        }}
      />
      <input
        ref={folderPicker}
        type="file"
        hidden
        aria-label="Folder to upload"
        {...{ webkitdirectory: '' }}
        onChange={(event) => {
          transfers.upload(ops, pickedFor.current, [...(event.target.files ?? [])].map((file) => ({ file, path: file.webkitRelativePath || file.name })))
          event.target.value = ''
        }}
      />
      {removing && (
        <DeleteDialog
          ops={ops}
          paths={removing}
          folder={removing.some((path) => entry(path)?.kind === 'dir')}
          onClose={() => setRemoving(null)}
          onDelete={async () => {
            const same = sameIdentity()
            for (const path of removing) {
              if (!entry(path)?.pending) await ops.remove!(path)
              if (!same()) return
              dropped(path)
            }
            ops.changed(removing.map(parentPath))
            select([], null)
          }}
        />
      )}
      {moving && <MoveDialog ops={ops} paths={moving} onMove={(dir) => move(moving, dir)} onClose={() => setMoving(null)} />}
      {transfers.state.conflicts && <ReplaceDialog conflicts={transfers.state.conflicts} onResolve={transfers.resolve} />}
    </>
  )
  return { api, dialogs }
}

type ExplorerApi = ReturnType<typeof useExplorerState>['api']

const ExplorerContext = createContext<ExplorerApi | null>(null)

export function useExplorer(): ExplorerApi {
  const explorer = useContext(ExplorerContext)
  if (!explorer) throw new Error('useExplorer outside ExplorerProvider')
  return explorer
}

/** Owns every change the explorer makes, above the tree and the editor: the
 * narrow layout hides the tree, and an upload or a dialog must outlive that. */
export function ExplorerProvider({ ops, onOpen, children }: { ops: FileOps; onOpen: (path: string) => void; children: ReactNode }) {
  const { api, dialogs } = useExplorerState(ops, onOpen)
  return (
    <ExplorerContext.Provider value={api}>
      {children}
      {dialogs}
    </ExplorerContext.Provider>
  )
}
