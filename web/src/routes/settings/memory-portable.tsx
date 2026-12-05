import { type ReactNode, useEffect, useId, useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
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
import type { MemberExportParams, MemberExportResult, MemberImportItem, MemberImportResult, MemberSignInsExportResult, PortableSection, Workspace } from '@/lib/types'
import { SettingRow, SettingsSection } from '@/routes/settings/layout'
import { useLeaveWarning } from '@/lib/use-leave-warning'
import { insecurePage, insecureWords, LastSignIns, outcomeUnknown, type Passphrase, PassphraseFields, passphraseProblem, passphraseText, SignInsImportDialog, SignInsPreview, useGatewayBinding } from '@/routes/settings/memory-signins'
import { useStore } from '@/store'
import { useCapability, useCommandName } from '@/store/hooks'

/** portable.MaxBytes: the server refuses a larger file whole. */
const maxFileBytes = 4 << 20
const leaveOut = 'leave'
const codeConflict = -32003
const codeInvalidParams = -32602
/** Rows of a group, and workspace names to choose for, shown before "Show more". */
const page = 20

// The footer stays at the dialog's bottom edge over a long list; the
// negative offset and margins reach over the dialog's own bottom padding.
export const stickyFooter = 'sticky -bottom-4 z-10 -mx-4 -mb-4 border-t border-seam bg-raised px-4 pt-3 pb-4 max-md:-bottom-[calc(1rem+env(safe-area-inset-bottom))] max-md:-mb-[calc(1rem+env(safe-area-inset-bottom))] max-md:pb-[calc(1rem+env(safe-area-inset-bottom))]'

type SavedFile = { name: string; size: number; sha256: string }
/** signIns.requested: its download was asked for; a sign-ins file made and never saved is still in the audit history. */
type Saved = { readable?: SavedFile; signIns?: SavedFile & { slackError?: string; panelError?: string; requested: boolean } }

/** A file's SHA-256 as code, with a button that copies it. */
export function Sha256Row({ sum, label }: { sum: string; label: string }) {
  const source = useRef<HTMLElement>(null)
  return (
    <p className="flex min-w-0 items-center gap-1">
      <span className="shrink-0">SHA-256</span>
      <Code ref={source} className="min-w-0 truncate">{sum}</Code>
      <CopyButton text={sum} label={label} source={source} />
    </p>
  )
}

export function counted(n: number, noun: string): string {
  return `${n} ${noun}${n === 1 ? '' : 's'}`
}

function today(): string {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

/** The CLI's escapeInvisible (cmd/aether/import.go): ASCII space and Go's graphic code points other than Zs, Cf, Default_Ignorable_Code_Point, Zl, Zp and U+2800 print as themselves; every other code point, private-use and unassigned included, as an escape. */
export function escapeInvisible(text: string): string {
  return text.replace(/[^ \p{L}\p{M}\p{N}\p{P}\p{S}]|[\p{Default_Ignorable_Code_Point}⠀]/gu, (c) => {
    const n = c.codePointAt(0)!
    return n > 0xffff ? `\\U${n.toString(16).padStart(8, '0')}` : `\\u${n.toString(16).padStart(4, '0')}`
  })
}

/** The CLI's visible: one-to-one, since the doubled backslash makes every escape unambiguous. */
export function visible(text: string): string {
  return escapeInvisible(text.replaceAll('\\', '\\\\'))
}

/** The CLI's quoted: one value from the file as one field. */
export function quoted(text: string): string {
  return `"${visible(text).replaceAll('"', '\\"')}"`
}

/** A value from the file, quoted, in its own element; the override keeps right-to-left letters in stored order and inside it. */
function Value({ text }: { text: string }) {
  return <bdo dir="ltr" className="whitespace-pre-wrap break-words">{quoted(text)}</bdo>
}

const memoryKinds = new Set(['decision', 'convention', 'gotcha', 'preference'])

function decodeBase64(b64: string): Uint8Array<ArrayBuffer> {
  const native = Uint8Array as unknown as { fromBase64?: (s: string) => Uint8Array<ArrayBuffer> }
  if (native.fromBase64) return native.fromBase64(b64)
  const text = atob(b64)
  const bytes = new Uint8Array(text.length)
  for (let i = 0; i < text.length; i++) bytes[i] = text.charCodeAt(i)
  return bytes
}

async function sha256(bytes: Uint8Array<ArrayBuffer>): Promise<string> {
  if (!crypto.subtle) throw new Error('this page is not a secure context, so the browser cannot check the file’s SHA-256; open the dashboard over https or on localhost. Nothing was saved')
  return Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)), (b) => b.toString(16).padStart(2, '0')).join('')
}

/** Settings › Memory › Export and import: the member's portable file. The file stays in this component's state only. */
export function PortableSection({ client, onImported }: { client: Api; onImported: () => void }) {
  const capability = useCapability()
  const signInsOut = capability.hasMethod('member.signins.export')
  const signInsIn = capability.hasMethod('member.signins.import')
  const [exporting, setExporting] = useState(false)
  const [saved, setSaved] = useState<Saved | null>(null)
  const [file, setFile] = useState<File | null>(null)
  const [audited, setAudited] = useState(0)
  const picker = useRef<HTMLInputElement>(null)
  const sealed = file !== null && signInsIn && file.name.toLowerCase().endsWith('.age')
  return (
    <>
      <SettingsSection title="Export and import" id="export-import">
        <SettingRow
          label="One file with your preferences, the team-memory notes you typed and your environment recipe"
          help={signInsOut
            ? 'Not a full copy of your data: no sessions, transcripts or other files. Your sign-ins go in a second, encrypted file only when you tick them.'
            : 'Not a full copy of your data: no sessions, transcripts, other files or sign-ins.'}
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
              {saved.readable && (
                <>
                  <p>Saved {saved.readable.name} ({formatBytes(saved.readable.size)}). Forgetting a preference here later does not change the file.</p>
                  <Sha256Row sum={saved.readable.sha256} label="Copy the SHA-256" />
                </>
              )}
              {saved.signIns && (
                <>
                  <p>
                    {saved.signIns.requested
                      ? <>Download started for {saved.signIns.name} ({formatBytes(saved.signIns.size)}), encrypted; <Code>age -d</Code> opens it too. Check your downloads for it.</>
                      : `${saved.signIns.name} was made but not saved: the dialog closed first. Its export is in your audit history; export again for a new one.`}
                  </p>
                  <Sha256Row sum={saved.signIns.sha256} label="Copy the sign-ins file's SHA-256" />
                </>
              )}
            </div>
          )}
          {saved?.signIns?.slackError && <Callout tone="failed" role="alert">Slack notice failed: {saved.signIns.slackError}</Callout>}
          {saved?.signIns?.panelError && <Callout tone="failed" role="alert">Assistant panel notice failed: {saved.signIns.panelError}</Callout>}
          {(signInsOut || signInsIn) && <LastSignIns client={client} refresh={audited} />}
        </SettingRow>
      </SettingsSection>
      <input
        ref={picker}
        type="file"
        accept={signInsIn ? '.json,application/json,.age' : '.json,application/json'}
        aria-label="Export file to import"
        hidden
        onChange={(event) => {
          setFile(event.target.files?.[0] ?? null)
          event.target.value = ''
        }}
      />
      {exporting && (
        <ExportDialog
          client={client}
          signIns={signInsOut}
          onClose={() => {
            setExporting(false)
            setAudited((n) => n + 1)
          }}
          onSaved={(next) => {
            setSaved(next)
            setExporting(false)
            setAudited((n) => n + 1)
          }}
        />
      )}
      {file && !sealed && <ImportDialog key={`${file.name}:${file.lastModified}`} client={client} file={file} onClose={() => setFile(null)} onImported={onImported} />}
      {sealed && (
        <SignInsImportDialog
          key={`${file.name}:${file.lastModified}`}
          client={client}
          file={file}
          onClose={() => {
            setFile(null)
            setAudited((n) => n + 1)
          }}
          onImported={() => setAudited((n) => n + 1)}
        />
      )}
    </>
  )
}

/** recipeLabel in internal/sshd/recipe.go: the recipe's name in left_out. */
const recipePath = '~/.aether/environment.sh'

const sectionRows: { section: PortableSection; label: string; help: string }[] = [
  { section: 'preferences', label: 'Preferences', help: 'On and off, each with its workspace.' },
  { section: 'notes', label: 'Your team-memory notes', help: 'Notes you typed, in workspaces you reach.' },
  { section: 'recipe', label: 'Environment recipe', help: `${recipePath}, the setup script you keep in your home and run yourself.` },
]

/** What the dialog shows of an export, to compare the downloaded file with the dry run shown. */
function holds(r: MemberExportResult): string {
  return JSON.stringify([r.size, r.sections, r.preferences, r.notes, r.note_workspaces, r.recipe?.size ?? null, r.left_out])
}

/** A server older than the recipe section refuses `only` naming it with portable.Select's message. */
function refusesRecipe(err: unknown): boolean {
  return err instanceof ApiError && err.code === codeInvalidParams && err.message.includes('unknown section "recipe"')
}

export function ExportDialog({ client, signIns: signInsServed, onClose, onSaved }: { client: Api; signIns: boolean; onClose: () => void; onSaved: (saved: Saved) => void }) {
  const [only, setOnly] = useState<PortableSection[]>(sectionRows.map((r) => r.section))
  const cli = useCommandName()
  const [answer, setAnswer] = useState<{ asked: MemberExportParams; result?: MemberExportResult; error?: unknown } | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [signIns, setSignIns] = useState(false)
  const [listed, setListed] = useState(0)
  const [signInsAnswer, setSignInsAnswer] = useState<{ listed: number; result?: MemberSignInsExportResult; error?: unknown } | null>(null)
  const [passphrase, setPassphrase] = useState<Passphrase>({ typed: '', again: '' })
  // The readable file, once downloaded; Download then makes only the sign-ins file.
  const [readable, setReadable] = useState<SavedFile | null>(null)
  // The sign-ins file the server made, kept until the dialog closes so its own button can save it again.
  // The server is making the sign-ins file, which it audits and announces; closing now would drop it.
  const [sealing, setSealing] = useState(false)
  const [sealed, setSealed] = useState<{ bytes: Uint8Array<ArrayBuffer>; file: SavedFile & { slackError?: string; panelError?: string }; requested: boolean } | null>(null)
  const open = useRef(true)
  const bound = useGatewayBinding(client)
  // Leaving drops the dialog, and with it a sign-ins file being made or not yet saved.
  useLeaveWarning(sealing || sealed !== null)
  const name = `cloudfield-export-${today()}.json`
  const signInsName = `cloudfield-logins-${today()}.age`

  useEffect(() => {
    open.current = true
    return () => {
      open.current = false
    }
  }, [])

  const asked = useMemo((): MemberExportParams => ({ only, ...(only.includes('recipe') && { recipe: true }) }), [only])
  useEffect(() => {
    setError(null)
    if (asked.only.length === 0) return
    let live = true
    client.memberExport({ ...asked, dry_run: true }).then(
      (result) => live && setAnswer({ asked, result }),
      (err: unknown) => live && setAnswer({ asked, error: err }),
    )
    return () => {
      live = false
    }
  }, [client, asked])

  useEffect(() => {
    if (!signIns) return
    let live = true
    client.memberSignInsExport({ dry_run: true }).then(
      (result) => live && setSignInsAnswer({ listed, result }),
      (err: unknown) => live && setSignInsAnswer({ listed, error: err }),
    )
    return () => {
      live = false
    }
  }, [client, signIns, listed])

  // Only the dry run of the request the boxes make now is shown, and Download sends that request.
  const current = answer?.asked === asked ? answer : null
  const plan = current?.result ?? null
  // The sign-ins export is bound to the inventory of the list shown.
  const signInsCurrent = signIns && signInsAnswer?.listed === listed ? signInsAnswer : null
  const signInsPlan = signInsCurrent?.result ?? null
  const hasSignIns = signIns && (signInsPlan?.sign_ins.length ?? 0) > 0
  const signInsBlocked = !signIns || sealed ? null
    : !signInsPlan ? ''
      : signInsPlan.sign_ins.length === 0 ? 'You have no sign-in to export; untick Sign-ins to export the rest.'
        : insecurePage() ? insecureWords
          : bound.error ?? (bound.ready ? passphraseProblem(passphrase) : '')
  const empty = plan !== null && plan.preferences + plan.notes === 0 && !plan.recipe
  // With no section ticked, or nothing in them, there is no readable file to download.
  const wantReadable = only.length > 0 && !empty
  const download = async () => {
    if (signInsBlocked !== null || (wantReadable && !readable && !current)) return
    setBusy(true)
    setError(null)
    try {
      let saved = readable
      if (!saved && current && wantReadable) {
        const result = await client.memberExport(current.asked)
        if (!open.current) return
        if (current.result && holds(result) !== holds(current.result)) {
          setAnswer({ asked: current.asked, result: { ...result, content_base64: undefined, sha256: undefined } })
          const none = result.preferences + result.notes === 0 && !result.recipe
          throw new Error(`the export changed since it was shown, so nothing was saved; ${none ? 'it now holds nothing to export' : 'check what it holds now and download again'}`)
        }
        const bytes = decodeBase64(result.content_base64 ?? '')
        const sum = await sha256(bytes)
        if (!open.current) return
        if (sum !== result.sha256) throw new Error(`the file arrived damaged: its SHA-256 is ${sum}, the server sent ${result.sha256}; nothing was saved`)
        saveFile(new Blob([bytes], { type: 'application/json' }), name)
        saved = { name, size: bytes.length, sha256: sum }
      }
      if (!signIns || !signInsPlan) {
        if (saved) onSaved({ readable: saved })
        return
      }
      if (saved) setReadable(saved)
      const started = saved ? `the download of ${saved.name} started; ` : ''
      setSealing(true)
      let result: MemberSignInsExportResult
      try {
        result = await client.memberSignInsExport({ passphrase: passphraseText(passphrase), inventory: signInsPlan.inventory, ...bound.params })
      } catch (err) {
        if (err instanceof ApiError && err.code === codeConflict) setListed((n) => n + 1)
        throw new Error(outcomeUnknown(err)
          ? `${errorSentence(err)}; ${started}no answer arrived, so the server may have made the sign-ins file: the Last sign-ins export line on Settings → Memory shows the time and caller of your latest one, which this attempt may or may not be`
          : `${errorSentence(err)}; ${started}no sign-ins file was returned`)
      }
      const bytes = decodeBase64(result.content_base64 ?? '')
      const sum = await sha256(bytes)
      if (sum !== result.sha256) throw new Error(`${started}the sign-ins file arrived damaged: its SHA-256 is ${sum}, the server sent ${result.sha256}; it was not saved, and its export is in your audit history`)
      setSealed({ bytes, file: { name: signInsName, size: bytes.length, sha256: sum, ...(result.slack_error && { slackError: result.slack_error }), ...(result.panel_error && { panelError: result.panel_error }) }, requested: false })
    } catch (err) {
      if (open.current) setError(errorSentence(err))
    } finally {
      if (open.current) {
        setBusy(false)
        setSealing(false)
      }
    }
  }
  // Its own button, so the browser takes it as a download the person asked for, not a second one from one click.
  const saveSealed = () => {
    if (!sealed) return
    saveFile(new Blob([sealed.bytes], { type: 'application/octet-stream' }), sealed.file.name)
    setSealed({ ...sealed, requested: true })
  }
  // While the server makes the sign-ins file, and while the made one waits for Save, only Done leaves.
  const close = () => {
    if (!sealing && !sealed) onClose()
  }
  const done = () => {
    if (sealed) onSaved({ ...(readable && { readable }), signIns: { ...sealed.file, requested: sealed.requested } })
  }

  const secrets = plan?.left_out.filter((l) => l.reason.startsWith('secret detected at ')).length ?? 0
  const recipeLeftOut = plan?.left_out.find((l) => l.item === recipePath)
  const count = (section: PortableSection) => {
    if (!plan || !only.includes(section)) return ''
    if (section === 'preferences') return counted(plan.preferences, 'preference')
    if (section === 'recipe') return plan.recipe ? `1 script, ${formatBytes(plan.recipe.size)}` : recipeLeftOut ? 'Left out' : 'None'
    return plan.notes > 0 ? `${counted(plan.notes, 'note')} in ${counted(plan.note_workspaces, 'workspace')}` : '0 notes'
  }
  const help = (section: PortableSection, text: string): ReactNode => {
    if (section !== 'recipe' || !plan || !only.includes(section) || plan.recipe) return text
    if (recipeLeftOut) return `Left out: ${escapeInvisible(recipeLeftOut.reason)}`
    return <>No {recipePath} yet; <Code>{cli} env draft</Code> writes one.</>
  }
  const shownError = error ?? (current?.error === undefined ? null : errorSentence(current.error))
  return (
    <Dialog open onOpenChange={(next) => !next && close()}>
      <DialogContent className="grid-cols-[minmax(0,1fr)]" showCloseButton={!sealing && !sealed}>
        <DialogHeader>
          <DialogTitle>Export</DialogTitle>
          <DialogDescription>One readable JSON file. Keep it somewhere you trust.</DialogDescription>
        </DialogHeader>
        <InsetList aria-label="Sections">
          {sectionRows.map(({ section, label, help: text }) => (
            <InsetListItem key={section}>
              <Checkbox
                id={`export-${section}`}
                checked={only.includes(section)}
                disabled={busy || readable !== null || sealed !== null}
                onCheckedChange={(checked) => setOnly((current) => sectionRows.map((r) => r.section).filter((s) => (s === section ? checked === true : current.includes(s))))}
              />
              <label htmlFor={`export-${section}`} className="flex min-w-0 flex-1 flex-col">
                <span className="text-ui font-medium text-text">{label}</span>
                <span className="text-ui-sm break-words text-muted">{help(section, text)}</span>
              </label>
              <span className="text-right text-ui-sm text-muted tabular-nums">{count(section)}</span>
            </InsetListItem>
          ))}
        </InsetList>
        {only.length === 0 && !signIns && <p className="text-ui-sm text-muted">Choose at least one section.</p>}
        {!plan && !shownError && only.length > 0 && <Skeleton className="h-10" />}
        {plan && plan.left_out.length > 0 && (
          <div className="flex min-w-0 flex-col gap-1">
            <p className="text-ui font-medium text-text">Left out · {plan.left_out.length}</p>
            <CodeBlock>{plan.left_out.map((l) => `${escapeInvisible(l.item)}: ${escapeInvisible(l.reason)}`).join('\n')}</CodeBlock>
          </div>
        )}
        {plan && (
          <div className="flex flex-col gap-1 text-ui-sm text-muted">
            <p>Never in the JSON file: {plan.never_included.join(', ')}.</p>
            <p>Secret scan: {`${plan.scan.scanner} ${plan.scan.version}`.trim()}, {counted(secrets, 'item')} left out. It finds what its rules find, not every secret.</p>
            {!empty && <p className="break-all">{name} · {formatBytes(plan.size)}</p>}
          </div>
        )}
        {signInsServed && (
          <InsetList aria-label="Sign-ins">
            <InsetListItem>
              <Checkbox id="export-signins" checked={signIns} disabled={busy || sealed !== null} onCheckedChange={(checked) => {
                setSignIns(checked === true)
                setPassphrase({ typed: '', again: '' })
              }} />
              <label htmlFor="export-signins" className="flex min-w-0 flex-1 flex-col">
                <span className="text-ui font-medium text-text">Sign-ins</span>
                <span className="text-ui-sm break-words text-muted">Your agent logins, GitHub token and Linear key, in a second file, {signInsName}, encrypted with a passphrase.</span>
              </label>
              <span className="text-right text-ui-sm text-muted tabular-nums">{signInsPlan ? counted(signInsPlan.sign_ins.length, 'sign-in') : ''}</span>
            </InsetListItem>
          </InsetList>
        )}
        {signIns && !signInsCurrent && <Skeleton className="h-10" />}
        {signInsPlan && <SignInsPreview plan={signInsPlan} />}
        {hasSignIns && (insecurePage()
          ? <Callout tone="failed" role="alert">{insecureWords}</Callout>
          : bound.error ? <Callout tone="failed" role="alert">{bound.error}</Callout>
          : <PassphraseFields value={passphrase} disabled={busy || sealed !== null} onChange={setPassphrase} />)}
        {signInsCurrent?.error !== undefined && (
          <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={() => setListed((n) => n + 1)}>List again</Button>}>
            {errorSentence(signInsCurrent.error)}
          </Callout>
        )}
        {sealed && (
          <Callout tone="needs-you" role="status" title="The sign-ins file is ready">
            {sealed.requested
              ? 'Download started. If your browser did not save it, select Save the sign-ins file again; it is kept until this dialog closes.'
              : 'Select Save the sign-ins file. Closing this dialog first discards it; its export is already in your audit history.'}
          </Callout>
        )}
        {shownError && (
          <Callout tone="failed" role="alert">
            {shownError}
            {refusesRecipe(current?.error) && <p>This server does not carry the environment recipe. Untick Environment recipe to export the rest.</p>}
          </Callout>
        )}
        <DialogFooter className={stickyFooter}>
          {signInsBlocked && signInsBlocked !== insecureWords && signInsBlocked !== bound.error && !('typed' in passphrase && passphrase.typed !== '' && passphrase.again !== '') && (plan || only.length === 0) && <p className="text-ui-sm text-muted max-sm:order-last sm:mr-auto sm:self-center">{signInsBlocked}</p>}
          {sealed ? (
            <>
              <Button variant={sealed.requested ? 'primary' : 'secondary'} onClick={done}>Done</Button>
              <Button variant={sealed.requested ? 'secondary' : 'primary'} onClick={saveSealed}>{sealed.requested ? 'Save the sign-ins file again' : 'Save the sign-ins file'}</Button>
            </>
          ) : (
            <>
              <Button variant="secondary" disabled={sealing} onClick={close}>Cancel</Button>
              <Button disabled={busy || (!readable && ((only.length > 0 && !plan) || (!wantReadable && !hasSignIns))) || signInsBlocked !== null} onClick={() => void download()}>
                {busy ? 'Downloading…'
                  : readable ? (signIns ? 'Make the sign-ins file' : 'Done')
                    : wantReadable ? (signIns ? 'Download both files' : 'Download')
                      : signIns ? 'Make the sign-ins file' : 'Nothing to export yet'}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

const outcomeWords = {
  preview: { add: 'New', skip: 'Already here', leave: 'Left out' },
  done: { add: 'Added', skip: 'Already here', leave: 'Left out' },
}

/** A note skipped for anything but a live duplicate: one removed, replaced or withdrawn in the workspace. */
function goneSkip(it: MemberImportItem): boolean {
  return it.item.startsWith('note ') && it.outcome === 'skip' && it.reason !== 'already a note'
}

type Choice = 'chosen' | 'waiting' | undefined

function Outcome({ outcome, done, choice, gone }: { outcome: MemberImportItem['outcome']; done: boolean; choice: Choice; gone: boolean }) {
  const word = choice === 'waiting' ? 'Needs a workspace' : gone ? 'Skipped' : outcomeWords[done ? 'done' : 'preview'][outcome]
  if (outcome === 'leave' && choice !== 'chosen') return <span className="inline-flex items-center gap-1 text-ui-sm font-medium whitespace-nowrap text-state-needs-you"><TriangleAlert className="size-3.5" />{word}</span>
  return <span className={outcome === 'add' ? 'text-ui-sm font-medium whitespace-nowrap text-state-done' : 'text-ui-sm whitespace-nowrap text-muted'}>{word}</span>
}

type Option = { id: string; name: string; suffix?: ReactNode; description?: string }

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
      if (named.get(w.name) === 1) return { id: w.id, name: w.name }
      const owner = w.owner_member_id && (w.owner_member_id === selfID ? 'you' : memberName({ members, mergedInto }, w.owner_member_id))
      return {
        id: w.id,
        name: w.name,
        suffix: <> <span className="whitespace-nowrap">({w.id})</span>{[visible(w.base_branch), owner && `Owner: ${visible(owner)}`].filter(Boolean).map((part) => ` · ${part}`).join('')}</>,
        description: w.origin ? visible(w.origin) : undefined,
      }
    })
    return { options, named }
  }, [workspaces, members, mergedInto, selfID])
}

export function ImportDialog({ client, file, onClose, onImported }: { client: Api; file: File; onClose: () => void; onImported: () => void }) {
  const { options, named } = useWorkspaceOptions()
  const cli = useCommandName()
  const [content, setContent] = useState<string | null>(null)
  const [fileNames, setFileNames] = useState<ReadonlyMap<string, string>>(new Map())
  const [mapping, setMapping] = useState<ReadonlyMap<string, string>>(new Map())
  const [attempt, setAttempt] = useState(0)
  const [preview, setPreview] = useState<{ asked: object; attempt: number; result: MemberImportResult } | null>(null)
  const [done, setDone] = useState<MemberImportResult | null>(null)
  const [pinned, setPinned] = useState<ReadonlyMap<string, 'pending' | 'done'>>(new Map())
  const [error, setError] = useState<{ text: string; stale?: boolean; again?: boolean } | null>(null)
  const [warnings, setWarnings] = useState<readonly string[]>([])
  const [busy, setBusy] = useState(false)
  const [rows, setRows] = useState<Record<string, number>>({})
  const [names, setNames] = useState(page)
  const open = useRef(true)
  const fileName = visible(file.name)

  useEffect(() => {
    open.current = true
    return () => {
      open.current = false
    }
  }, [])

  useEffect(() => {
    if (file.size > maxFileBytes) {
      setError({ text: `${fileName} is ${formatBytes(file.size)}, over the ${formatBytes(maxFileBytes)} limit of an export file (${maxFileBytes} bytes)` })
      return
    }
    let live = true
    readFileBase64(file).then((b64) => live && setContent(b64), (err: unknown) => live && setError({ text: errorSentence(err) }))
    return () => {
      live = false
    }
  }, [file, fileName])

  // The preview and the write send the same choices; the plan digest covers both.
  const choices = useMemo(() => {
    const leave = [...mapping].filter(([, to]) => to === leaveOut).map(([name]) => name)
    return { workspaces: Object.fromEntries([...mapping].filter(([, to]) => to !== leaveOut)), ...(leave.length > 0 && { leave_out: leave }), recipe: true }
  }, [mapping])
  useEffect(() => {
    if (content === null || done) return
    let live = true
    setError(null)
    client.memberImport({ content_base64: content, ...choices, dry_run: true }).then(
      (result) => {
        if (!live) return
        setPreview({ asked: choices, attempt, result })
        // A select maps the name the server reads, which an unresolved item reports, except an id mapped earlier and no longer reached.
        const ids = new Set(Object.values(choices.workspaces))
        const missed = result.items.filter((it) => it.workspace && !it.workspace_id && !ids.has(it.workspace))
        setFileNames((current) => new Map([...current, ...missed.map((it): [string, string] => [it.item, it.workspace!])]))
      },
      // A busy server, a timed-out upload or a lost connection may answer a second try; a refused file will not.
      (err: unknown) => live && setError({ text: errorSentence(err), again: !(err instanceof ApiError) || err.status >= 500 || err.status === 408 }),
    )
    return () => {
      live = false
    }
  }, [client, content, choices, done, attempt])

  const run = async () => {
    if (content === null || !preview) return
    setBusy(true)
    setError(null)
    try {
      // The server writes the recipe only under the SHA-256 of the one this preview showed.
      const recipe = preview.result.items.find((it) => it.item === 'recipe' && it.outcome === 'add')
      setDone(await client.memberImport({ content_base64: content, ...choices, plan: preview.result.plan, ...(recipe?.sha256 && { recipe_sha256: recipe.sha256 }) }))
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
      const result = await client.memoryPin(it.workspace_id, it.id, 'member')
      if (!open.current) {
        for (const warning of result.warnings ?? []) toast.warning(warning)
        return
      }
      setPinned((current) => new Map(current).set(it.item, 'done'))
      setWarnings((current) => [...current, ...(result.warnings ?? [])])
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
  const fresh = preview !== null && preview.asked === choices && preview.attempt === attempt && !error?.stale
  const items = useMemo(() => preview?.result.items ?? [], [preview])
  const adds = items.filter((it) => it.outcome === 'add').length
  // Names still to choose for are those the latest preview could not resolve; a select stays for every name seen.
  const unchosen = useMemo(() => {
    const ids = new Set(Object.values(choices.workspaces))
    return [...new Set(items.filter((it) => it.outcome === 'leave' && it.workspace && !it.workspace_id && !ids.has(it.workspace) && !mapping.has(it.workspace)).map((it) => it.workspace!))]
  }, [items, choices, mapping])
  const waiting = useMemo(() => new Set(unchosen), [unchosen])
  const unmatched = useMemo(() => [...new Set(fileNames.values())], [fileNames])
  const choice = (it: MemberImportItem): Choice => {
    if (it.outcome !== 'leave' || !it.workspace || it.workspace_id) return undefined
    if (mapping.get(it.workspace) === leaveOut) return 'chosen'
    return !done && waiting.has(it.workspace) ? 'waiting' : undefined
  }
  const needing = items.filter((it) => choice(it) === 'waiting').length
  const writesRecipe = items.some((it) => it.item === 'recipe' && it.outcome === 'add')
  const refused = error !== null && !preview && !done
  const nothing = !done && fresh && !error && adds === 0 && unchosen.length === 0
  const groups = useMemo(() => {
    if (!shown) return []
    return [
      { title: 'Preferences', prefix: 'preference ' },
      { title: 'Team-memory notes', prefix: 'note ' },
      { title: 'Environment recipe', prefix: 'recipe' },
    ].map(({ title, prefix }) => {
      const list = shown.items.filter((it) => (prefix === 'recipe' ? it.item === prefix : it.item.startsWith(prefix)))
      return { title, list }
    }).filter((g) => g.list.length > 0)
  }, [shown])
  return (
    <Dialog open onOpenChange={(next) => !next && !busy && onClose()}>
      <DialogContent className="grid-cols-[minmax(0,1fr)] md:max-w-2xl" showCloseButton={!done && !nothing && !refused && !busy}>
        <DialogHeader>
          <DialogTitle>{done ? 'Imported' : 'Import'}</DialogTitle>
          <DialogDescription>
            {shown ? `From ${fileName}, exported ${escapeInvisible(shown.exported_at.slice(0, 10))}, format ${shown.version}.` : `From ${fileName}.`}
            {done ? ` ${summary(done)}` : refused ? '' : ' Nothing is saved until you select Import.'}
          </DialogDescription>
        </DialogHeader>
        {!shown && !error && <Skeleton className="h-24" />}
        {!done && unmatched.length > 0 && (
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
          const tally = { waiting: 0, leave: 0, add: 0, skip: 0, gone: 0 }
          for (const it of list) tally[choice(it) === 'waiting' ? 'waiting' : goneSkip(it) ? 'gone' : it.outcome]++
          const words = { ...outcomeWords[done ? 'done' : 'preview'], gone: 'Skipped', waiting: tally.waiting === 1 ? 'Needs a workspace' : 'Need a workspace' }
          return (
            <div key={title} className="flex min-w-0 flex-col gap-2">
              <p className="flex flex-wrap justify-between gap-x-2 text-ui font-medium text-text">
                {title}
                <span className="text-ui-sm font-normal text-muted tabular-nums">
                  {(['waiting', 'leave', 'add', 'skip', 'gone'] as const).filter((o) => tally[o] > 0).map((o) => `${tally[o]} ${words[o].toLowerCase()}`).join(', ')}
                </span>
              </p>
              {title === 'Team-memory notes' && list.some((it) => it.outcome === 'add' || (!done && it.outcome === 'leave' && it.workspace && !it.workspace_id)) && (
                <p className="text-ui-sm text-muted">Imported notes are yours, unpinned, and readable by everyone in their workspace.</p>
              )}
              {title === 'Environment recipe' && list.some((it) => it.outcome === 'add') && (
                <p className="text-ui-sm text-muted">
                  {done
                    ? <>Read it, then run <Code>bash ~/.aether/environment.sh</Code> in <Code>{cli} terminal</Code> and save with <Code>{cli} env save</Code>.</>
                    : 'Read it in the export file first.'}
                </p>
              )}
              {title === 'Environment recipe' && list.some((it) => it.reason?.startsWith('a different file is already there')) && (
                <p className="text-ui-sm text-muted">The dashboard does not replace a recipe. <Code>{cli} import</Code> with <Code>--overwrite</Code> on this file does, after its own preview.</p>
              )}
              <InsetList aria-label={title}>
                {list.slice(0, limit).map((it) => (
                  <ImportRow
                    key={it.item}
                    it={it}
                    done={done !== null}
                    choice={choice(it)}
                    from={it.workspace_id ? fileNames.get(it.item) : undefined}
                    shared={!!it.workspace_id && (named.get(it.workspace ?? '') ?? 0) > 1}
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
        {shown && shown.left_alone.length > 0 && <p className="text-ui-sm text-muted">Left alone, since this server does not read them:{shown.left_alone.map((name, n) => <span key={n}> <Value text={name} /></span>)}.</p>}
        {shown && (shown.left_alone_flagged ?? 0) > 0 && (
          <p className="text-ui-sm text-muted">Left alone and not named: {shown.left_alone_flagged === 1 ? 'a section whose name' : `${shown.left_alone_flagged} sections whose names`} the secret scanner flags.</p>
        )}
        {shown && shown.items.length === 0 && <p className="text-ui text-muted">{shown.left_alone.includes('recipe') ? 'The file holds no preferences or notes.' : 'The file holds no preferences, notes or recipe.'}</p>}
        {nothing && items.length > 0 && (
          <p className="text-ui text-text">{nothingWords(items)}</p>
        )}
        {warnings.length > 0 && <Callout tone="needs-you" role="status" title="Pinned">{warnings.map((warning, n) => <p key={n}>{warning}</p>)}</Callout>}
        {error && (
          <Callout
            tone="failed"
            role="alert"
            actions={error.stale || error.again ? <Button size="sm" variant="secondary" onClick={() => setAttempt((n) => n + 1)}>Preview again</Button> : undefined}
          >
            {error.text}
          </Callout>
        )}
        {!done && !refused && unchosen.length > 0 && (
          <p className="text-ui-sm text-muted">
            {unchosen.length === 1 ? <>Choose a workspace for <Value text={unchosen[0]!} /> to import its items.</> : `Choose a workspace for ${unchosen.length} names under Workspaces in the file to import their items.`}
          </p>
        )}
        <DialogFooter className={stickyFooter}>
          {done || nothing || refused ? (
            <Button variant={done ? 'primary' : 'secondary'} onClick={onClose}>Close</Button>
          ) : (
            <>
              {(needing > 0 || writesRecipe) && (
                <div className="flex min-w-0 flex-col gap-1 max-sm:order-last sm:mr-auto sm:self-center">
                  {needing > 0 && <p className="flex items-center gap-1 text-ui-sm font-medium text-state-needs-you"><TriangleAlert className="size-3.5 shrink-0" />{counted(needing, 'item')} {needing === 1 ? 'needs' : 'need'} a workspace</p>}
                  {writesRecipe && <p className="text-ui-sm text-muted">Writes {recipePath} without running it. When you run it, it runs as you, with sudo.</p>}
                </div>
              )}
              <Button variant="secondary" disabled={busy} onClick={onClose}>Cancel</Button>
              <Button disabled={busy || adds === 0 || content === null || !fresh} onClick={() => void run()}>{busy ? 'Importing…' : adds === 0 ? 'Import' : `Import ${counted(adds, 'item')}`}</Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function ImportRow({ it, done, choice, from, shared, pinned, onPin }: {
  it: MemberImportItem
  done: boolean
  choice: Choice
  from: string | undefined
  shared: boolean
  pinned: 'pending' | 'done' | undefined
  onPin: () => void
}) {
  const note = it.item.startsWith('note ')
  const gone = goneSkip(it)
  const reason = it.outcome === 'skip' && !gone
    ? ''
    : choice === 'waiting'
      ? 'Choose it under Workspaces in the file.'
      : it.reason && escapeInvisible(gone ? it.reason.charAt(0).toUpperCase() + it.reason.slice(1) : it.reason)
  const kind = it.kind ?? ''
  return (
    <InsetListItem className="flex-wrap items-start">
      <div className="flex min-w-0 flex-[1_1_12rem] flex-col gap-1">
        {it.item === 'recipe' && it.path
          ? <span className="text-ui break-all text-text">~/{visible(it.path)} <span className="text-muted">({formatBytes(it.size ?? 0)})</span></span>
          : <span className={it.text ? 'text-ui break-words text-text' : 'text-ui text-muted'}>{it.text ? <Value text={it.text} /> : `${it.item}, text not shown`}</span>}
        {(it.workspace || it.pinned_for_me || it.scope === 'member' || (!note && it.text && !it.enabled)) && (
          <span className="flex flex-wrap gap-1">
            {it.workspace && (
              <Badge className="h-auto min-h-5 whitespace-normal">
                <span className="min-w-0 break-words">
                  {note && <>{memoryKinds.has(kind) ? kind : <Value text={kind} />} in </>}
                  {from !== undefined && from !== it.workspace && <><Value text={from} /> → </>}
                  <Value text={it.workspace} />
                  {shared && <> <span className="whitespace-nowrap">({it.workspace_id})</span></>}
                </span>
              </Badge>
            )}
            {note && it.scope === 'member' && <Badge>Member note</Badge>}
            {!note && it.text && !it.enabled && <Badge>Off</Badge>}
            {it.pinned_for_me && <Badge>{pinned === 'done' ? 'Pinned for you' : 'Was pinned for you'}</Badge>}
          </span>
        )}
        {it.files && it.files.length > 0 && <span className="text-ui-sm break-all text-muted">Files:{it.files.map((f, n) => <span key={n}> <Value text={f} /></span>)}</span>}
        {reason && <span className="text-ui-sm break-words text-muted">{reason}</span>}
      </div>
      <div className="flex shrink-0 items-center gap-2">
        {done && it.outcome === 'add' && it.pinned_for_me && pinned !== 'done' && <Button size="sm" variant="secondary" disabled={pinned === 'pending'} onClick={onPin}>Pin for me</Button>}
        <Outcome outcome={it.outcome} done={done} choice={choice} gone={gone} />
      </div>
    </InsetListItem>
  )
}

function nothingWords(items: MemberImportItem[]): string {
  const all = items.every((it) => it.outcome === 'skip')
  if (!items.some(goneSkip)) return all ? 'Nothing new: every item is already here.' : 'Nothing to import: every item is already here or left out.'
  return all ? 'Nothing new: every item is already here, or was removed, superseded or invalidated in this workspace.' : 'Nothing to import: every item is already here, left out, or was removed, superseded or invalidated in this workspace.'
}

function summary(result: MemberImportResult): string {
  const added = (prefix: string) => result.items.filter((it) => it.outcome === 'add' && it.item.startsWith(prefix)).length
  const counts = ([['preference ', 'preference'], ['note ', 'note']] as const).filter(([prefix]) => added(prefix) > 0).map(([prefix, noun]) => counted(added(prefix), noun))
  const sentences = counts.length > 0 ? [`Added ${counts.join(' and ')}.`] : []
  if (result.items.some((it) => it.item === 'recipe' && it.outcome === 'add')) sentences.push('Wrote your environment recipe, not run.')
  return sentences.length > 0 ? sentences.join(' ') : 'Added 0 preferences and 0 notes.'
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
        <span className="text-ui break-words text-text"><Value text={name} /></span>
        <span className="text-ui-sm text-muted">{count === 0 ? 'No workspace you reach has this name.' : count === 1 ? 'A workspace you reach has this name.' : `${count} workspaces you reach have this name. Choose one.`}</span>
      </label>
      <Select value={value ?? ''} onValueChange={onChange} disabled={disabled}>
        <SelectTrigger id={id} className="h-auto min-h-7 w-full py-1 coarse:h-auto coarse:min-h-11 md:w-64 [&>span]:whitespace-normal">
          <SelectValue placeholder="Choose a workspace" />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={leaveOut}>Leave its items out</SelectItem>
          {options.map((o) => <SelectItem key={o.id} value={o.id} description={o.description}><Value text={o.name} />{o.suffix}</SelectItem>)}
        </SelectContent>
      </Select>
    </InsetListItem>
  )
}
