import { Zip, ZipDeflate } from 'fflate'
import type { FileTreeEntry } from '@/lib/types'
import type { FileOps } from '@/routes/files/ops'
import { baseName, childPath, parentPath } from '@/routes/files/sources'

/** A zip is built in the browser's memory, so it holds at most this much. */
const zipLimit = 256 << 20

/** A selected entry and where it sits. */
export type Item = FileTreeEntry & { path: string }

interface ZipProgress {
  at: number
  of: number
  name: string
  done: number
  total: number
}

export const bytesOf = (base64: string) => Uint8Array.from(atob(base64), (char) => char.charCodeAt(0))

/** The folder every path is in; names inside a zip start below it. */
function commonParent(paths: string[]): string {
  const dirs = paths.map((path) => parentPath(path).split('/').filter(Boolean))
  const first = dirs[0] ?? []
  const prefix = (dir: string[], length: number) => dir.slice(0, length).join('/')
  return first.filter((_, index) => dirs.every((dir) => prefix(dir, index + 1) === prefix(first, index + 1))).join('/')
}

export const zipName = (paths: string[]) => `${paths.length === 1 ? baseName(paths[0]!) : baseName(commonParent(paths)) || 'files'}.zip`

/** Lists every folder under `items`, then downloads and deflates one file at
 * a time. Symlinks and credential files are left out. */
export async function zipItems(ops: FileOps, items: Item[], signal: AbortSignal, onProgress: (progress: ZipProgress) => void): Promise<Blob> {
  const files: Item[] = []
  let total = 0
  const take = (item: Item) => {
    if (item.kind !== 'file' || item.locked) return
    files.push(item)
    total += item.size
    if (total > zipLimit) throw new Error(`These files are over the ${zipLimit >> 20} MiB a zip download holds. Download fewer at a time.`)
  }
  const walk = async (dir: string) => {
    for (const entry of await ops.list(dir)) {
      if (signal.aborted) return
      const item = { ...entry, path: childPath(dir, entry.name) }
      if (entry.kind === 'dir') await walk(item.path)
      else take(item)
    }
  }
  for (const item of items) {
    if (item.kind === 'dir') await walk(item.path)
    else take(item)
  }
  if (files.length === 0) throw new Error('No files to zip. Empty folders, symlinks and credential files are left out.')
  const base = commonParent(items.map((item) => item.path))
  const chunks: Uint8Array<ArrayBuffer>[] = []
  const zip = new Zip((err, data) => {
    if (err) throw err
    chunks.push(data)
  })
  let done = 0
  for (const [index, file] of files.entries()) {
    signal.throwIfAborted()
    onProgress({ at: index + 1, of: files.length, name: file.path, done, total })
    const entry = new ZipDeflate(base ? file.path.slice(base.length + 1) : file.path)
    zip.add(entry)
    entry.push(bytesOf((await ops.download(file.path)).content_base64), true)
    done += file.size
  }
  signal.throwIfAborted()
  zip.end()
  return new Blob(chunks, { type: 'application/zip' })
}
