import { useRef, useState } from 'react'
import { type FileKind, fileKind } from '@/routes/files/kinds'
import { baseName, parentPath, type Selection, sourceKey } from '@/routes/files/sources'
import { useStore } from '@/store'

export interface Viewer {
  kind: FileKind
  /** Read with the source's download, never with files.read. */
  bytes: boolean
  /** Shown rendered, with its text one click away. */
  preview: boolean
}

const byteKinds: FileKind[] = ['image', 'pdf', 'video', 'audio']
const previewKinds: FileKind[] = ['svg', 'csv', 'tsv', 'markdown', 'notebook']

export function viewerFor(path: string): Viewer {
  const kind = fileKind(path)
  return { kind, bytes: byteKinds.includes(kind), preview: previewKinds.includes(kind) }
}

export const previewAbove = 256 << 10
export const plainAbove = 2 << 20
export const askAbove = 16 << 20

export interface Hold {
  /** From the folder listing, when the folder was listed. */
  size?: number
  /** The file was not read yet, and the folder listing that would size it is loading. */
  waiting: boolean
  held: boolean
  open: () => void
}

/** A file over askAbove is not read until the member asks for it. */
export function useHold(selection: Selection, read: boolean): Hold {
  const key = sourceKey(selection, selection.path)
  const name = baseName(selection.path)
  const listing = useStore((s) => s.trees[sourceKey(selection, parentPath(selection.path))])
  const size = listing?.entries.find((entry) => entry.name === name)?.size
  const [opened, setOpened] = useState('')
  // Once read, a later reread of the listing must not hold the file again.
  const settled = useRef('')
  const waiting = !read && settled.current !== key && size === undefined && Boolean(listing?.loading)
  if (!waiting) settled.current = key
  return {
    size,
    waiting,
    held: !read && opened !== key && (size ?? 0) > askAbove,
    open: () => setOpened(key),
  }
}
