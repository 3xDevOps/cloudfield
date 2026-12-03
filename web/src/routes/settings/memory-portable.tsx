import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { Code, CodeBlock } from '@/components/ui/code'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { type Api, readFileBase64 } from '@/lib/api'
import { saveFile } from '@/lib/download'
import { errorSentence, formatBytes } from '@/lib/format'
import type { MemberExportResult, MemberImportItem, MemberImportResult, PortableSection } from '@/lib/types'
import { SettingRow, SettingsSection } from '@/routes/settings/layout'
import { useStore } from '@/store'

/** portable.MaxBytes: the server refuses a larger file whole. */
const maxFileBytes = 4 << 20
const leaveOut = 'leave'

type Saved = { name: string; size: number; sha256: string }

function counted(n: number, noun: string): string {
  return `${n} ${noun}${n === 1 ? '' : 's'}`
}

function today(): string {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

async function sha256(bytes: Uint8Array<ArrayBuffer>): Promise<string> {
  if (!crypto.subtle) throw new Error('this page is not a secure context, so the browser cannot check the file’s SHA-256; open the dashboard over https or on localhost. Nothing was saved')
  return Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)), (b) => b.toString(16).padStart(2, '0')).join('')
}

/** Settings › Memory › Export and import: the member's portable file. The file stays in this component's state only. */
export function PortableSection({ client, onImported }: { client: Api; onImported: () => void }) {
  const [exporting, setExporting] = useState(false)
  const [saved, setSaved] = useState<Saved | null>(null)
  const [file, setFile] = useState<File | null>(null)
  const picker = useRef<HTMLInputElement>(null)
  return (
    <>
      <SettingsSection title="Export and import" id="export-import">
        <SettingRow
          label="One file with your preferences and the team-memory notes you typed"
          help="Not a full copy of your data: no sessions, transcripts, files or sign-ins."
          control={(
            <>
              <Button variant="secondary" size="sm" onClick={() => setExporting(true)}>Export…</Button>
              <Button variant="secondary" size="sm" onClick={() => picker.current?.click()}>Import…</Button>
            </>
          )}
        >
          {saved && (
            <p role="status" className="min-w-0 text-ui-sm break-all text-muted">
              Saved {saved.name} ({formatBytes(saved.size)}), SHA-256 <Code>{saved.sha256}</Code>. Forgetting a preference here later does not change the file.
            </p>
          )}
        </SettingRow>
      </SettingsSection>
      <input
        ref={picker}
        type="file"
        accept=".json,application/json"
        aria-label="Export file to import"
        hidden
        onChange={(event) => {
          setFile(event.target.files?.[0] ?? null)
          event.target.value = ''
        }}
      />
      {exporting && <ExportDialog client={client} onClose={() => setExporting(false)} onSaved={(next) => { setSaved(next); setExporting(false) }} />}
      {file && <ImportDialog key={`${file.name}:${file.lastModified}`} client={client} file={file} onClose={() => setFile(null)} onImported={onImported} />}
    </>
  )
}

const sectionRows: { section: PortableSection; label: string; help?: string }[] = [
  { section: 'preferences', label: 'Preferences', help: 'On and off, each with its workspace.' },
  { section: 'notes', label: 'Your team-memory notes', help: 'Notes you typed, in workspaces you reach.' },
]

export function ExportDialog({ client, onClose, onSaved }: { client: Api; onClose: () => void; onSaved: (saved: Saved) => void }) {
  const [only, setOnly] = useState<PortableSection[]>(['preferences', 'notes'])
  const [counts, setCounts] = useState<MemberExportResult | null>(null)
  const [plan, setPlan] = useState<MemberExportResult | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const name = `cloudfield-export-${today()}.json`

  useEffect(() => {
    setPlan(null)
    setError(null)
    if (only.length === 0) return
    let live = true
    client.memberExport({ only, dry_run: true }).then(
      (result) => {
        if (!live) return
        setPlan(result)
        setCounts((first) => first ?? result)
      },
      (err: unknown) => live && setError(errorSentence(err)),
    )
    return () => {
      live = false
    }
  }, [client, only])

  const download = async () => {
    setBusy(true)
    setError(null)
    try {
      const result = await client.memberExport({ only })
      const bytes = Uint8Array.from(atob(result.content_base64 ?? ''), (char) => char.charCodeAt(0))
      const sum = await sha256(bytes)
      if (sum !== result.sha256) throw new Error(`the file arrived damaged: its SHA-256 is ${sum}, the server sent ${result.sha256}; nothing was saved`)
      saveFile(new Blob([bytes], { type: 'application/json' }), name)
      onSaved({ name, size: bytes.length, sha256: sum })
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }

  const secrets = plan?.left_out.filter((l) => l.reason.startsWith('secret detected at ')).length ?? 0
  const count = (section: PortableSection) => {
    if (!counts) return ''
    if (section === 'preferences') return String(counts.preferences)
    return counts.notes > 0 ? `${counts.notes} in ${counted(counts.note_workspaces, 'workspace')}` : '0'
  }
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="grid-cols-[minmax(0,1fr)]">
        <DialogHeader>
          <DialogTitle>Export</DialogTitle>
          <DialogDescription>One readable JSON file. Only you can make it; keep it somewhere you trust.</DialogDescription>
        </DialogHeader>
        <InsetList aria-label="Sections">
          {sectionRows.map(({ section, label, help }) => (
            <InsetListItem key={section}>
              <Checkbox
                id={`export-${section}`}
                checked={only.includes(section)}
                onCheckedChange={(checked) => setOnly((current) => sectionRows.map((r) => r.section).filter((s) => (s === section ? checked === true : current.includes(s))))}
              />
              <label htmlFor={`export-${section}`} className="flex min-w-0 flex-1 flex-col">
                <span className="text-ui font-medium text-text">{label}</span>
                {help && <span className="text-ui-sm text-muted">{help}</span>}
              </label>
              <span className="text-ui-sm text-muted tabular-nums">{count(section)}</span>
            </InsetListItem>
          ))}
        </InsetList>
        {!plan && !error && only.length > 0 && <Skeleton className="h-10" />}
        {plan && plan.left_out.length > 0 && (
          <div className="flex min-w-0 flex-col gap-1">
            <p className="text-ui font-medium text-text">Left out · {plan.left_out.length}</p>
            <CodeBlock>{plan.left_out.map((l) => `${l.item}: ${l.reason}`).join('\n')}</CodeBlock>
          </div>
        )}
        {plan && (
          <div className="flex flex-col gap-1 text-ui-sm text-muted">
            <p>Never included: {plan.never_included.join(', ')}.</p>
            <p>Secret scan: {`${plan.scan.scanner} ${plan.scan.version}`.trim()}, {counted(secrets, 'item')} left out. It finds what its rules find, not every secret.</p>
          </div>
        )}
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        <DialogFooter>
          <Button variant="secondary" onClick={onClose}>Cancel</Button>
          <Button disabled={busy || !plan} onClick={() => void download()}>
            {busy ? 'Downloading…' : `Download ${name}${plan ? ` (${formatBytes(plan.size)})` : ''}`}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

const previewWords = { add: 'Add', skip: 'Skip', leave: 'Leave out' }
const doneWords = { add: 'Added', skip: 'Skipped', leave: 'Left out' }
const tallyWords = { add: 'to add', skip: 'to skip', leave: 'to leave out' }

export function ImportDialog({ client, file, onClose, onImported }: { client: Api; file: File; onClose: () => void; onImported: () => void }) {
  const workspaces = useStore((s) => s.workspaces)
  const [content, setContent] = useState<string | null>(null)
  const [names, setNames] = useState<Record<string, string> | null>(null)
  const [mapping, setMapping] = useState<Record<string, string>>({})
  const [preview, setPreview] = useState<{ asked: Record<string, string>; result: MemberImportResult } | null>(null)
  const [done, setDone] = useState<MemberImportResult | null>(null)
  const [pinned, setPinned] = useState<Record<string, boolean>>({})
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const reached = useMemo(() => Object.values(workspaces).sort((a, b) => a.name.localeCompare(b.name)), [workspaces])
  const named = (name: string) => reached.filter((w) => w.name === name)

  useEffect(() => {
    if (file.size > maxFileBytes) {
      setError(`${file.name} is ${file.size} bytes, over the ${maxFileBytes}-byte limit of an export file`)
      return
    }
    let live = true
    readFileBase64(file).then((b64) => live && setContent(b64), (err: unknown) => live && setError(errorSentence(err)))
    return () => {
      live = false
    }
  }, [file])

  const workspacesParam = useMemo(() => Object.fromEntries(Object.entries(mapping).filter(([, to]) => to !== leaveOut)), [mapping])
  useEffect(() => {
    if (content === null || done) return
    let live = true
    setError(null)
    client.memberImport({ content_base64: content, workspaces: workspacesParam, dry_run: true }).then(
      (result) => {
        if (!live) return
        setPreview({ asked: workspacesParam, result })
        // The first preview has no mapping, so its names are the file's own.
        setNames((first) => first ?? Object.fromEntries(result.items.filter((it) => it.workspace).map((it) => [it.item, it.workspace!])))
      },
      (err: unknown) => live && setError(errorSentence(err)),
    )
    return () => {
      live = false
    }
  }, [client, content, workspacesParam, done])

  const unmatched = useMemo(() => {
    if (!names || !preview) return []
    const out = new Set<string>()
    for (const it of preview.result.items) {
      const name = names[it.item]
      if (name && (it.outcome === 'leave' || mapping[name]) && reached.filter((w) => w.name === name).length !== 1) out.add(name)
    }
    return [...out]
  }, [names, preview, mapping, reached])

  const run = async () => {
    if (content === null) return
    setBusy(true)
    setError(null)
    try {
      setDone(await client.memberImport({ content_base64: content, workspaces: workspacesParam }))
      setContent(null)
      onImported()
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      setBusy(false)
    }
  }

  const pin = async (it: MemberImportItem) => {
    const name = names?.[it.item] ?? ''
    const workspaceID = workspacesParam[name] && workspaces[workspacesParam[name]] ? workspacesParam[name] : named(it.workspace ?? '')[0]?.id
    if (!workspaceID || !it.id) return
    setError(null)
    try {
      await client.memoryPin(workspaceID, it.id, 'member')
      setPinned((current) => ({ ...current, [it.item]: true }))
    } catch (err) {
      setError(errorSentence(err))
    }
  }

  const shown = done ?? preview?.result
  const fresh = preview?.asked === workspacesParam
  const adds = preview?.result.items.filter((it) => it.outcome === 'add').length ?? 0
  const words = done ? doneWords : previewWords
  const groups = shown
    ? [
        { title: 'Preferences', items: shown.items.filter((it) => it.item.startsWith('preference ')) },
        { title: 'Team-memory notes', items: shown.items.filter((it) => it.item.startsWith('note ')) },
      ].filter((g) => g.items.length > 0)
    : []
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="grid-cols-[minmax(0,1fr)] md:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{done ? 'Imported' : 'Import'}</DialogTitle>
          <DialogDescription>
            {shown ? `From ${file.name}, exported ${shown.exported_at.slice(0, 10)}, format ${shown.version}. ` : `From ${file.name}. `}
            {done ? summary(done) : 'Nothing is saved until you select Import.'}
          </DialogDescription>
        </DialogHeader>
        {!shown && !error && <Skeleton className="h-24" />}
        {!done && unmatched.length > 0 && (
          <div className="flex min-w-0 flex-col gap-2">
            <p className="text-ui font-medium text-text">Workspaces in the file</p>
            <InsetList aria-label="Workspaces in the file">
              {unmatched.map((name) => (
                <WorkspaceChoice key={name} name={name} count={named(name).length} reached={reached} value={mapping[name]} onChange={(to) => setMapping((current) => ({ ...current, [name]: to }))} />
              ))}
            </InsetList>
          </div>
        )}
        {groups.map((group) => {
          const tally = (['add', 'skip', 'leave'] as const)
            .map((outcome) => [group.items.filter((it) => it.outcome === outcome).length, (done ? doneWords : tallyWords)[outcome].toLowerCase()] as const)
            .filter(([n], i) => n > 0 || i === 0)
            .map(([n, word]) => `${n} ${word}`)
            .join(', ')
          return (
            <div key={group.title} className="flex min-w-0 flex-col gap-2">
              <p className="flex justify-between gap-2 text-ui font-medium text-text">
                {group.title}
                <span className="text-ui-sm font-normal text-muted tabular-nums">{tally}</span>
              </p>
              <InsetList aria-label={group.title}>
                {group.items.map((it) => (
                  <InsetListItem key={it.item} className="flex-wrap items-start">
                    <div className="flex min-w-0 flex-[1_1_12rem] flex-col gap-1">
                      <span className={it.text ? 'text-ui break-words text-text' : 'text-ui text-muted'}>{it.text ?? `${it.item}, text not shown`}</span>
                      <span className="flex flex-wrap gap-1">
                        {it.workspace && <Badge>{it.item.startsWith('note ') ? `${it.kind} in ${it.workspace}` : it.workspace}</Badge>}
                        {it.item.startsWith('preference ') && !it.enabled && <Badge>turned off</Badge>}
                        {it.pinned_for_me && <Badge>{pinned[it.item] ? 'pinned for you' : 'was pinned for you'}</Badge>}
                      </span>
                      {it.reason && <span className="text-ui-sm break-words text-muted">{it.reason}</span>}
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      {done && it.outcome === 'add' && it.pinned_for_me && !pinned[it.item] && <Button size="sm" variant="secondary" onClick={() => void pin(it)}>Pin for me</Button>}
                      <Badge tone={it.outcome === 'add' ? 'done' : 'neutral'}>{words[it.outcome]}</Badge>
                    </div>
                  </InsetListItem>
                ))}
              </InsetList>
            </div>
          )
        })}
        {shown && shown.items.some((it) => it.item.startsWith('note ') && it.outcome === 'add') && (
          <p className="text-ui-sm text-muted">Imported notes are yours, unpinned, and readable by everyone in their workspace.</p>
        )}
        {shown && shown.left_alone.length > 0 && <p className="text-ui-sm text-muted">Left alone, since this server does not read them: {shown.left_alone.join(', ')}.</p>}
        {shown && shown.items.length === 0 && <p className="text-ui text-muted">The file holds no preferences or notes.</p>}
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        <DialogFooter>
          {done ? (
            <Button onClick={onClose}>Done</Button>
          ) : (
            <>
              <Button variant="secondary" onClick={onClose}>Cancel</Button>
              <Button disabled={busy || adds === 0 || content === null || !fresh} onClick={() => void run()}>{busy ? 'Importing…' : `Import ${counted(adds, 'item')}`}</Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function summary(result: MemberImportResult): string {
  const added = (prefix: string) => result.items.filter((it) => it.outcome === 'add' && it.item.startsWith(prefix)).length
  return `Added ${counted(added('preference '), 'preference')} and ${counted(added('note '), 'note')}.`
}

function WorkspaceChoice({ name, count, reached, value, onChange }: {
  name: string
  count: number
  reached: { id: string; name: string }[]
  value: string | undefined
  onChange: (to: string) => void
}) {
  const id = useId()
  return (
    <InsetListItem className="flex-wrap">
      <label htmlFor={id} className="flex min-w-0 flex-[1_1_10rem] flex-col">
        <span className="text-ui text-text">“{name}”</span>
        <span className="text-ui-sm text-muted">{count === 0 ? 'No workspace you reach has this name.' : `${count} workspaces you reach have this name.`}</span>
      </label>
      <Select value={value ?? ''} onValueChange={onChange}>
        <SelectTrigger id={id} className="w-56 max-w-full">
          <SelectValue placeholder="Choose a workspace" />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={leaveOut}>Leave its items out</SelectItem>
          {reached.map((w) => (
            <SelectItem key={w.id} value={w.id}>{reached.filter((o) => o.name === w.name).length > 1 ? `${w.name} · ${w.id}` : w.name}</SelectItem>
          ))}
        </SelectContent>
      </Select>
    </InsetListItem>
  )
}
