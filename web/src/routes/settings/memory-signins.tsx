import { Fragment, useEffect, useId, useRef, useState } from 'react'
import { TriangleAlert } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, stickyFooterClass } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Skeleton } from '@/components/ui/skeleton'
import { ApiError, type Api, codeUnavailable, readFileBase64 } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { makePassphrase } from '@/lib/passphrase'
import { useLeaveWarning } from '@/lib/use-leave-warning'
import type { AuditEntry, MemberSignInImport, MemberSignInsExportResult, MemberSignInsImportResult } from '@/lib/types'
import { counted, escapeInvisible, quoted, Sha256Row, visible } from '@/routes/settings/memory-portable'
import { useStore } from '@/store'
import { useCommandName } from '@/store/hooks'
import { loadLinear } from '@/store/linear'

/** signinfile.MinPassphrase, counted in code points as the server counts runes. */
export const minPassphrase = 15
/** signinfile.MaxFile: the server refuses a larger sign-ins file whole. */
const maxSignInsBytes = 1 << 20
const codeConflict = -32003

export const signInsConsequences = [
  'Moves: the vendor replaces this login at each refresh, so it works on one server at a time. Stop using it here before you use it there. Import soon: once a session here refreshes it, the copy in the file is dead.',
  'Cloudfield cannot check whose account a subscription login is. If a teammate typed /login in a session on your shared account, it is theirs.',
]

export const insecureWords = 'This page is not a secure context (plain HTTP), so the dashboard does not ask for or send a sign-ins passphrase here. Open the dashboard over https or on localhost.'

/** Plain HTTP other than localhost: a passphrase typed or sent here crosses the network in the clear. */
export function insecurePage(): boolean {
  return window.isSecureContext === false
}

/** cloudfield gui's words when the call may have reached the server but no answer came back: the connection failed, or its watchdog stopped waiting. */
const noAnswer = /^(?:(?:server|network) unreachable: |server did not answer )/

/** No answer from the server, so it may have done the write; a refusal from the server or the gateway is definite. */
export function outcomeUnknown(err: unknown): boolean {
  if (!(err instanceof ApiError)) return true
  return err.code === undefined || (err.code === codeUnavailable && noAnswer.test(errorSentence(err)))
}

export type GatewayBinding = { ready: boolean; error?: string; params: { gateway_link?: string } }

/** Under cloudfield gui, the link this dialog opened against, sent with each call that carries the passphrase: a relink in a terminal afterwards makes the gateway refuse it instead of sending it to another server. Without the link, no passphrase is sent. */
export function useGatewayBinding(client: Api): GatewayBinding {
  const local = useStore((s) => s.capabilities?.gateway === 'local')
  const [read, setRead] = useState<{ link?: string; error?: string } | null>(null)
  useEffect(() => {
    if (!local) return
    let live = true
    client.localLinkStatus().then(
      (status) => live && setRead(status.link_key
        ? { link: status.link_key }
        : { error: 'this cloudfield gui does not report which server it reaches (link.status has no link_key), so the dashboard sends no passphrase through it; update cloudfield, then open this dialog again' }),
      (err: unknown) => live && setRead({ error: `${errorSentence(err)}; without the server cloudfield gui reaches, the dashboard sends no passphrase` }),
    )
    return () => {
      live = false
    }
  }, [client, local])
  if (!local) return { ready: true, params: {} }
  return { ready: read?.link !== undefined, ...(read?.error && { error: read.error }), params: read?.link ? { gateway_link: read.link } : {} }
}

/** A passphrase the person types twice, or one made for them and shown once. */
export type Passphrase = { made: string } | { typed: string; again: string }

export function passphraseText(p: Passphrase): string {
  return 'made' in p ? p.made : p.typed
}

/** Why the passphrase cannot seal the file yet, as the CLI says it; null when it can. */
export function passphraseProblem(p: Passphrase): string | null {
  if ('made' in p) return null
  if (p.typed === '') return 'Type a passphrase twice, or select Make one for me.'
  if (/[\uD800-\uDFFF]/u.test(p.typed)) return 'The passphrase holds a character that is not valid text, so the file would be sealed with another one; type it again or have one made.'
  if ([...p.typed].length < minPassphrase) return `A passphrase you type needs at least ${minPassphrase} characters, a floor that does not stop guessing on a stolen file.`
  if (p.again !== p.typed) return 'The two passphrases differ.'
  return null
}

/** What the sign-ins file would hold, as `cloudfield export --logins` lists it before it asks for a passphrase. */
export function SignInsPreview({ plan }: { plan: MemberSignInsExportResult }) {
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <p className="text-ui-sm text-muted">Anyone with that file and the passphrase can act as you at these services:</p>
      {plan.sign_ins.length === 0
        ? <p className="text-ui text-muted">You have no sign-in to export.</p>
        : (
            <InsetList aria-label="Sign-ins in the file">
              {plan.sign_ins.map((s, n) => (
                <InsetListItem key={n} className="flex-wrap items-start">
                  <span className="flex min-w-0 flex-[1_1_12rem] flex-col">
                    <span className="text-ui break-words text-text">{s.agent} · {visible(s.login)}</span>
                    <span className="text-ui-sm break-words text-muted">{visible(s.account ? `${s.kind}, ${s.account}` : s.kind)}</span>
                    {(s.dropped ?? 0) > 0 && <span className="text-ui-sm text-muted">{counted(s.dropped!, 'other field')} of its file left out, never copied</span>}
                  </span>
                  <Badge tone={s.moves ? 'needs-you' : 'neutral'}>{s.moves ? 'Moves' : 'Copy'}</Badge>
                </InsetListItem>
              ))}
            </InsetList>
          )}
      {plan.left_out.length > 0 && (
        <div className="flex min-w-0 flex-col gap-1">
          <p className="text-ui font-medium text-text">Left out · {plan.left_out.length}</p>
          <ul aria-label="Left out" className="flex min-w-0 flex-col gap-1 text-ui-sm text-muted">
            {plan.left_out.map((l, n) => <li key={n} className="break-words">{capitalised(escapeInvisible(l.item))}: <Reason text={l.reason} /></li>)}
          </ul>
        </div>
      )}
      <div className="flex flex-col gap-1 text-ui-sm text-muted">
        <p>Never included: {plan.never_included.join(', ')}.</p>
        {signInsConsequences.map((line) => <p key={line}>{line}</p>)}
      </div>
    </div>
  )
}

/** Copies the made words, or selects them for a manual copy; never through a toast, which would show them outside this dialog. */
function CopyWords({ text, source }: { text: string; source: React.RefObject<HTMLElement | null> }) {
  const [state, setState] = useState<'copied' | 'selected' | null>(null)
  const live = useRef(true)
  useEffect(() => {
    live.current = true
    return () => {
      live.current = false
    }
  }, [])
  const select = () => {
    if (!live.current || !source.current) return
    const range = document.createRange()
    range.selectNodeContents(source.current)
    window.getSelection()?.removeAllRanges()
    window.getSelection()?.addRange(range)
    setState('selected')
  }
  const copy = () => {
    if (!navigator.clipboard) {
      select()
      return
    }
    navigator.clipboard.writeText(text).then(() => live.current && setState('copied'), select)
  }
  return (
    <>
      <Button type="button" size="sm" variant="secondary" onClick={copy}>Copy</Button>
      {state && <span role="status" className="text-ui-sm text-muted">{state === 'copied' ? 'Copied.' : 'Selected; press Ctrl+C to copy.'}</span>}
    </>
  )
}

/** The passphrase the sign-ins file is encrypted with: typed twice, or ten words made in this browser and shown once. */
export function PassphraseFields({ value, disabled, onChange }: { value: Passphrase; disabled: boolean; onChange: (next: Passphrase) => void }) {
  const words = useRef<HTMLElement>(null)
  if ('made' in value) {
    return (
      <div className="flex min-w-0 flex-col gap-2">
        <p className="text-ui font-medium text-text">Passphrase</p>
        <p className="flex min-w-0 flex-wrap items-center gap-2">
          <Code ref={words} className="min-w-0">
            {value.made.split('-').map((word, n) => (
              <Fragment key={n}>
                {n > 0 && <>-<wbr /></>}
                <span className="whitespace-nowrap">{word}</span>
              </Fragment>
            ))}
          </Code>
          <CopyWords text={value.made} source={words} />
        </p>
        <p className="text-ui-sm text-text">Write it down. Without it the file cannot be opened, by you or by Cloudfield. It is shown only until this dialog closes.</p>
        {!disabled && <span><Button size="sm" variant="ghost" onClick={() => onChange({ typed: '', again: '' })}>Type my own instead</Button></span>}
      </div>
    )
  }
  const problem = value.typed !== '' && value.again !== '' ? passphraseProblem(value) : null
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <div className="flex min-w-0 flex-wrap items-end gap-2">
        <FormField label="Passphrase" className="min-w-0 flex-[1_1_12rem]" help={`At least ${minPassphrase} characters.`}>
          <Input type="password" autoComplete="off" disabled={disabled} value={value.typed} onChange={(event) => onChange({ ...value, typed: event.target.value })} />
        </FormField>
        <FormField label="Again" className="min-w-0 flex-[1_1_12rem]" help="The same, to catch a typo." error={problem ?? undefined}>
          <Input type="password" autoComplete="off" disabled={disabled} value={value.again} onChange={(event) => onChange({ ...value, again: event.target.value })} />
        </FormField>
      </div>
      <span><Button size="sm" variant="secondary" disabled={disabled} onClick={() => onChange({ made: makePassphrase() })}>Make one for me</Button></span>
    </div>
  )
}

const outcomeWords: Record<MemberSignInImport['outcome'], [string, string]> = {
  add: ['Would add', 'Added'],
  skip: ['Would skip', 'Skipped'],
  failed: ['Failed', 'Failed'],
}

function capitalised(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1)
}

/** The server's reason as it sent it, with each command it names set as code: after "run ", "in cloudfield <command>," or a leading "cloudfield <command> <subcommand>". */
function Reason({ text }: { text: string }) {
  const parts: React.ReactNode[] = []
  let at = 0
  for (const m of text.matchAll(/\b(?:run ([^,]+)|in (cloudfield [a-z]+)(?=,))|^(cloudfield [a-z]+ [a-z]+)(?= )/g)) {
    const command = m[1] ?? m[2] ?? m[3]
    const start = m.index + m[0].length - command.length
    parts.push(escapeInvisible(text.slice(at, start)), <Code key={start}>{escapeInvisible(command)}</Code>)
    at = start + command.length
  }
  parts.push(escapeInvisible(text.slice(at)))
  return <>{parts}</>
}

function SignInRow({ s, done }: { s: MemberSignInImport; done: boolean }) {
  const linearKey = s.outcome === 'add' && s.agent === 'linear'
  const action = linearKey ? 'as your Linear key' : s.outcome === 'add' ? `as login ${quoted(s.login)}, not shared` : <Reason text={s.reason ?? ''} />
  const words = linearKey ? ['Would save', 'Saved'] : outcomeWords[s.outcome]
  return (
    <InsetListItem className="flex-wrap items-start">
      <span className="flex min-w-0 flex-[1_1_12rem] flex-col">
        <span className="text-ui break-words text-text">{s.agent} · {visible(s.login)}</span>
        <span className="text-ui-sm break-words text-muted">{visible(s.kind)}{s.account && <>; the file says {visible(s.account)}</>}</span>
        <span className="text-ui-sm break-words text-muted">{words[done ? 1 : 0]}{s.outcome === 'add' ? ' ' : ': '}{action}</span>
      </span>
      {s.moves && s.outcome === 'add' && <Badge tone="needs-you">Moves</Badge>}
    </InsetListItem>
  )
}

/** What a finished import did, as `cloudfield import --logins` prints it after the rows. */
function importedLines(res: MemberSignInsImportResult): string[] {
  const adds = res.sign_ins.filter((s) => s.outcome === 'add')
  const added = adds.filter((s) => s.agent !== 'linear')
  const moved = added.filter((s) => s.moves)
  const failed = res.sign_ins.filter((s) => s.outcome === 'failed').length
  const lines = [added.length > 0 ? `Added as logins: ${added.map((s) => `${visible(s.login)} (${s.agent})`).join(', ')}.` : 'Added no logins.']
  if (moved.length > 0) lines.push(`Moved here: ${moved.map((s) => `${s.agent} ${visible(s.login)}`).join(', ')}. The vendor replaces these at each refresh, so each works on one server at a time: stop using them on the old server.`)
  if (failed > 0) lines.push(`${counted(failed, 'sign-in')} of ${res.sign_ins.length} failed; ${adds.length} added, ${res.sign_ins.length - adds.length - failed} skipped.`)
  return lines
}

/** Import of a sign-ins file (`.age`): its passphrase, the server's preview, then the import of what the preview showed. The passphrase and file stay in this component's state only, gone when it closes. */
const savesLinear = (r: MemberSignInsImportResult) => r.sign_ins.some((s) => s.agent === 'linear' && s.outcome === 'add')

export function SignInsImportDialog({ client, file, onClose, onImported }: { client: Api; file: File; onClose: () => void; onImported: () => void }) {
  const [content, setContent] = useState<string | null>(null)
  const [passphrase, setPassphrase] = useState('')
  const [preview, setPreview] = useState<MemberSignInsImportResult | null>(null)
  const [done, setDone] = useState<MemberSignInsImportResult | null>(null)
  const [error, setError] = useState<{ text: string; stale?: boolean; unknown?: boolean } | null>(null)
  const [busy, setBusy] = useState<'preview' | 'write' | null>(null)
  const previewAbort = useRef<AbortController | null>(null)
  const open = useRef(true)
  const fileName = visible(file.name)
  const helpId = useId()
  const bound = useGatewayBinding(client)

  useEffect(() => {
    open.current = true
    return () => {
      open.current = false
    }
  }, [])

  useLeaveWarning(busy === 'write')

  useEffect(() => {
    if (file.size > maxSignInsBytes) {
      setError({ text: `${fileName} is over the ${maxSignInsBytes}-byte limit of a sign-ins file` })
      return
    }
    let live = true
    readFileBase64(file).then((b64) => live && setContent(b64), (err: unknown) => live && setError({ text: errorSentence(err) }))
    return () => {
      live = false
    }
  }, [file, fileName])

  const look = async () => {
    if (content === null) return
    const abort = new AbortController()
    previewAbort.current = abort
    setBusy('preview')
    setError(null)
    try {
      const result = await client.memberSignInsImport({ content_base64: content, passphrase, dry_run: true, ...bound.params }, abort.signal)
      if (open.current) setPreview(result)
    } catch (err) {
      if (open.current && !abort.signal.aborted) setError({ text: errorSentence(err), stale: err instanceof ApiError && err.code === codeConflict })
    } finally {
      if (open.current) setBusy(null)
    }
  }
  const run = async () => {
    if (content === null || !preview) return
    setBusy('write')
    setError(null)
    try {
      const result = await client.memberSignInsImport({ content_base64: content, passphrase, plan: preview.plan, ...bound.params })
      if (!open.current) return
      setDone(result)
      setContent(null)
      setPassphrase('')
      onImported()
      if (savesLinear(result)) void loadLinear(useStore, client)
    } catch (err) {
      if (!open.current) return
      if (outcomeUnknown(err)) {
        const where = savesLinear(preview) ? 'your logins in Settings → Agents, your Linear key in Settings → Connections → Linear' : 'your logins in Settings → Agents'
        setError({ text: `${errorSentence(err)}. No answer arrived, so whether the import went ahead is unknown: check ${where} and the Last sign-ins import line on Settings → Memory before you import again.`, unknown: true })
        onImported()
        if (savesLinear(preview)) void loadLinear(useStore, client)
      } else {
        setError({ text: errorSentence(err), stale: err instanceof ApiError && err.code === codeConflict })
      }
    } finally {
      if (open.current) setBusy(null)
    }
  }
  // A preview reads only, so Cancel stops it; a write stays until it answers.
  const close = () => {
    if (busy === 'write') return
    previewAbort.current?.abort()
    onClose()
  }

  const shown = done ?? preview
  const adds = preview?.sign_ins.filter((s) => s.outcome === 'add').length ?? 0
  const tooLarge = file.size > maxSignInsBytes
  return (
    <Dialog open onOpenChange={(next) => !next && close()}>
      <DialogContent className="grid-cols-[minmax(0,1fr)] md:max-w-2xl" showCloseButton={!done && busy !== 'write'}>
        <DialogHeader>
          <DialogTitle>{done ? 'Imported sign-ins' : 'Import sign-ins'}</DialogTitle>
          <DialogDescription>
            {shown ? `From ${fileName}, exported ${escapeInvisible(shown.exported_at.slice(0, 10))}, format ${shown.format}.` : `From ${fileName}, encrypted with a passphrase.`}
            {!done && ' Nothing is added until you select Import.'}
          </DialogDescription>
        </DialogHeader>
        {!preview && !tooLarge && insecurePage() && <Callout tone="failed" role="alert">{insecureWords}</Callout>}
        {!preview && !tooLarge && !insecurePage() && bound.error && <Callout tone="failed" role="alert">{bound.error}</Callout>}
        {!preview && !tooLarge && !insecurePage() && !bound.error && (
          <form className="flex min-w-0 flex-col gap-1" onSubmit={(event) => { event.preventDefault(); void look() }}>
            <div className="flex min-w-0 flex-wrap items-end gap-2">
              <FormField label="Passphrase" className="min-w-0 flex-[1_1_14rem]">
                <Input type="password" autoComplete="off" autoFocus aria-describedby={helpId} disabled={busy !== null} value={passphrase} onChange={(event) => setPassphrase(event.target.value)} />
              </FormField>
              <Button type="submit" disabled={busy !== null || content === null || passphrase === '' || !bound.ready}>{busy ? 'Opening…' : 'Preview'}</Button>
            </div>
            <p id={helpId} className="text-ui-sm text-muted">The one the file was exported with. The server uses it in memory and never stores it.</p>
          </form>
        )}
        {shown && <div className="text-ui-sm text-muted"><Sha256Row sum={shown.sha256} label="Copy the sign-ins file's SHA-256" /></div>}
        {shown && (shown.sign_ins.length === 0
          ? <p className="text-ui text-muted">The file holds no sign-ins.</p>
          : <InsetList aria-label="Sign-ins in the file">{shown.sign_ins.map((s, n) => <SignInRow key={n} s={s} done={done !== null} />)}</InsetList>)}
        {shown && (shown.sign_in_again?.length ?? 0) > 0 && <p className="text-ui-sm text-muted">Sign in again here: {shown.sign_in_again!.map(visible).join(', ')}.</p>}
        {preview && !done && (
          <p role="status" className="flex gap-2 text-ui text-text">
            <TriangleAlert aria-hidden className="mt-1 size-3.5 shrink-0 text-state-needs-you" />
            Import only a file you made: a sign-in from someone else runs your sessions on their account.
          </p>
        )}
        {done && importedLines(done).map((line) => <p key={line} className="text-ui text-text">{line}</p>)}
        {done?.slack_error && <Callout tone="failed" role="alert">Slack notice failed: {done.slack_error}</Callout>}
        {done?.panel_error && <Callout tone="failed" role="alert">Assistant panel notice failed: {done.panel_error}</Callout>}
        {busy === 'preview' && <Skeleton className="h-10" />}
        {error && (
          <Callout
            tone="failed"
            role="alert"
            actions={preview && !error.unknown ? <Button size="sm" variant="secondary" onClick={() => { setPreview(null); void look() }}>Preview again</Button> : undefined}
          >
            {error.text}
          </Callout>
        )}
        <DialogFooter className={stickyFooterClass}>
          {done ? (
            <Button onClick={onClose}>Close</Button>
          ) : (
            <>
              <Button variant="secondary" disabled={busy === 'write'} onClick={close}>Cancel</Button>
              {preview && <Button disabled={busy !== null || adds === 0 || error?.stale || error?.unknown} onClick={() => void run()}>{busy === 'write' ? 'Importing…' : adds === 0 ? 'Nothing to import' : `Import ${counted(adds, 'sign-in')}`}</Button>}
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

/** How the call an audit entry records came, in the words the server's notice uses (callerText in internal/sshd/signins.go). */
function caller(e: AuditEntry): string {
  if (e.via === 'dashboard') return 'from the dashboard this server hosts'
  return e.client ? `from a Cloudfield client at release ${visible(e.client)}` : 'from a Cloudfield client'
}

type Last = { entry: AuditEntry | null } | { error: string } | { unavailable: true }

/** "Last sign-ins export" and "import": the newest security entry of each method in the member's own audit history. */
export function LastSignIns({ client, refresh }: { client: Api; refresh: number }) {
  const self = useStore((s) => s.info?.member.id)
  const cli = useCommandName()
  const [last, setLast] = useState<{ export: Last; import: Last } | null>(null)
  const [again, setAgain] = useState(0)
  useEffect(() => {
    if (!self) return
    let live = true
    const read = (method: string): Promise<Last> => client.auditList({ method, security: true, mine: true, limit: 1 }).then(
      (r): Last => {
        // A server older than these filters ignores them and returns other entries, without `security`.
        if (r.entries.some((e) => e.method !== method || e.security !== true || e.member_id !== self)) return { unavailable: true }
        return { entry: r.entries[0] ?? null }
      },
      (err: unknown) => ({ error: errorSentence(err) }),
    )
    void Promise.all([read('member.signins.export'), read('member.signins.import')]).then(([exported, imported]) => live && setLast({ export: exported, import: imported }))
    return () => {
      live = false
    }
  }, [client, self, refresh, again])
  if (!last) return null
  const line = (label: string, l: Last) => {
    if ('error' in l) return `${label}: could not be read: ${l.error}`
    if ('unavailable' in l) return `${label}: unavailable; this server cannot list it yet (${cli} audit shows your history)`
    if (!l.entry) return `${label}: none`
    return `${label}: ${new Date(l.entry.at).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' })}, ${caller(l.entry)}`
  }
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-ui-sm text-muted">
      <div className="flex min-w-0 flex-[1_1_16rem] flex-col">
        <p>{line('Last sign-ins export', last.export)}</p>
        <p>{line('Last sign-ins import', last.import)}</p>
      </div>
      <Button size="sm" variant="secondary" onClick={() => setAgain((n) => n + 1)}>Refresh</Button>
    </div>
  )
}
