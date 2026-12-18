import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { strFromU8, strToU8, unzipSync, zipSync } from 'fflate'
import { ChevronRight, FolderOpen } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, stickyFooterClass } from '@/components/ui/dialog'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import type { Api } from '@/lib/api'
import { saveFile } from '@/lib/download'
import { errorSentence } from '@/lib/format'
import type { MemoryFile, MemoryPushItem, MemoryPushResult } from '@/lib/memory-types'
import { cn } from '@/lib/utils'
import { parsePatch } from '@/routes/diff/parse'
import { FilePatch } from '@/routes/diff/patch-view'
import { SettingRow, SettingsSection } from '@/routes/settings/layout'
import { today } from '@/routes/settings/memory-portable'
import { useStore } from '@/store'

export const filesKey = ':files'
export const filesTitle = 'Memory as files'

/** The server's bounds on one push. */
const maxFiles = 1050
const maxBytes = 4 << 20
const tooBig = 'assistant.memory.push: a push takes at most 1,050 files and 4 MiB'

const exportWords = 'Downloads your memory as Markdown files on this device. Cloudfield keeps no copy of the download.'
const pushWords = 'Edits to your entries are saved as new versions. New files are kept apart until you keep them. Rules and decisions are changed only on their pages. Push never deletes or forgets anything.'

/** A file name or folder starting with a dot, such as .git or .DS_Store, is not part of the memory. */
const hidden = (path: string) => path.split('/').some((part) => part.startsWith('.') || part === '__MACOSX')

/** A zip's files; a zip of the folder itself has every path under one top folder, which is dropped. Its count and sizes, measured after that, are checked before anything is inflated. */
export function zipFiles(bytes: Uint8Array): MemoryFile[] {
  const listed: { name: string; size: number }[] = []
  unzipSync(bytes, {
    filter: (f) => {
      if (!f.name.endsWith('/') && !hidden(f.name)) listed.push({ name: f.name, size: f.originalSize })
      return false
    },
  })
  const names = listed.map((f) => f.name)
  const tops = new Set(names.map((name) => name.split('/')[0]))
  const nested = tops.size === 1 && names.every((name) => name.split('/').length > 2)
  const path = (name: string) => (nested ? name.slice(name.indexOf('/') + 1) : name)
  const size = listed.reduce((n, f) => n + path(f.name).length + f.size, 0)
  if (listed.length > maxFiles || size > maxBytes) throw new Error(tooBig)
  const twice = names.find((name, i) => names.indexOf(name) !== i)
  if (twice !== undefined) throw new Error(`the folder holds ${path(twice)} twice`)
  const entries = Object.entries(unzipSync(bytes, { filter: (f) => !f.name.endsWith('/') && !hidden(f.name) }))
  return entries.map(([name, data]) => ({ path: path(name), content: strFromU8(data) }))
}

/** A picked folder's files, their paths below the picked folder. */
async function folderFiles(list: FileList): Promise<MemoryFile[]> {
  const picked = Array.from(list).map((f) => ({ file: f, path: f.webkitRelativePath.slice(f.webkitRelativePath.indexOf('/') + 1) }))
  return Promise.all(picked.filter((f) => !hidden(f.path)).map(async (f) => ({ path: f.path, content: await f.file.text() })))
}

function bounded(files: MemoryFile[]): MemoryFile[] {
  const size = files.reduce((n, f) => n + f.path.length + new TextEncoder().encode(f.content).length, 0)
  if (files.length > maxFiles || size > maxBytes) throw new Error(tooBig)
  return files.sort((a, b) => (a.path < b.path ? -1 : 1))
}

const count = (items: MemoryPushItem[], outcome: MemoryPushItem['outcome']) => items.filter((i) => i.outcome === outcome).length

export function pushCounts(items: MemoryPushItem[]): string {
  const edits = count(items, 'edit')
  return `${count(items, 'unchanged')} unchanged · ${edits} ${edits === 1 ? 'edit' : 'edits'} · ${count(items, 'new')} new · ${count(items, 'refused')} refused`
}

/** The words after a push; nothing written reads as nothing changed. */
export function pushedWords(items: MemoryPushItem[]): string {
  const edits = count(items, 'edit')
  const added = count(items, 'new')
  if (edits + added === 0) return 'Nothing changed: the folder matches your memory.'
  return `Pushed: ${edits} ${edits === 1 ? 'edit' : 'edits'} saved, ${added} ${added === 1 ? 'new entry' : 'new entries'} kept apart for your review.`
}

/** Settings › Memory › Memory as files: export the memory as a zip of Markdown files, and push a folder or zip back after a preview. */
export function MemoryFilesSection({ client, phone, onPushed, onReview }: { client: Api; phone: boolean; onPushed: () => void; onReview: () => void }) {
  const [privateToo, setPrivateToo] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [files, setFiles] = useState<MemoryFile[] | null>(null)
  const [done, setDone] = useState<MemoryPushItem[] | null>(null)
  const picker = useRef<HTMLInputElement>(null)
  const privateID = useId()

  const exportFolder = async () => {
    setError(null)
    setBusy(true)
    try {
      const res = await client.assistantMemoryExport({ private: privateToo })
      const zip = zipSync(Object.fromEntries(res.files.map((f) => [f.path, strToU8(f.content)])))
      saveFile(new Blob([zip], { type: 'application/zip' }), `cloudfield-memory-${today()}.zip`)
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }

  const picked = async (list: FileList | null) => {
    setError(null)
    setDone(null)
    if (!list || list.length === 0) return
    try {
      const zip = list.length === 1 && list[0]!.name.toLowerCase().endsWith('.zip') && !list[0]!.webkitRelativePath
      setFiles(bounded(zip ? zipFiles(new Uint8Array(await list[0]!.arrayBuffer())) : await folderFiles(list)))
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      if (picker.current) picker.current.value = ''
    }
  }

  const added = done ? count(done, 'new') : 0
  return (
    <SettingsSection title={filesTitle} id="memory-files">
      <SettingRow
        label={exportWords}
        stackControl
        control={(
          <div className="flex flex-wrap items-center gap-3">
            <span className="flex min-h-11 items-center gap-2">
              <Checkbox id={privateID} checked={privateToo} onCheckedChange={(checked) => setPrivateToo(checked === true)} />
              <label htmlFor={privateID} className="text-ui text-text">Include private notes</label>
            </span>
            <Button variant="secondary" size="sm" disabled={busy} onClick={() => void exportFolder()}>Export as folder</Button>
          </div>
        )}
      />
      <SettingRow
        label={pushWords}
        stackControl
        control={<Button variant="secondary" size="sm" onClick={() => picker.current?.click()}>Push a folder…</Button>}
      >
        {/* A phone browser picks files, not folders: it takes the downloaded .zip. */}
        <input
          ref={picker}
          type="file"
          hidden
          data-testid="memory-folder-picker"
          {...(phone ? { accept: '.zip,application/zip' } : ({ webkitdirectory: '', multiple: true } as Record<string, unknown>))}
          onChange={(e) => void picked(e.target.files)}
        />
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        {done && (
          <div role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1 text-ui-sm text-muted">
            <span>{pushedWords(done)}</span>
            {added > 0 && <Button variant="link" className="text-ui-sm" onClick={onReview}>Review</Button>}
          </div>
        )}
      </SettingRow>
      {files && (
        <PushDialog
          client={client}
          files={files}
          phone={phone}
          onClose={() => setFiles(null)}
          onPushed={(items) => {
            setFiles(null)
            setDone(items)
            onPushed()
          }}
        />
      )}
    </SettingsSection>
  )
}

function PushRow({ item, phone }: { item: MemoryPushItem; phone: boolean }) {
  const file = useMemo(() => (item.patch ? parsePatch(item.patch)[0] : undefined), [item.patch])
  return (
    <li data-push-row={item.path} className="flex min-w-0 flex-col gap-1.5 py-2">
      <div className={cn('flex min-w-0 gap-x-2', phone ? 'flex-col' : 'items-baseline justify-between')}>
        <span className="min-w-0 font-code text-ui-sm break-all text-text">{item.path}</span>
        <span className={cn('shrink-0 text-ui-sm', item.outcome === 'refused' ? 'text-state-failed' : 'text-muted')}>{item.outcome}</span>
      </div>
      {item.reason && <p className="text-ui-sm text-muted">{item.reason}</p>}
      {file && (
        <div className="min-w-0 overflow-x-auto rounded-panel border border-seam">
          <FilePatch file={file} wrap={!phone} wrapWords={!phone} />
        </div>
      )}
    </li>
  )
}

/** The server's preview of a pushed folder: the counts, then a row per file that is not unchanged. Push writes exactly what it showed, or nothing. */
function PushDialog({ client, files, phone, onClose, onPushed }: { client: Api; files: MemoryFile[]; phone: boolean; onClose: () => void; onPushed: (items: MemoryPushItem[]) => void }) {
  const [preview, setPreview] = useState<MemoryPushResult | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [member] = useState(() => useStore.getState().info?.member?.id)
  useEffect(() => {
    let live = true
    client.assistantMemoryPush({ files, dry_run: true, expected_member_id: member }).then((p) => live && setPreview(p), (err: unknown) => live && setError(errorSentence(err)))
    return () => {
      live = false
    }
  }, [client, files, member])
  const items = preview?.items ?? []
  const shown = items.filter((i) => i.outcome !== 'unchanged')
  const refused = count(items, 'refused') > 0
  const changes = count(items, 'edit') + count(items, 'new') > 0

  const push = async () => {
    if (!preview) return
    setBusy(true)
    setError(null)
    try {
      const res = await client.assistantMemoryPush({ files, plan: preview.plan, expected_member_id: member })
      onPushed(res.items)
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(next) => !next && !busy && onClose()}>
      <DialogContent className="grid-cols-[minmax(0,1fr)] md:max-w-3xl" showCloseButton={!busy}>
        <DialogHeader>
          <DialogTitle>Push a folder</DialogTitle>
          <DialogDescription>{preview ? pushCounts(items) : `Reading ${files.length} files…`}</DialogDescription>
        </DialogHeader>
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        {preview && !changes && !refused && <p className="text-ui-sm text-muted">Nothing changed: the folder matches your memory.</p>}
        {shown.length > 0 && (
          <ul aria-label="Files that change" className="flex min-w-0 flex-col divide-y divide-seam">
            {shown.map((item) => <PushRow key={item.path} item={item} phone={phone} />)}
          </ul>
        )}
        <DialogFooter className={stickyFooterClass}>
          <Button variant="secondary" disabled={busy} onClick={onClose}>Cancel</Button>
          <Button disabled={!preview || refused || !changes || busy} onClick={() => void push()}>Push</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

/** A phone: the section as one row of the Memory list, which opens it as a page. */
export function MemoryFilesRow({ onOpen }: { onOpen: () => void }) {
  return (
    <InsetList aria-label={filesTitle}>
      <InsetListItem onOpen={onOpen} className="min-h-11 py-0">
        <span aria-hidden className="flex min-w-0 flex-1 items-center gap-3">
          <FolderOpen className="size-4 shrink-0 text-muted" />
          <span className="min-w-0 flex-1 text-ui text-text">{filesTitle}</span>
        </span>
        <span className="sr-only">{filesTitle}</span>
        <ChevronRight aria-hidden className="size-4 text-muted" />
      </InsetListItem>
    </InsetList>
  )
}
