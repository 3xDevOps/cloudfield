import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { TriangleAlert } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { Code, CodeBlock } from '@/components/ui/code'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { ApiError, type Api, readFileBase64 } from '@/lib/api'
import { saveFile } from '@/lib/download'
import { errorSentence, formatBytes } from '@/lib/format'
import type { MemberExportResult, MemberImportItem, MemberImportResult, PortableSection } from '@/lib/types'
import { SettingRow, SettingsSection } from '@/routes/settings/layout'
import { useStore } from '@/store'

/** portable.MaxBytes: the server refuses a larger file whole. */
const maxFileBytes = 4 << 20
const leaveOut = 'leave'
const codeConflict = -32003
/** "Already here" rows past this many fold behind their count. */
const shownAlready = 3

// The footer stays at the dialog's bottom edge over a long list; the
// negative offset and margins reach over the dialog's own bottom padding.
const stickyFooter = 'sticky -bottom-4 z-10 -mx-4 -mb-4 border-t border-seam bg-raised px-4 pt-3 pb-4 max-md:-bottom-[calc(1rem+env(safe-area-inset-bottom))] max-md:-mb-[calc(1rem+env(safe-area-inset-bottom))] max-md:pb-[calc(1rem+env(safe-area-inset-bottom))]'

type Saved = { name: string; size: number; sha256: string }

function counted(n: number, noun: string): string {
  return `${n} ${noun}${n === 1 ? '' : 's'}`
}

function today(): string {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

/** Text from a file, its format characters such as bidi overrides written as escapes, as the CLI shows it. */
function visible(text: string): string {
  return text.replace(/\p{Cf}/gu, (c) => `\\u${c.codePointAt(0)!.toString(16).padStart(4, '0')}`)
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
          stackControl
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
  const empty = plan !== null && plan.preferences + plan.notes === 0
  const count = (section: PortableSection) => {
    if (!counts) return ''
    if (section === 'preferences') return counted(counts.preferences, 'preference')
    return counts.notes > 0 ? `${counted(counts.notes, 'note')} in ${counted(counts.note_workspaces, 'workspace')}` : '0 notes'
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
              <span className="text-right text-ui-sm text-muted tabular-nums">{count(section)}</span>
            </InsetListItem>
          ))}
        </InsetList>
        {only.length === 0 && <p className="text-ui-sm text-muted">Choose at least one section.</p>}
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
        <DialogFooter className={stickyFooter}>
          <Button variant="secondary" onClick={onClose}>Cancel</Button>
          <Button disabled={busy || !plan || empty} className="max-w-full min-w-0" onClick={() => void download()}>
            <span className="truncate">{busy ? 'Downloading…' : empty ? 'Nothing to export yet' : `Download ${name}${plan ? ` (${formatBytes(plan.size)})` : ''}`}</span>
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

const outcomeWords = {
  preview: { add: 'New', skip: 'Already here', leave: 'Left out' },
  done: { add: 'Added', skip: 'Already here', leave: 'Left out' },
}
const order = { leave: 0, add: 1, skip: 2 }

function Outcome({ outcome, done }: { outcome: MemberImportItem['outcome']; done: boolean }) {
  const word = outcomeWords[done ? 'done' : 'preview'][outcome]
  if (outcome === 'leave') return <span className="inline-flex items-center gap-1 text-ui-sm font-medium whitespace-nowrap text-state-needs-you"><TriangleAlert className="size-3.5" />{word}</span>
  return <span className={outcome === 'add' ? 'text-ui-sm font-medium whitespace-nowrap text-state-done' : 'text-ui-sm whitespace-nowrap text-muted'}>{word}</span>
}

export function ImportDialog({ client, file, onClose, onImported }: { client: Api; file: File; onClose: () => void; onImported: () => void }) {
  const workspaces = useStore((s) => s.workspaces)
  const [content, setContent] = useState<string | null>(null)
  const [unmatched, setUnmatched] = useState<string[] | null>(null)
  const [mapping, setMapping] = useState<Record<string, string>>({})
  const [attempt, setAttempt] = useState(0)
  const [preview, setPreview] = useState<{ asked: Record<string, string>; result: MemberImportResult } | null>(null)
  const [done, setDone] = useState<MemberImportResult | null>(null)
  const [pinned, setPinned] = useState<Record<string, boolean>>({})
  const [error, setError] = useState<{ text: string; stale?: boolean } | null>(null)
  const [busy, setBusy] = useState(false)
  const [unfolded, setUnfolded] = useState<Record<string, boolean>>({})
  const reached = useMemo(() => Object.values(workspaces).sort((a, b) => a.name.localeCompare(b.name)), [workspaces])

  useEffect(() => {
    if (file.size > maxFileBytes) {
      setError({ text: `${file.name} is ${formatBytes(file.size)}, over the ${formatBytes(maxFileBytes)} limit of an export file (${maxFileBytes} bytes)` })
      return
    }
    let live = true
    readFileBase64(file).then((b64) => live && setContent(b64), (err: unknown) => live && setError({ text: errorSentence(err) }))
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
        // The first preview has no mapping, so a name with no workspace id there is the file's own and matched none, or several.
        setUnmatched((first) => first ?? [...new Set(result.items.filter((it) => it.workspace && !it.workspace_id).map((it) => it.workspace!))])
      },
      (err: unknown) => live && setError({ text: errorSentence(err) }),
    )
    return () => {
      live = false
    }
  }, [client, content, workspacesParam, done, attempt])

  const run = async () => {
    if (content === null || !preview) return
    setBusy(true)
    setError(null)
    try {
      setDone(await client.memberImport({ content_base64: content, workspaces: workspacesParam, plan: preview.result.plan }))
      setContent(null)
      onImported()
    } catch (err) {
      setError({ text: errorSentence(err), stale: err instanceof ApiError && err.code === codeConflict })
    } finally {
      setBusy(false)
    }
  }

  const pin = async (it: MemberImportItem) => {
    if (!it.workspace_id || !it.id) return
    setError(null)
    try {
      await client.memoryPin(it.workspace_id, it.id, 'member')
      setPinned((current) => ({ ...current, [it.item]: true }))
    } catch (err) {
      setError({ text: errorSentence(err) })
    }
  }

  const shown = done ?? preview?.result
  const fresh = preview?.asked === workspacesParam && !error?.stale
  const items = preview?.result.items ?? []
  const adds = items.filter((it) => it.outcome === 'add').length
  // With a name still to map, mapping it may add something.
  const nothing = !done && fresh && !error && preview !== null && adds === 0 && (unmatched ?? []).every((name) => mapping[name])
  const groups = shown
    ? [
        { title: 'Preferences', items: shown.items.filter((it) => it.item.startsWith('preference ')) },
        { title: 'Team-memory notes', items: shown.items.filter((it) => it.item.startsWith('note ')) },
      ].filter((g) => g.items.length > 0)
    : []
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="grid-cols-[minmax(0,1fr)] md:max-w-2xl" showCloseButton={!done && !nothing}>
        <DialogHeader>
          <DialogTitle>{done ? 'Imported' : 'Import'}</DialogTitle>
          <DialogDescription>
            {shown ? `From ${file.name}, exported ${shown.exported_at.slice(0, 10)}, format ${shown.version}. ` : `From ${file.name}. `}
            {done ? summary(done) : 'Nothing is saved until you select Import.'}
          </DialogDescription>
        </DialogHeader>
        {!shown && !error && <Skeleton className="h-24" />}
        {!done && unmatched && unmatched.length > 0 && (
          <div className="flex min-w-0 flex-col gap-2">
            <p className="text-ui font-medium text-text">Workspaces in the file</p>
            <InsetList aria-label="Workspaces in the file">
              {unmatched.map((name) => (
                <WorkspaceChoice key={name} name={name} reached={reached} value={mapping[name]} onChange={(to) => setMapping((current) => ({ ...current, [name]: to }))} />
              ))}
            </InsetList>
          </div>
        )}
        {groups.map((group) => {
          const sorted = [...group.items].sort((a, b) => order[a.outcome] - order[b.outcome])
          const already = sorted.filter((it) => it.outcome === 'skip')
          const folded = already.length > shownAlready && !unfolded[group.title]
          const tally = (['leave', 'add', 'skip'] as const)
            .map((outcome) => [group.items.filter((it) => it.outcome === outcome).length, outcomeWords[done ? 'done' : 'preview'][outcome]] as const)
            .filter(([n]) => n > 0)
            .map(([n, word]) => `${n} ${word.toLowerCase()}`)
            .join(', ')
          return (
            <div key={group.title} className="flex min-w-0 flex-col gap-2">
              <p className="flex flex-wrap justify-between gap-x-2 text-ui font-medium text-text">
                {group.title}
                <span className="text-ui-sm font-normal text-muted tabular-nums">{tally}</span>
              </p>
              <InsetList aria-label={group.title}>
                {(folded ? sorted.filter((it) => it.outcome !== 'skip') : sorted).map((it) => (
                  <ImportRow key={it.item} it={it} done={done !== null} pinned={pinned[it.item] === true} onPin={() => void pin(it)} />
                ))}
                {folded && (
                  <InsetListItem onOpen={() => setUnfolded((current) => ({ ...current, [group.title]: true }))}>
                    <span className="text-ui text-muted">Show {already.length} already here</span>
                  </InsetListItem>
                )}
              </InsetList>
            </div>
          )
        })}
        {shown && shown.items.some((it) => it.item.startsWith('note ') && it.outcome === 'add') && (
          <p className="text-ui-sm text-muted">Imported notes are yours, unpinned, and readable by everyone in their workspace.</p>
        )}
        {shown && shown.left_alone.length > 0 && <p className="text-ui-sm text-muted">Left alone, since this server does not read them: {shown.left_alone.map(visible).join(', ')}.</p>}
        {shown && shown.items.length === 0 && <p className="text-ui text-muted">The file holds no preferences or notes.</p>}
        {nothing && items.length > 0 && (
          <p className="text-ui text-text">{items.every((it) => it.outcome === 'skip') ? 'Nothing new: every item is already here.' : 'Nothing to import: every item is already here or left out.'}</p>
        )}
        {error && (
          <Callout
            tone="failed"
            role="alert"
            actions={error.stale ? <Button size="sm" variant="secondary" onClick={() => setAttempt((n) => n + 1)}>Preview again</Button> : undefined}
          >
            {error.text}
          </Callout>
        )}
        <DialogFooter className={stickyFooter}>
          {done || nothing ? (
            <Button variant={done ? 'primary' : 'secondary'} onClick={onClose}>Close</Button>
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

function ImportRow({ it, done, pinned, onPin }: { it: MemberImportItem; done: boolean; pinned: boolean; onPin: () => void }) {
  const note = it.item.startsWith('note ')
  return (
    <InsetListItem className="flex-wrap items-start">
      <div className="flex min-w-0 flex-[1_1_12rem] flex-col gap-1">
        <span className={it.text ? 'text-ui break-words text-text' : 'text-ui text-muted'}>{it.text ? visible(it.text) : `${it.item}, text not shown`}</span>
        {(it.workspace || it.pinned_for_me || it.scope === 'member' || (!note && it.text && !it.enabled)) && (
          <span className="flex flex-wrap gap-1">
            {it.workspace && <Badge>{note ? `${it.kind} in ${visible(it.workspace)}` : visible(it.workspace)}</Badge>}
            {note && it.scope === 'member' && <Badge>Member note</Badge>}
            {!note && it.text && !it.enabled && <Badge>Off</Badge>}
            {it.pinned_for_me && <Badge>{pinned ? 'Pinned for you' : 'Was pinned for you'}</Badge>}
          </span>
        )}
        {it.files && it.files.length > 0 && <span className="text-ui-sm break-all text-muted">Files: {it.files.map(visible).join(', ')}</span>}
        {it.reason && <span className="text-ui-sm break-words text-muted">{visible(it.reason)}</span>}
      </div>
      <div className="flex shrink-0 items-center gap-2">
        {done && it.outcome === 'add' && it.pinned_for_me && !pinned && <Button size="sm" variant="secondary" onClick={onPin}>Pin for me</Button>}
        <Outcome outcome={it.outcome} done={done} />
      </div>
    </InsetListItem>
  )
}

function summary(result: MemberImportResult): string {
  const added = (prefix: string) => result.items.filter((it) => it.outcome === 'add' && it.item.startsWith(prefix)).length
  return `Added ${counted(added('preference '), 'preference')} and ${counted(added('note '), 'note')}.`
}

function WorkspaceChoice({ name, reached, value, onChange }: {
  name: string
  reached: { id: string; name: string }[]
  value: string | undefined
  onChange: (to: string) => void
}) {
  const id = useId()
  const count = reached.filter((w) => w.name === name).length
  return (
    <InsetListItem className="flex-wrap">
      <label htmlFor={id} className="flex min-w-0 flex-[1_1_10rem] flex-col">
        <span className="text-ui break-words text-text">“{visible(name)}”</span>
        <span className="text-ui-sm text-muted">{count === 0 ? 'No workspace you reach has this name.' : `${count} workspaces you reach have this name. Choose one.`}</span>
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
