import { useRef, useState } from 'react'
import { useListing } from '@/routes/files/explorer-state'
import { type FileKind, fileKind } from '@/routes/files/kinds'
import type { FileOps } from '@/routes/files/ops'
import { baseName, parentPath } from '@/routes/files/sources'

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
  /** The file was not read yet, and the folder listing that would size it has not answered. */
  waiting: boolean
  held: boolean
  open: () => void
}

/** A file over askAbove is not read until the member asks for it. A file of
 * unknown size asks for its folder listing and waits for the answer. */
export function useHold(ops: FileOps, path: string, read: boolean): Hold {
  const key = ops.key(path)
  const [opened, setOpened] = useState('')
  // Once read, a later reread of the listing must not hold the file again.
  const settled = useRef('')
  const asking = !read && settled.current !== key
  const listing = useListing(ops, parentPath(path), asking)
  const size = listing?.entries.find((entry) => entry.name === baseName(path))?.size
  const waiting = asking && size === undefined && (!listing || (Boolean(listing.loading) && listing.entries.length === 0 && !listing.error))
  if (!waiting) settled.current = key
  return {
    size,
    waiting,
    held: !read && opened !== key && (size ?? 0) > askAbove,
    open: () => setOpened(key),
  }
}
