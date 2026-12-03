import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { TriangleAlert } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { Code, CodeBlock } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { ApiError, type Api, readFileBase64 } from '@/lib/api'
import { saveFile } from '@/lib/download'
import { errorSentence, formatBytes } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import type { MemberExportResult, MemberImportItem, MemberImportResult, PortableSection, Workspace } from '@/lib/types'
import { SettingRow, SettingsSection } from '@/routes/settings/layout'
import { useStore } from '@/store'

/** portable.MaxBytes: the server refuses a larger file whole. */
const maxFileBytes = 4 << 20
const leaveOut = 'leave'
const codeConflict = -32003
/** Rows of a group, and workspace names to choose for, shown before "Show more". */
const page = 20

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

/** A string from a file or the server as the CLI's visible() shows it: control characters as spaces, every code point a screen draws as nothing as an escape. Default_Ignorable_Code_Point with Cf is the CLI's Cf, variation selectors and Other_Default_Ignorable_Code_Point. */
export function visible(text: string): string {
  return text.replace(/\p{Cc}/gu, ' ').replace(/[\p{Cf}\p{Default_Ignorable_Code_Point}\p{Zl}\p{Zp}⠀]/gu, (c) => {
    const n = c.codePointAt(0)!
    return n > 0xffff ? `\\U${n.toString(16).padStart(8, '0')}` : `\\u${n.toString(16).padStart(4, '0')}`
  })
}

function decodeBase64(b64: string): Uint8Array<ArrayBuffer> {
  const native = Uint8Array as unknown as { fromBase64?: (s: string) => Uint8Array<ArrayBuffer> }
  if (native.fromBase64) return native.fromBase64(b64)
  const text = atob(b64)
  const bytes = new Uint8Array(text.length)
  for (let i = 0; i < text.length; i++) bytes[i] = text.charCodeAt(i)
  return bytes
}

/** Each item's own workspace name in the file, keyed as the server names the item ("preference 3"); the server's reply names the workspace after mapping. */
function fileWorkspaces(b64: string): Map<string, string> {
  const names = new Map<string, string>()
  let parsed: unknown
  try {
    parsed = JSON.parse(new TextDecoder().decode(decodeBase64(b64)))
  } catch {
    return names
  }
  for (const [key, noun] of [['preferences', 'preference'], ['notes', 'note']] as const) {
    const list = (parsed as Record<string, unknown> | null)?.[key]
    if (!Array.isArray(list)) continue
    list.forEach((entry: unknown, i) => {
      const name = (entry as { workspace?: unknown } | null)?.workspace
      if (typeof name === 'string' && name) names.set(`${noun} ${i + 1}`, name)
    })
  }
  return names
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
  const hash = useRef<HTMLElement>(null)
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
            <div role="status" className="flex min-w-0 flex-col gap-1 text-ui-sm text-muted">
              <p>Saved {saved.name} ({formatBytes(saved.size)}). Forgetting a preference here later does not change the file.</p>
              <p className="flex min-w-0 items-center gap-1">
                <span className="shrink-0">SHA-256</span>
                <Code ref={hash} className="min-w-0 truncate">{saved.sha256}</Code>
                <CopyButton text={saved.sha256} label="Copy the SHA-256" source={hash} />
              </p>
            </div>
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

type Counts = Partial<Pick<MemberExportResult, 'preferences' | 'notes' | 'note_workspaces'>>

export function ExportDialog({ client, onClose, onSaved }: { client: Api; onClose: () => void; onSaved: (saved: Saved) => void }) {
  const [only, setOnly] = useState<PortableSection[]>(['preferences', 'notes'])
  const [counts, setCounts] = useState<Counts>({})
  const [plan, setPlan] = useState<MemberExportResult | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const open = useRef(true)
  const name = `cloudfield-export-${today()}.json`

  useEffect(() => {
    open.current = true
    return () => {
      open.current = false
    }
  }, [])

  useEffect(() => {
    setPlan(null)
    setError(null)
    if (only.length === 0) return
    let live = true
    client.memberExport({ only, dry_run: true }).then(
      (result) => {
        if (!live) return
        setPlan(result)
        setCounts((current) => ({
          ...current,
          ...(only.includes('preferences') && { preferences: result.preferences }),
          ...(only.includes('notes') && { notes: result.notes, note_workspaces: result.note_workspaces }),
        }))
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
      const bytes = decodeBase64(result.content_base64 ?? '')
      const sum = await sha256(bytes)
      if (!open.current) return
      if (sum !== result.sha256) throw new Error(`the file arrived damaged: its SHA-256 is ${sum}, the server sent ${result.sha256}; nothing was saved`)
      saveFile(new Blob([bytes], { type: 'application/json' }), name)
      onSaved({ name, size: bytes.length, sha256: sum })
    } catch (err) {
      if (open.current) setError(errorSentence(err))
    } finally {
      if (open.current) setBusy(false)
    }
  }

  const secrets = plan?.left_out.filter((l) => l.reason.startsWith('secret detected at ')).length ?? 0
  const empty = plan !== null && plan.preferences + plan.notes === 0
  const count = (section: PortableSection) => {
    if (section === 'preferences') return counts.preferences === undefined ? '' : counted(counts.preferences, 'preference')
    if (counts.notes === undefined) return ''
    return counts.notes > 0 ? `${counted(counts.notes, 'note')} in ${counted(counts.note_workspaces ?? 0, 'workspace')}` : '0 notes'
  }
  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent className="grid-cols-[minmax(0,1fr)]">
        <DialogHeader>
          <DialogTitle>Export</DialogTitle>
          <DialogDescription>One readable JSON file. Keep it somewhere you trust.</DialogDescription>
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
            {!empty && <p className="break-all">{name} · {formatBytes(plan.size)}</p>}
          </div>
        )}
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        <DialogFooter className={stickyFooter}>
          <Button variant="secondary" onClick={onClose}>Cancel</Button>
          <Button disabled={busy || !plan || empty} onClick={() => void download()}>{busy ? 'Downloading…' : empty ? 'Nothing to export yet' : 'Download'}</Button>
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

type Choice = 'chosen' | 'waiting' | undefined

function Outcome({ outcome, done, choice }: { outcome: MemberImportItem['outcome']; done: boolean; choice: Choice }) {
  const word = choice === 'waiting' ? 'Needs a workspace' : outcomeWords[done ? 'done' : 'preview'][outcome]
  if (outcome === 'leave' && choice !== 'chosen') return <span className="inline-flex items-center gap-1 text-ui-sm font-medium whitespace-nowrap text-state-needs-you"><TriangleAlert className="size-3.5" />{word}</span>
  return <span className={outcome === 'add' ? 'text-ui-sm font-medium whitespace-nowrap text-state-done' : 'text-ui-sm whitespace-nowrap text-muted'}>{word}</span>
}

type Option = { id: string; label: string; description?: string }

/** The reached workspaces as choices; one that shares its name is told apart the way Manage workspaces shows it. */
function useWorkspaceOptions(): { options: Option[]; named: Map<string, number> } {
  const workspaces = useStore((s) => s.workspaces)
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const selfID = useStore((s) => s.info?.member.id)
  return useMemo(() => {
    const reached: Workspace[] = Object.values(workspaces).sort((a, b) => a.name.localeCompare(b.name))
    const named = new Map<string, number>()
    for (const w of reached) named.set(w.name, (named.get(w.name) ?? 0) + 1)
    const options = reached.map((w): Option => {
      if (named.get(w.name) === 1) return { id: w.id, label: visible(w.name) }
      const owner = w.owner_member_id && (w.owner_member_id === selfID ? 'you' : memberName({ members, mergedInto }, w.owner_member_id))
      return {
        id: w.id,
        label: [visible(w.name), visible(w.base_branch), owner && `Owner: ${visible(owner)}`].filter(Boolean).join(' · '),
        description: [w.origin && visible(w.origin), w.id].filter(Boolean).join(' · '),
      }
    })
    return { options, named }
  }, [workspaces, members, mergedInto, selfID])
}

export function ImportDialog({ client, file, onClose, onImported }: { client: Api; file: File; onClose: () => void; onImported: () => void }) {
  const { options, named } = useWorkspaceOptions()
  const [content, setContent] = useState<string | null>(null)
  const [origins, setOrigins] = useState<ReadonlyMap<string, string>>(new Map())
  const [unmatched, setUnmatched] = useState<string[] | null>(null)
  const [mapping, setMapping] = useState<ReadonlyMap<string, string>>(new Map())
  const [attempt, setAttempt] = useState(0)
  const [preview, setPreview] = useState<{ asked: Record<string, string>; attempt: number; result: MemberImportResult } | null>(null)
  const [done, setDone] = useState<MemberImportResult | null>(null)
  const [pinned, setPinned] = useState<ReadonlyMap<string, 'pending' | 'done'>>(new Map())
  const [error, setError] = useState<{ text: string; stale?: boolean; again?: boolean } | null>(null)
  const [busy, setBusy] = useState(false)
  const [rows, setRows] = useState<Record<string, number>>({})
  const [names, setNames] = useState(page)
  const fileName = visible(file.name)

  useEffect(() => {
    if (file.size > maxFileBytes) {
      setError({ text: `${fileName} is ${formatBytes(file.size)}, over the ${formatBytes(maxFileBytes)} limit of an export file (${maxFileBytes} bytes)` })
      return
    }
    let live = true
    readFileBase64(file).then((b64) => {
      if (!live) return
      setOrigins(fileWorkspaces(b64))
      setContent(b64)
    }, (err: unknown) => live && setError({ text: errorSentence(err) }))
    return () => {
      live = false
    }
  }, [file, fileName])

  const workspacesParam = useMemo(() => Object.fromEntries([...mapping].filter(([, to]) => to !== leaveOut)), [mapping])
  useEffect(() => {
    if (content === null || done) return
    let live = true
    setError(null)
    client.memberImport({ content_base64: content, workspaces: workspacesParam, dry_run: true }).then(
      (result) => {
        if (!live) return
        setPreview({ asked: workspacesParam, attempt, result })
        // An item the scanner flagged comes back without its workspace, which then stays unshown.
        const missed = result.items.filter((it) => it.workspace && !it.workspace_id && origins.has(it.item)).map((it) => origins.get(it.item)!)
        setUnmatched((current) => [...new Set([...(current ?? []), ...missed])])
      },
      // A busy server or a lost connection may answer a second try; a refused file will not.
      (err: unknown) => live && setError({ text: errorSentence(err), again: !(err instanceof ApiError) || err.status >= 500 }),
    )
    return () => {
      live = false
    }
  }, [client, content, origins, workspacesParam, done, attempt])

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
    setPinned((current) => new Map(current).set(it.item, 'pending'))
    try {
      await client.memoryPin(it.workspace_id, it.id, 'member')
      setPinned((current) => new Map(current).set(it.item, 'done'))
    } catch (err) {
      setPinned((current) => {
        const next = new Map(current)
        next.delete(it.item)
        return next
      })
      setError({ text: errorSentence(err) })
    }
  }

  const shown = done ?? preview?.result
  const fresh = preview !== null && preview.asked === workspacesParam && preview.attempt === attempt && !error?.stale
  const items = useMemo(() => preview?.result.items ?? [], [preview])
  const adds = items.filter((it) => it.outcome === 'add').length
  const unchosen = (unmatched ?? []).filter((name) => !mapping.has(name))
  const choice = (it: MemberImportItem): Choice => {
    const origin = origins.get(it.item)
    // An item the scanner flagged comes back without its workspace; its name from the file stays unshown.
    if (origin === undefined || !it.workspace) return undefined
    if (mapping.get(origin) === leaveOut) return 'chosen'
    return !done && it.outcome === 'leave' && !it.workspace_id && unchosen.includes(origin) ? 'waiting' : undefined
  }
  // Leaving a name out sends no mapping for it, so the server matches it by name; once it matches, its items would be written.
  const overruled = fresh ? [...new Set(items.filter((it) => it.outcome === 'add' && choice(it) === 'chosen').map((it) => origins.get(it.item)!))] : []
  const refused = error !== null && !preview && !done
  const nothing = !done && fresh && !error && adds === 0 && unchosen.length === 0
  const groups = useMemo(() => {
    if (!shown) return []
    return [
      { title: 'Preferences', prefix: 'preference ' },
      { title: 'Team-memory notes', prefix: 'note ' },
    ].map(({ title, prefix }) => {
      const list = shown.items.filter((it) => it.item.startsWith(prefix)).sort((a, b) => order[a.outcome] - order[b.outcome])
      return { title, list }
    }).filter((g) => g.list.length > 0)
  }, [shown])
  return (
    <Dialog open onOpenChange={(next) => !next && !busy && onClose()}>
      <DialogContent className="grid-cols-[minmax(0,1fr)] md:max-w-2xl" showCloseButton={!done && !nothing && !refused && !busy}>
        <DialogHeader>
          <DialogTitle>{done ? 'Imported' : 'Import'}</DialogTitle>
          <DialogDescription>
            {shown ? `From ${fileName}, exported ${visible(shown.exported_at.slice(0, 10))}, format ${shown.version}.` : `From ${fileName}.`}
            {done ? ` ${summary(done)}` : refused ? '' : ' Nothing is saved until you select Import.'}
          </DialogDescription>
        </DialogHeader>
        {!shown && !error && <Skeleton className="h-24" />}
        {!done && unmatched && unmatched.length > 0 && (
          <div className="flex min-w-0 flex-col gap-2">
            <p className="text-ui font-medium text-text">Workspaces in the file</p>
            <InsetList aria-label="Workspaces in the file">
              {unmatched.slice(0, names).map((name) => (
                <WorkspaceChoice
                  key={name}
                  name={name}
                  count={named.get(name) ?? 0}
                  options={options}
                  value={mapping.get(name)}
                  disabled={busy}
                  onChange={(to) => setMapping((current) => new Map(current).set(name, to))}
                />
              ))}
              {unmatched.length > names && (
                <InsetListItem onOpen={() => setNames((n) => n + page)}>
                  <span className="text-ui text-muted">Show {Math.min(page, unmatched.length - names)} more of {unmatched.length - names} names not shown; their items stay left out until you choose</span>
                </InsetListItem>
              )}
            </InsetList>
          </div>
        )}
        {groups.map(({ title, list }) => {
          const limit = rows[title] ?? page
          const rest = list.length - limit
          const tally = { waiting: 0, leave: 0, add: 0, skip: 0 }
          for (const it of list) tally[choice(it) === 'waiting' ? 'waiting' : it.outcome]++
          const words = { ...outcomeWords[done ? 'done' : 'preview'], waiting: tally.waiting === 1 ? 'Needs a workspace' : 'Need a workspace' }
          return (
            <div key={title} className="flex min-w-0 flex-col gap-2">
              <p className="flex flex-wrap justify-between gap-x-2 text-ui font-medium text-text">
                {title}
                <span className="text-ui-sm font-normal text-muted tabular-nums">
                  {(['waiting', 'leave', 'add', 'skip'] as const).filter((o) => tally[o] > 0).map((o) => `${tally[o]} ${words[o].toLowerCase()}`).join(', ')}
                </span>
              </p>
              <InsetList aria-label={title}>
                {list.slice(0, limit).map((it) => (
                  <ImportRow
                    key={it.item}
                    it={it}
                    done={done !== null}
                    choice={choice(it)}
                    origin={origins.get(it.item)}
                    pinned={pinned.get(it.item)}
                    onPin={() => void pin(it)}
                  />
                ))}
                {rest > 0 && (
                  <InsetListItem onOpen={() => setRows((current) => ({ ...current, [title]: limit + page }))}>
                    <span className="text-ui text-muted">Show {Math.min(page, rest)} more of {rest} not shown</span>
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
            actions={error.stale || error.again ? <Button size="sm" variant="secondary" onClick={() => setAttempt((n) => n + 1)}>Preview again</Button> : undefined}
          >
            {error.text}
          </Callout>
        )}
        {!done && overruled.length > 0 && (
          <Callout tone="failed" role="alert">
            {overruled.map((name) => `"${visible(name)}"`).join(', ')} now {overruled.length === 1 ? 'matches a workspace' : 'match workspaces'} you reach, so this preview adds {overruled.length === 1 ? 'its' : 'their'} items although you chose to leave them out. This dialog leaves out only a name that matches no workspace: choose a workspace for {overruled.length === 1 ? 'it' : 'each'}, or Cancel.
          </Callout>
        )}
        {!done && !refused && unchosen.length > 0 && (
          <p className="text-ui-sm text-muted">
            {unchosen.length === 1 ? `Choose a workspace for "${visible(unchosen[0]!)}" to import its items.` : `Choose a workspace for ${unchosen.length} names under Workspaces in the file to import their items.`}
          </p>
        )}
        <DialogFooter className={stickyFooter}>
          {done || nothing || refused ? (
            <Button variant={done ? 'primary' : 'secondary'} onClick={onClose}>Close</Button>
          ) : (
            <>
              <Button variant="secondary" disabled={busy} onClick={onClose}>Cancel</Button>
              <Button disabled={busy || adds === 0 || content === null || !fresh || overruled.length > 0} onClick={() => void run()}>{busy ? 'Importing…' : adds === 0 ? 'Import' : `Import ${counted(adds, 'item')}`}</Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function ImportRow({ it, done, choice, origin, pinned, onPin }: {
  it: MemberImportItem
  done: boolean
  choice: Choice
  origin: string | undefined
  pinned: 'pending' | 'done' | undefined
  onPin: () => void
}) {
  const note = it.item.startsWith('note ')
  const reason = it.outcome === 'skip'
    ? ''
    : choice === 'waiting'
      ? 'Choose it under Workspaces in the file.'
      : choice === 'chosen' && it.outcome === 'leave' ? `You chose to leave out "${visible(origin ?? '')}".` : it.reason && visible(it.reason)
  return (
    <InsetListItem className="flex-wrap items-start">
      <div className="flex min-w-0 flex-[1_1_12rem] flex-col gap-1">
        <span className={it.text ? 'text-ui break-words text-text' : 'text-ui text-muted'}>{it.text ? visible(it.text) : `${it.item}, text not shown`}</span>
        {(it.workspace || it.pinned_for_me || it.scope === 'member' || (!note && it.text && !it.enabled)) && (
          <span className="flex flex-wrap gap-1">
            {it.workspace && <Badge>{note ? `${visible(it.kind ?? '')} in ${visible(it.workspace)}` : visible(it.workspace)}</Badge>}
            {note && it.scope === 'member' && <Badge>Member note</Badge>}
            {!note && it.text && !it.enabled && <Badge>Off</Badge>}
            {it.pinned_for_me && <Badge>{pinned === 'done' ? 'Pinned for you' : 'Was pinned for you'}</Badge>}
          </span>
        )}
        {it.files && it.files.length > 0 && <span className="text-ui-sm break-all text-muted">Files: {it.files.map(visible).join(', ')}</span>}
        {reason && <span className="text-ui-sm break-words text-muted">{reason}</span>}
      </div>
      <div className="flex shrink-0 items-center gap-2">
        {done && it.outcome === 'add' && it.pinned_for_me && pinned !== 'done' && <Button size="sm" variant="secondary" disabled={pinned === 'pending'} onClick={onPin}>Pin for me</Button>}
        <Outcome outcome={it.outcome} done={done} choice={choice} />
      </div>
    </InsetListItem>
  )
}

function summary(result: MemberImportResult): string {
  const added = (prefix: string) => result.items.filter((it) => it.outcome === 'add' && it.item.startsWith(prefix)).length
  return `Added ${counted(added('preference '), 'preference')} and ${counted(added('note '), 'note')}.`
}

function WorkspaceChoice({ name, count, options, value, disabled, onChange }: {
  name: string
  count: number
  options: Option[]
  value: string | undefined
  disabled: boolean
  onChange: (to: string) => void
}) {
  const id = useId()
  return (
    <InsetListItem className="flex-wrap">
      <label htmlFor={id} className="flex min-w-0 flex-[1_1_10rem] flex-col">
        <span className="text-ui break-words text-text">"{visible(name)}"</span>
        <span className="text-ui-sm text-muted">{count === 0 ? 'No workspace you reach has this name.' : count === 1 ? 'A workspace you reach has this name.' : `${count} workspaces you reach have this name. Choose one.`}</span>
      </label>
      <Select value={value ?? ''} onValueChange={onChange} disabled={disabled}>
        <SelectTrigger id={id} className="w-64 max-w-full">
          <SelectValue placeholder="Choose a workspace" />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={leaveOut}>Leave its items out</SelectItem>
          {options.map((o) => <SelectItem key={o.id} value={o.id} description={o.description}>{o.label}</SelectItem>)}
        </SelectContent>
      </Select>
    </InsetListItem>
  )
}
