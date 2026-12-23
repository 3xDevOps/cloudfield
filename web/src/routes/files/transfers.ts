import { useRef, useState } from 'react'
import { toast } from 'sonner'
import { ApiError, readFileBase64 } from '@/lib/api'
import { decodeBase64 } from '@/lib/base64'
import { saveFile } from '@/lib/download'
import { errorSentence } from '@/lib/format'
import { holdWhile, useHoldRestart } from '@/lib/unsent'
import type { FileOps } from '@/routes/files/ops'
import { baseName, childPath, parentPath } from '@/routes/files/sources'
import { type Item, zipItems, zipName } from '@/routes/files/zip'
import { sameIdentity } from '@/store'

/** The server's per-file ceiling, checked here so a larger file is never read. */
const maxUploadBytes = 64 << 20

/** One file and where it lands, relative to the folder it was dropped on. */
export interface Upload {
  file: File
  path: string
}

export interface Progress {
  verb: 'Uploading' | 'Zipping' | 'Downloading'
  /** The file in flight, counted from one; zero while folders are read. */
  at: number
  of: number
  name: string
  /** Bytes of the files already finished. */
  done: number
  total: number
  /** The folder an upload goes to, as the scope shows it. */
  to?: string
}

export interface TransferState {
  progress: Progress | null
  /** Files the server already has, waiting for Replace, Keep both or Skip. */
  conflicts: { ops: FileOps; dir: string; uploads: Upload[] } | null
  /** One sentence per file that was not uploaded, naming its path. */
  failures: string[]
  notice: string | null
}

export type Resolution = 'replace' | 'keep' | 'skip'

/** `name (n).ext`, the copy Keep both makes beside a file that exists. */
export function copyName(path: string, n: number): string {
  const name = baseName(path)
  const dot = name.indexOf('.', 1)
  return childPath(parentPath(path), dot < 0 ? `${name} (${n})` : `${name.slice(0, dot)} (${n})${name.slice(dot)}`)
}

function entryFile(entry: FileSystemFileEntry): Promise<File> {
  return new Promise((resolve, reject) => entry.file(resolve, reject))
}

async function walk(entry: FileSystemEntry, dir: string, out: Upload[], signal: AbortSignal): Promise<void> {
  const path = childPath(dir, entry.name)
  if (entry.isFile) {
    out.push({ file: await entryFile(entry as FileSystemFileEntry), path })
    return
  }
  const reader = (entry as FileSystemDirectoryEntry).createReader()
  // readEntries returns a directory in batches and an empty one at its end.
  for (;;) {
    const batch = await new Promise<FileSystemEntry[]>((resolve, reject) => reader.readEntries(resolve, reject))
    if (batch.length === 0 || signal.aborted) return
    for (const child of batch) await walk(child, path, out, signal)
  }
}

/** The files of a drop, with dropped folders walked so their structure is
 * kept; the walk stops once `signal` aborts. A file dragged out of another
 * application has no entry, only its bytes. Both are taken before the walk: a
 * drop's items are gone once its handler returns. */
export function droppedUploads(data: DataTransfer): (signal: AbortSignal) => Promise<Upload[]> {
  const dropped = [...data.items]
    .filter((item) => item.kind === 'file')
    .map((item) => item.webkitGetAsEntry() ?? item.getAsFile())
  return async (signal) => {
    const out: Upload[] = []
    for (const item of dropped) {
      if (item instanceof File) out.push({ file: item, path: item.name })
      else if (item) await walk(item, '', out, signal)
    }
    return out
  }
}

type Batch = Upload[] | ReturnType<typeof droppedUploads>

const conflict = (err: unknown) => err instanceof ApiError && err.status === 409

async function keepBoth(ops: FileOps, path: string, content: string, signal: AbortSignal) {
  for (let n = 1; ; n++) {
    try {
      return await ops.upload!(copyName(path, n), content, false, signal)
    } catch (err) {
      if (!conflict(err) || n >= 99) throw err
    }
  }
}

/** Every upload and download of one explorer, one at a time. Uploads send
 * one file per call, so progress counts finished files. A file the server
 * already has is collected and asked about once the rest are sent. */
export function useTransfers() {
  const [state, setState] = useState<TransferState>({ progress: null, conflicts: null, failures: [], notice: null })
  const abort = useRef<AbortController | null>(null)
  const busy = state.progress !== null || state.conflicts !== null

  useHoldRestart(state.conflicts !== null)

  const begin = (progress: Progress) => {
    abort.current = new AbortController()
    setState((s) => ({ ...s, notice: null, progress }))
    return abort.current.signal
  }

  const send = async (ops: FileOps, dir: string, batch: Batch, mode: 'new' | 'replace' | 'keep') => {
    // Walking a folder and reading a file both outlast a change of member,
    // and the bytes must not follow to the next one's files.
    const same = sameIdentity()
    const signal = begin({ verb: 'Uploading', at: 0, of: 0, name: '', done: 0, total: 0 })
    const conflicts: Upload[] = []
    const failures: string[] = []
    let uploads: Upload[] = []
    try {
      uploads = typeof batch === 'function' ? await batch(signal) : batch
    } catch (err) {
      failures.push(errorSentence(err))
    }
    if (!same()) return
    const total = uploads.reduce((sum, upload) => sum + upload.file.size, 0)
    const to = dir ? ops.shown(dir) : ops.rootLabel
    let done = 0
    let current = ''
    for (const [index, upload] of uploads.entries()) {
      if (signal.aborted) break
      const path = childPath(dir, upload.path)
      current = upload.path
      setState((s) => ({ ...s, conflicts: null, progress: { verb: 'Uploading', at: index + 1, of: uploads.length, name: upload.path, done, total, to } }))
      try {
        if (upload.file.size > maxUploadBytes) throw new Error(`${path} is over the 64 MiB limit`)
        // Safari reads an empty file as a data URL with no payload separator.
        const content = upload.file.size === 0 ? '' : await readFileBase64(upload.file)
        if (!same()) return
        if (mode === 'keep') await keepBoth(ops, path, content, signal)
        else await ops.upload!(path, content, mode === 'replace', signal)
      } catch (err) {
        if (signal.aborted) break
        const reason = errorSentence(err)
        if (mode === 'new' && conflict(err)) conflicts.push(upload)
        else failures.push(reason.startsWith(path) ? reason : `${path}: ${reason}`)
      }
      if (!same()) return
      done += upload.file.size
    }
    if (uploads.length > 0) ops.refresh()
    setState((s) => ({
      progress: null,
      conflicts: !signal.aborted && conflicts.length > 0 ? { ops, dir, uploads: conflicts } : null,
      failures: [...s.failures, ...failures],
      notice: !signal.aborted ? null : current ? `Upload cancelled. ${current} may still have landed; the files after it were not sent.` : 'Upload cancelled. Nothing was sent.',
    }))
  }

  const download = async (ops: FileOps, items: Item[]) => {
    const same = sameIdentity()
    const single = items.length === 1 && items[0]!.kind === 'file' ? items[0]! : null
    const name = single ? baseName(single.path) : zipName(items.map((item) => item.path))
    const signal = begin({ verb: single ? 'Downloading' : 'Zipping', at: 0, of: 0, name, done: 0, total: 0 })
    try {
      const blob = single
        ? new Blob([decodeBase64((await ops.download(single.path)).content_base64)], { type: 'application/octet-stream' })
        : await zipItems(ops, items, signal, (progress) => setState((s) => ({ ...s, progress: { verb: 'Zipping', ...progress } })))
      if (same() && !signal.aborted) saveFile(blob, name)
    } catch (err) {
      if (same() && !signal.aborted) toast.error(errorSentence(err))
    } finally {
      if (!signal.aborted) setState((s) => ({ ...s, progress: null }))
    }
  }

  return {
    state,
    busy,
    /** Takes the batch at once, before a dropped folder has been walked. */
    upload: (ops: FileOps, dir: string, batch: Batch) => {
      if (!busy) void holdWhile(send(ops, dir, batch, 'new'))
    },
    resolve: (choice: Resolution) => {
      const { conflicts } = state
      if (!conflicts) return
      if (choice === 'skip') setState((s) => ({ ...s, conflicts: null }))
      else void holdWhile(send(conflicts.ops, conflicts.dir, conflicts.uploads, choice))
    },
    download: (ops: FileOps, items: Item[]) => {
      if (!busy) void download(ops, items)
    },
    cancel: () => {
      abort.current?.abort()
      // A download cannot stop the call in flight, so its status goes at once and the answer is dropped.
      if (state.progress?.verb !== 'Uploading') setState((s) => ({ ...s, progress: null }))
    },
    dismiss: () => setState((s) => ({ ...s, failures: [], notice: null })),
  }
}
