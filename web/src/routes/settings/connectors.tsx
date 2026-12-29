import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { Confirm } from '@/components/confirm'
import { Claude, OpenAI } from '@/components/icons'
import { CopyableCommand } from '@/components/copyable-command'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { RelativeTime } from '@/components/ui/relative-time'
import { Spinner } from '@/components/ui/spinner'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { type Api, ApiError, codeMethodNotFound } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { calendarDate, errorSentence } from '@/lib/format'
import { useCountdown } from '@/lib/hooks'
import type { Connector, ConnectorCode, ConnectorList, ServerEdge, SignedOutConnector } from '@/lib/types'
import { randomID } from '@/lib/utils'
import { SettingRow, SettingsSection } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { useCapability, useCommandName } from '@/store/hooks'
import { useKept } from '@/store/kept'

/** The section's element id and its `section` route param. */
export const CONNECTORS_SECTION_ID = 'connectors'

const pollMs = 3000
const warnBeforeMs = 7 * 24 * 60 * 60_000
const docs = 'https://github.com/cloudfield-ai/cloudfield/blob/main/docs'

type App = 'chatgpt' | 'claude'

const scopeNames: Record<string, string> = { read: 'Read', write: 'Launch and message', control: 'Stop and approve' }

const scopes: [string, ReactNode][] = [
  ['Read, always', 'Workspaces, agents, every member’s sessions and their history, pull requests and team memory.'],
  ['Launch and message, checked by default', 'Launch sessions; message, pause and resume sessions; answer agents and teammates; mark sessions reviewed.'],
  ['Stop and approve, unchecked by default', (
    <>
      Decide permission requests, stop and close sessions.
      <strong className="my-1.5 block border-l-2 border-state-needs-you pl-3 font-medium text-text">
        This includes pushing session branches, creating and merging pull requests, and turning on automatic tool approvals for <span className="text-state-needs-you">up to 8 hours</span> in your open and new sessions.
      </strong>
      Text an agent wrote could talk the assistant into approving or ending work without asking you.
    </>
  )],
]

type Failure = { text: string; fix: ReactNode; old?: boolean }

function Link({ href, children }: { href: string; children: ReactNode }) {
  return <a href={href} target="_blank" rel="noreferrer" className="text-accent underline-offset-2 hover:underline">{children}</a>
}

function failure(err: unknown): Failure {
  const text = errorSentence(err)
  if (err instanceof ApiError && err.code === codeMethodNotFound) {
    return { text, old: true, fix: <>This server is too old for MCP connectors. An admin updates it in <strong>Settings &gt; Server</strong> or with <Code>sudo cloudfield-server update</Code>.</> }
  }
  if (/has no edge|not connected to its edge/.test(text)) return { text, fix: <Link href={`${docs}/edge.md#turning-it-on`}>Edge guide</Link> }
  return { text, fix: <Link href={`${docs}/connectors.md#troubleshooting`}>Connector troubleshooting</Link> }
}

function FailureCallout({ failure: { text, fix } }: { failure: Failure }) {
  return (
    <Callout tone="failed" role="alert">
      <p className="whitespace-pre-wrap">{text}</p>
      <p className="mt-1 text-ui-sm">{fix}</p>
    </Callout>
  )
}

function label(c: Connector | SignedOutConnector): string {
  return `${c.client_name} (${c.redirect_host})`
}

// Claude Code's client id is on claude.ai too, so it opens the Claude tab.
// A server before client_id names only the redirect host.
function appOf(c: Pick<Connector, 'client_id' | 'redirect_host'>): App {
  return (c.client_id ? c.client_id.startsWith('https://chatgpt.com/') : c.redirect_host === 'chatgpt.com') ? 'chatgpt' : 'claude'
}

const isClaudeCode = (c?: Connector) => c?.client_id === 'https://claude.ai/oauth/claude-code-client-metadata'

function SignedOutRow({ record, onDismiss, onSignIn, disabled }: {
  record: SignedOutConnector
  onDismiss: () => Promise<void>
  onSignIn?: () => void
  disabled: boolean
}) {
  const [dismissing, setDismissing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const dismiss = async () => {
    setDismissing(true)
    setError(null)
    try {
      await onDismiss()
    } catch (err) {
      setError(errorSentence(err))
      setDismissing(false)
    }
  }
  const when = Date.parse(record.signed_out_at)
  const reason = record.reason === 'expired' ? ' after 30 days without a refresh'
    : record.reason === 'reused' ? ' because a refresh token was used again' : ''
  return (
    <SettingRow label={label(record)}>
      <Callout
        tone="failed"
        title="Signed out."
        actions={(
          <>
            {onSignIn && <Button size="sm" variant="secondary" aria-label={`Sign in again to ${label(record)}`} disabled={disabled || dismissing} onClick={onSignIn}>Sign in again</Button>}
            <Button size="sm" variant="ghost" aria-label={`Dismiss ${label(record)} sign-out notice`} busy={dismissing} onClick={() => void dismiss()}>Dismiss</Button>
          </>
        )}
      >
        Its sign-in ended{Number.isFinite(when) && ` on ${calendarDate.format(when)}`}{reason}. This connector cannot reach Cloudfield until you sign in again.
      </Callout>
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
    </SettingRow>
  )
}

// moveClaims maps a new connector's id to the move that took it as its
// replacement, across tabs, so two moves of the same app never both take
// one connector and revoke two. A move holds one claim at a time.
const moveClaims = 'cloudfield:connector-move-claims'

function claimMove(id: string, move: string, live: Connector[]): boolean {
  const ids = new Set(live.map((c) => c.id))
  const claims = Object.fromEntries(Object.entries(JSON.parse(localStorage.getItem(moveClaims) ?? '{}') as Record<string, string>).filter(([c, m]) => ids.has(c) && m !== move))
  if (claims[id]) return false
  claims[id] = move
  localStorage.setItem(moveClaims, JSON.stringify(claims))
  return true
}

function scopeList(c: Connector): string {
  return c.scopes.map((s) => scopeNames[s] ?? s).join(', ')
}

function Step({ n, children }: { n: number; children: ReactNode }) {
  return (
    <li className="flex min-w-0 gap-2">
      <span aria-hidden className="grid size-5 shrink-0 place-items-center rounded-full border border-seam text-ui-xs tabular-nums text-muted">{n}</span>
      <div className="flex min-w-0 flex-1 flex-col gap-1.5">{children}</div>
    </li>
  )
}

function CodeStep({ code, busy, expired, onMint }: { code: ConnectorCode | null; busy: boolean; expired: boolean; onMint: () => void }) {
  const countdown = useCountdown(code?.expires_at)
  if (!code) {
    return (
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <Button size="sm" disabled={busy} onClick={onMint}>{busy ? 'Getting a code…' : 'Get a code'}</Button>
        <span className="text-muted">{expired ? 'The last code expired. ' : ''}A code works once, for 10 minutes.</span>
      </div>
    )
  }
  return (
    <>
      <CopyableCommand command={code.code} />
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <p role="timer" aria-live="off" className="tabular-nums text-muted">One use, {countdown}.</p>
        <Button size="sm" variant="ghost" disabled={busy} onClick={onMint}>New code</Button>
      </div>
    </>
  )
}

const chatGPTPlugins = <Link href="https://chatgpt.com/plugins">ChatGPT Plugins</Link>
const claudeConnectors = <Link href="https://claude.ai/settings/connectors">Claude connectors</Link>

const guides: Record<App, { open: ReactNode; paste: ReactNode; note: string }> = {
  chatgpt: {
    open: <>On chatgpt.com, open {chatGPTPlugins}, select <strong>+</strong>, then <strong>Add custom MCP server</strong>.</>,
    paste: <>Name it <strong>Cloudfield</strong>, paste this URL as the server URL, choose <strong>OAuth</strong>, then select <strong>Create as a plugin</strong> and install it.</>,
    note: 'Write tools need ChatGPT Business or Enterprise/Edu; Pro gets the read tools only. Once added, it works in ChatGPT on the web, desktop and phone.',
  },
  claude: {
    open: <>Open {claudeConnectors} (<strong>Customize &gt; Connectors</strong>) and select <strong>Add custom connector</strong>. On Team and Enterprise, an Owner adds it first under <strong>Organization settings &gt; Connectors</strong>.</>,
    paste: <>Name it <strong>Cloudfield</strong>, paste this URL, leave <strong>Advanced settings</strong> empty, select <strong>Add</strong>, then <strong>Connect</strong>.</>,
    note: 'Free allows one custom connector. Once added, it works in Claude on the web, desktop and phone.',
  },
}

const recoverySteps = {
  chatgpt: {
    name: 'ChatGPT',
    guide: 'add-it-in-chatgpt',
    start: <>In {chatGPTPlugins}, open Cloudfield and start sign-in.</>,
  },
  claude: {
    name: 'Claude',
    guide: 'add-it-in-claude',
    start: <>In {claudeConnectors}, select <strong>Connect</strong> for Cloudfield to start sign-in.</>,
  },
  claudeCode: {
    name: 'Claude Code',
    guide: 'claude-code',
    start: <>In Claude Code, run <Code>/mcp</Code> and authenticate Cloudfield.</>,
  },
}

function SignInStep({ watching, busy, expired, onWatch }: { watching: boolean; busy: boolean; expired: boolean; onWatch: () => void }) {
  return (
    <>
      <p>On the Cloudfield pages that open, sign in to the edge with GitHub, select <strong>Continue</strong> next to this server, choose its scopes and select <strong>Allow</strong>. No code is needed.</p>
      {!watching && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
          <Button size="sm" variant="secondary" disabled={busy} onClick={onWatch}>Watch for the connection</Button>
          <span className="text-muted">{expired ? 'Nothing connected in the last 10 minutes. ' : ''}Shows it here once it connects, for 10 minutes.</span>
        </div>
      )}
    </>
  )
}

type ListInfo = Omit<ConnectorList, 'connectors'>

const atUniversal = (info: ListInfo, url?: string | null) =>
  !!url && (url === info.universal_url || (info.universal_urls ?? []).includes(url))

// The universal URL at any address of the edge is one place: the same
// page, the same sign-in, and a connector added at one counts at another.
const sameURL = (info: ListInfo, a?: string, b?: string) => a === b || (atUniversal(info, a) && atUniversal(info, b))

// sameClient reports whether c was added by the same app client as old.
const sameClient = (old: Connector, c: Connector) => (old.client_id ? c.client_id === old.client_id : c.redirect_host === old.redirect_host)

// noticeStop is why a move or reconnect of old stops once c, old itself or
// its replacement, is at an address the edge marks retiring or retired.
const noticeStop = (c: Connector, old: Connector) => c.id === old.id
  ? `The edge now says the address ${label(c)} was added at is ${c.notice?.state}, so ${label(old)} was not revoked. Follow the steps on its row in this list.`
  : `The edge says the address the new ${c.client_name} connector was added at is ${c.notice?.state}, so ${label(old)} was not revoked. Follow the steps on the new connector’s row in this list.`

const signsInAt = (info: ListInfo, url?: string) => !!info.sign_in && (!url || sameURL(info, url, info.url))

function Setup({
  app,
  entry,
  recovery,
  info,
  edgeNote,
  code,
  at,
  watching,
  busy,
  expired,
  onMint,
}: {
  app: App
  entry?: string
  recovery: keyof typeof recoverySteps | null
  info: ListInfo
  edgeNote: ReactNode
  code: ConnectorCode | null
  at?: string
  watching: boolean
  busy: boolean
  expired: boolean
  onMint: () => void
}) {
  const guide = guides[app]
  const steps = recovery && recoverySteps[recovery]
  const cli = useCommandName()
  const url = at ?? code?.url ?? info.url ?? null
  const universal = atUniversal(info, url)
  const missing = edgeNote ?? <p className="text-muted">The URL appears with the code.</p>
  const urlNotes = (
    <>
      {at && !atUniversal(info, at) && <p className="text-muted">This is this server’s own URL, where the connector you are reconnecting was added. Its page asks for a code.</p>}
      {url && info.universal_url && !universal && !at && (
        <p className="text-muted">
          This is this server’s own URL. To use the one URL <Code>{info.universal_url}</Code> instead, link a GitHub account in <strong>Profile &gt; Sign-ins &gt; Link a GitHub account</strong>, or run <Code>{cli} member link --github &lt;login&gt;</Code>.
        </p>
      )}
    </>
  )
  return (
    <div className="flex min-w-0 flex-col gap-3">
      {steps && <h4 className="text-ui font-medium text-text">Sign in again to {steps.name}</h4>}
      {universal && !entry && !steps && <p>Install Cloudfield from the {app === 'chatgpt' ? 'ChatGPT' : 'Claude'} directory where it is listed, or add it as a custom connector:</p>}
      <ol className="flex min-w-0 flex-col gap-3">
        {steps ? (
          <>
            <Step n={1}>
              <p>Check the Cloudfield address in {steps.name}. If it differs, <Link href={`${docs}/connectors.md#${steps.guide}`}>add Cloudfield again</Link> at this URL.</p>
              {url ? <CopyableCommand command={url} /> : missing}
              {urlNotes}
            </Step>
            <Step n={2}><p>{steps.start}</p></Step>
          </>
        ) : entry
          ? (
              <>
                <Step n={1}>
                  <p>In a terminal, add Cloudfield to Claude Code as <Code>{entry}</Code>, in the same scope as your current entry: in its project directory, or with <Code>--scope user</Code> if it is in your user config. Keep your current entry until step 4.</p>
                  {url ? <CopyableCommand wrap command={`claude mcp add --transport http ${entry} ${url}`} /> : missing}
                  <p className="text-muted">If it answers that <Code>{entry}</Code> already exists, left from a move or reconnect that did not finish, run <Code>claude mcp remove {entry}</Code> and add it again.</p>
                  {urlNotes}
                </Step>
                <Step n={2}><p>In Claude Code, run <Code>/mcp</Code> and authenticate <Code>{entry}</Code>.</p></Step>
              </>
            )
          : (
              <>
                <Step n={1}><p>{guide.open}</p></Step>
                <Step n={2}>
                  <p>{guide.paste}</p>
                  {url ? <CopyableCommand command={url} /> : missing}
                  {urlNotes}
                </Step>
              </>
            )}
        <Step n={3}>
          {signsInAt(info, at)
            ? <SignInStep watching={watching} busy={busy} expired={expired} onWatch={onMint} />
            : (
                <>
                  <p>On the Cloudfield page that opens, choose its scopes, paste this code if the page asks for one, and select <strong>Allow</strong>.</p>
                  <CodeStep code={code} busy={busy} expired={expired} onMint={onMint} />
                </>
              )}
        </Step>
        {entry && (
          <Step n={4}>
            <p>Once <Code>{entry}</Code> works, remove your old entry with <Code>claude mcp remove &lt;old name&gt;</Code>.</p>
          </Step>
        )}
      </ol>
      {!entry && !steps && <p className="text-muted">{guide.note}</p>}
    </div>
  )
}

const watchMs = 10 * 60_000

type Target = { kind: 'move' | 'reconnect'; replaces: Connector; at?: string; id?: string; known?: Set<string> }

// Keyed by identity: a code and the connector list belong to the member who
// was signed in when they were read. Rendered once live hydration has set it,
// so that first change does not remount a dialog or a move already started.
// A saved state, or the identity kept from before a refused hydration, may be
// replaced by the live one, so both wait too.
export function ConnectorsSection({ client }: { client: Api }) {
  const identity = useStore((s) => s.identityKey)
  const live = useStore((s) => s.hydrated && s.staleSince === null)
  if (!live) {
    return (
      <SettingsSection title="MCP connectors" id={CONNECTORS_SECTION_ID}>
        <SettingRow label="Connect an MCP client" help="Loading…" />
      </SettingsSection>
    )
  }
  return <Connectors key={identity} client={client} />
}

function Connectors({ client }: { client: Api }) {
  const servesEdge = useCapability().hasMethod('server.edge')
  const cli = useCommandName()
  const route = useStore((s) => s.route)
  const [connectors, setConnectors] = useKept<Connector[] | null>('connectors:list', null)
  const [info, setInfo] = useKept<ListInfo>('connectors:info', {})
  const [listError, setListError] = useState<Failure | null>(null)
  const [edge, setEdge] = useKept<ServerEdge | null>('connectors:edge', null)
  const [edgeError, setEdgeError] = useState<string | null>(null)
  const [app, setApp] = useState<App>('chatgpt')
  const [recovery, setRecovery] = useState<keyof typeof recoverySteps | null>(null)
  // Returning from the client can refresh the list before the member clicks Watch.
  const beforeRefresh = useRef<Connector[] | null>(null)
  const chatGPTTab = useRef<HTMLButtonElement>(null)
  const claudeTab = useRef<HTMLButtonElement>(null)
  // An attempt watches for a new connector of `app` at `into` until
  // `until`: a code's expiry, or 10 minutes when signing in replaces the
  // code. A move or reconnect, `id`, watches only for one of `replaces`'s
  // client, and revokes `replaces` once that one has called Cloudfield.
  const [attempt, setAttempt] = useState<{
    id: string
    code: ConnectorCode | null
    until: string
    app: App
    recoverCode: boolean
    known: Set<string>
    replaces?: Connector
    into?: string
    info: ListInfo
  } | null>(null)
  // The move or reconnect in progress, kept past an attempt's expiry until
  // its replacement calls Cloudfield or the member stops it, so a new code
  // or watch continues it. `at` is its URL when not the one shown; `id`
  // and `known` are its claim and baseline, kept so a retry still takes a
  // replacement that appeared before it.
  const [target, setTarget] = useState<Target | null>(null)
  const [pollError, setPollError] = useState<Failure | null>(null)
  const [expired, setExpired] = useState(false)
  const [connected, setConnected] = useState<Connector | null>(null)
  // A finished Claude Code move or reconnect leaves the old entry in Claude Code until the member removes it.
  const [removeOld, setRemoveOld] = useState(false)
  const [busy, setBusy] = useState(false)
  const [mintError, setMintError] = useState<Failure | null>(null)
  const [confirming, setConfirming] = useState<{ connector: Connector; action: 'reconnect' | 'move' | 'revoke' } | null>(null)
  const done = useRef<HTMLButtonElement>(null)
  // Bumped by Stop so a start still awaiting the server does not resume.
  const starts = useRef(0)

  const read = useCallback(() => client.connectorList().then((r) => {
    const { connectors: list, ...rest } = r
    setInfo(rest)
    return list
  }), [client, setInfo])
  const refresh = useCallback(() => read().then((next) => {
    setConnectors(next)
    setListError(null)
  }, (err: unknown) => setListError(failure(err))), [read, setConnectors])

  useClock()
  const now = Date.now()
  const elapsed = connectors?.some((c) => c.expires_at && Date.parse(c.expires_at) <= now)
  useEffect(() => {
    if (elapsed) {
      if (!attempt) beforeRefresh.current ??= connectors
      void refresh()
    }
  }, [elapsed, refresh])
  useEffect(() => {
    if (attempt) return
    const onFocus = () => {
      beforeRefresh.current ??= connectors
      void refresh()
    }
    window.addEventListener('focus', onFocus)
    return () => window.removeEventListener('focus', onFocus)
  }, [attempt, connectors, refresh])

  const loaded = connectors !== null || listError !== null
  useEffect(() => {
    if (loaded && route.params.section === CONNECTORS_SECTION_ID) document.getElementById(CONNECTORS_SECTION_ID)?.scrollIntoView({ block: 'start' })
  }, [route, loaded])

  useEffect(() => {
    let live = true
    read().then(
      (next) => live && setConnectors(next),
      (err: unknown) => live && setListError(failure(err)),
    )
    if (servesEdge) {
      client.serverEdge().then(
        (next) => live && setEdge(next),
        (err: unknown) => live && setEdgeError(errorSentence(err)),
      )
    }
    return () => {
      live = false
    }
  }, [client, read, servesEdge, setConnectors, setEdge])

  useEffect(() => {
    if (connected) done.current?.focus()
  }, [connected])

  useEffect(() => {
    if (!attempt) return
    let live = true
    let polling = false
    const settle = (next: Connector[], final: boolean) => {
      if (!live) return
      setPollError(null)
      const old = attempt.replaces
      const finish = () => {
        // The expiry read and a poll can both find it; only one settles.
        live = false
        setConnectors(next)
        setAttempt(null)
      }
      if (!old) {
        const added = next.find((c) => !attempt.known.has(c.id) && appOf(c) === attempt.app && (!attempt.recoverCode || isClaudeCode(c)) && (!c.resource || sameURL(attempt.info, c.resource, attempt.into)))
        if (added || final) finish()
        if (added) {
          setRecovery(null)
          setConnected(added)
        } else if (final) setExpired(true)
        return
      }
      // A replacement that called Cloudfield wins over one whose tokens may
      // never have arrived.
      const candidates = next.filter((c) => !attempt.known.has(c.id) && sameURL(attempt.info, c.resource, attempt.into) && sameClient(old, c))
      const noticed = [next.find((c) => c.id === old.id), ...candidates].find((c) => c?.notice)
      if (noticed) {
        finish()
        setTarget(null)
        // A new code still on its way must not restart the stopped move.
        starts.current++
        setPollError({ text: noticeStop(noticed, old), fix: <Link href={`${docs}/connectors.md#adding-a-connector-again-at-a-new-address`}>Adding a connector again</Link> })
        return
      }
      let added: Connector | undefined
      try {
        added = [...candidates.filter((c) => c.last_used_at), ...candidates.filter((c) => !c.last_used_at)].find((c) => claimMove(c.id, attempt.id, next))
      } catch (err) {
        finish()
        setTarget(null)
        setPollError({
          text: `This browser cannot record which connection replaces ${label(old)} (${errorSentence(err)}), so it was kept. Revoke it once the new connection works.`,
          fix: <Link href={`${docs}/connectors.md#move-a-connector-to-the-universal-url`}>Moving a connector</Link>,
        })
        return
      }
      if (!added) {
        if (final) {
          finish()
          setExpired(true)
          setPollError({
            text: `No new ${old.client_name} connection appeared at ${attempt.into}, so ${label(old)} was kept.`,
            fix: <Link href={`${docs}/connectors.md#move-a-connector-to-the-universal-url`}>Moving a connector</Link>,
          })
        }
        return
      }
      setConnectors(next)
      setConnected((prev) => (prev?.id === added.id ? prev : added))
      if (added.last_used_at) {
        finish()
        setTarget(null)
        setRemoveOld(isClaudeCode(old))
        client.connectorRevoke(old.id).then(
          () => setConnectors((list) => list && list.filter((c) => c.id !== old.id)),
          (err: unknown) => setPollError(failure(err)),
        )
      } else if (final) {
        finish()
        setPollError({
          text: `${label(added)} has not called Cloudfield yet, so ${label(old)} was not revoked. Revoke it once the new connection works.`,
          fix: <Link href={`${docs}/connectors.md#move-a-connector-to-the-universal-url`}>Moving a connector</Link>,
        })
      }
    }
    const fail = (err: unknown, final: boolean) => {
      if (!live) return
      setPollError(failure(err))
      if (final) {
        setAttempt(null)
        setExpired(true)
      }
    }
    // A connector authorized just before the code expires still shows.
    const expiry = setTimeout(() => {
      read().then((next) => settle(next, true), (err: unknown) => fail(err, true))
    }, Date.parse(attempt.until) - Date.now())
    const timer = setInterval(() => {
      if (polling) return
      polling = true
      read().then((next) => settle(next, false), (err: unknown) => fail(err, false)).finally(() => {
        polling = false
      })
    }, pollMs)
    return () => {
      live = false
      clearTimeout(expiry)
      clearInterval(timer)
    }
  }, [attempt, read, client])

  const start = async (forApp: App, next: Target | null = null) => {
    setMintError(null)
    setPollError(null)
    setConnected(null)
    setRemoveOld(false)
    setExpired(false)
    const run = ++starts.current
    const shown = next ? connectors : beforeRefresh.current ?? connectors
    const { connectors: fresh, ...rest } = await client.connectorList()
    if (run !== starts.current) return
    setInfo(rest)
    setConnectors(fresh)
    setListError(null)
    // A move goes to the universal URL; a reconnect stays where its
    // connector was added. At the server's own URL the page asks for a
    // code even when the universal URL takes the sign-in.
    const into = next?.kind === 'move' ? rest.universal_url : next?.replaces.resource ?? rest.url
    const at = into && into !== rest.url ? into : undefined
    const signIn = signsInAt(rest, at)
    // Signing in needs nothing from here, so it may be done already: what
    // the page showed before is what counts as already there.
    const known = next?.known ?? new Set((signIn && shown ? shown : fresh).map((c) => c.id))
    if (next) {
      const old = next.replaces
      const noticed = [fresh.find((c) => c.id === old.id), ...fresh.filter((c) => !known.has(c.id) && sameURL(rest, c.resource, into) && sameClient(old, c))]
        .find((c) => c?.notice)
      if (noticed) {
        setAttempt((a) => (next.id && a?.id === next.id ? null : a))
        setTarget(null)
        throw new Error(noticeStop(noticed, old))
      }
    }
    const code = signIn ? null : await client.connectorCode()
    if (run !== starts.current) return
    const id = next?.id ?? randomID('connector-move')
    beforeRefresh.current = null
    setApp(forApp)
    if (next) setRecovery(null)
    setTarget(next && { ...next, at, id, known })
    setAttempt({
      id,
      code,
      until: code?.expires_at ?? new Date(Date.now() + watchMs).toISOString(),
      app: forApp,
      recoverCode: !next && recovery === 'claudeCode',
      known,
      replaces: next?.replaces,
      into,
      info: rest,
    })
  }

  const mint = async () => {
    setBusy(true)
    try {
      await start(target ? appOf(target.replaces) : app, target)
    } catch (err) {
      setMintError(failure(err))
    } finally {
      setBusy(false)
    }
  }

  const stop = () => {
    starts.current++
    setAttempt(null)
    setTarget(null)
    setExpired(false)
  }

  // A connector on the server's own URL reconnects there, with a code.
  const signsIn = (c: Connector) => signsInAt(info, c.resource)
  const tooOld = listError?.old === true
  const noEdge = edge !== null && !edge.edge_url
  const edgeNote = edgeError && <p className="text-muted">The URL appears with the code. Reading the server's edge failed: {edgeError}</p>
  const offline = edge?.edge_url && !edge.connected
    ? <p className="text-muted">This server is not connected to its edge at {edge.edge_url}; an admin sees why with <Code>sudo cloudfield-server edge status</Code>.</p>
    : null

  const retired = info.url_retired || (!!info.url && connectors?.some((c) => c.resource === info.url && c.notice?.state === 'retired'))
  const canSetUp = !tooOld && !noEdge && !retired

  const signInAgain = (record: SignedOutConnector) => {
    stop()
    beforeRefresh.current = null
    setConnected(null)
    setPollError(null)
    setMintError(null)
    const forApp = appOf(record)
    const tab = forApp === 'chatgpt' ? chatGPTTab.current : claudeTab.current
    tab?.focus({ preventScroll: true })
    tab?.scrollIntoView({ block: 'start' })
    setApp(forApp)
    // Only Claude Code returns to a loopback address, with or without a port.
    setRecovery(/^(localhost|127\.0\.0\.1)(:\d+)?$/.test(record.redirect_host) ? 'claudeCode' : forApp)
  }

  const urgentRows: ReactNode[] = []
  const otherRows: ReactNode[] = []
  for (const c of connectors ?? []) {
    const deadline = Date.parse(c.expires_at ?? '')
    const expiring = c.notice?.state !== 'retired' && deadline > now && deadline - now <= warnBeforeMs
    const universal = atUniversal(info, c.resource)
    const movable = !c.notice && !!c.resource && !!info.universal_url && !universal && info.url === info.universal_url
    // The new address's own URL asks for a code even while the universal URL takes the sign-in.
    const asksCode = !!c.notice?.url && !!info.sign_in && !atUniversal(info, c.notice.url)
    const row = (
      <SettingRow
        key={c.id}
        label={label(c)}
        help={(
          <>
            <span className="block">{scopeList(c)}</span>
            {c.resource && <span className="block">{c.notice ? <>Added at <Code>{c.resource}</Code></> : universal ? 'Universal URL' : <>This server’s own URL, <Code>{c.resource}</Code></>}</span>}
            Added <RelativeTime at={c.created_at} />
            <span className="text-icon-faint"> / </span>{c.last_used_at ? <>last used <RelativeTime at={c.last_used_at} /></> : 'never used'}
          </>
        )}
        control={(
          <>
            {!c.notice && <Button size="sm" variant="ghost" aria-label={`Reconnect ${label(c)}`} disabled={busy || target !== null} onClick={() => setConfirming({ connector: c, action: 'reconnect' })}>Reconnect</Button>}
            <Button size="sm" variant="ghost" aria-label={`Revoke ${label(c)}`} disabled={busy} onClick={() => setConfirming({ connector: c, action: 'revoke' })}>Revoke</Button>
          </>
        )}
      >
        {expiring && (
          <Callout tone="warning" title={`MCP connector sign-in expires on ${calendarDate.format(deadline)}.`}>
            Ask {c.client_name} “What needs me in Cloudfield?” before then. Using this connection renews your sign-in and clears this warning.
            {' '}If you connected this app again, revoke the old connection.
          </Callout>
        )}
        {movable && <Button size="sm" variant="secondary" className="self-start" aria-label={`Move ${label(c)} to the universal URL`} disabled={busy || target !== null} onClick={() => setConfirming({ connector: c, action: 'move' })}>Move to the universal URL</Button>}
        {c.notice?.state === 'retiring' && (
          <Callout tone="warning" title={`This address is retiring${c.notice.date ? ` on ${c.notice.date}` : ''}`}>
            {c.notice.url
              ? (
                  <div className="flex min-w-0 flex-col gap-1.5">
                    <p>Add it again in {c.client_name} at this URL and check that it works, then remove the old connector in {c.client_name} and select <strong>Revoke</strong> on this row.{asksCode && <> Its page asks for a code; run <Code className="whitespace-nowrap">{cli} mcp code</Code> to get one.</>} Its consent page is where you choose its scopes.</p>
                    <CopyableCommand command={c.notice.url} />
                  </div>
                )
              : <p>It keeps working until the address is retired. Ask this server’s admin where to add it again.</p>}
          </Callout>
        )}
        {c.notice?.state === 'retired' && (
          <Callout tone="failed" title="This address is retired">
            {c.notice.url
              ? (
                  <div className="flex min-w-0 flex-col gap-1.5">
                    <p>This connector no longer works. Add it again in {c.client_name} at this URL, then remove the old connector in {c.client_name} and select <strong>Revoke</strong> on this row.{asksCode && <> Its page asks for a code; run <Code className="whitespace-nowrap">{cli} mcp code</Code> to get one.</>} Its consent page is where you choose its scopes.</p>
                    <CopyableCommand command={c.notice.url} />
                  </div>
                )
              : <p>This connector no longer works. Revoke it, and remove the old connector in {c.client_name}.</p>}
          </Callout>
        )}
      </SettingRow>
    )
    if (c.notice || expiring) urgentRows.push(row)
    else otherRows.push(row)
  }

  return (
    <SettingsSection title="MCP connectors" id={CONNECTORS_SECTION_ID}>
      {info.signed_out?.map((record) => (
        <SignedOutRow
          key={record.id}
          record={record}
          disabled={busy || target !== null}
          onSignIn={canSetUp ? () => signInAgain(record) : undefined}
          onDismiss={async () => {
            await client.connectorDismiss(record.id)
            setInfo((current) => ({ ...current, signed_out: current.signed_out?.filter((c) => c.id !== record.id) }))
          }}
        />
      ))}
      {urgentRows}
      <SettingRow
        label="Connect an MCP client"
        help={<>The client acts as you with the permissions you choose. Cloudfield currently supports ChatGPT, Claude and <Link href={`${docs}/connectors.md#claude-code`}>Claude Code</Link>. <Link href={`${docs}/connectors.md`}>Connector guide</Link></>}
      >
        {listError && <FailureCallout failure={listError} />}
        {!tooOld && noEdge && (
          <Callout tone="neutral" className="text-ui-sm">
            This server has no edge, so remote MCP connectors cannot reach it. An admin can enable one: <Link href={`${docs}/edge.md#turning-it-on`}>Edge guide</Link>.
          </Callout>
        )}
        {retired && <Callout tone="failed">The connector address is retired. Ask this server’s admin where to add Cloudfield again.</Callout>}
        {canSetUp && (
          <Tabs value={app} onValueChange={(next) => {
            beforeRefresh.current = null
            setRecovery(null)
            setApp(next as App)
          }} activationMode="automatic" className="flex min-w-0 flex-col gap-3 text-ui-sm">
            <TabsList look="segmented" aria-label="App" className="self-start">
              <TabsTrigger value="chatgpt" ref={chatGPTTab}><OpenAI aria-hidden />ChatGPT</TabsTrigger>
              <TabsTrigger value="claude" ref={claudeTab}><Claude aria-hidden className="text-agent-claude" />Claude</TabsTrigger>
            </TabsList>
            {(['chatgpt', 'claude'] as const).map((value) => (
              <TabsContent key={value} value={value}>
                <Setup app={value} entry={value === 'claude' && target && isClaudeCode(target.replaces) ? `cloudfield-${target.replaces.id}` : undefined} recovery={recovery} info={info} edgeNote={edgeNote} code={attempt?.code ?? null} at={target?.at} watching={attempt !== null} busy={busy} expired={expired} onMint={() => void mint()} />
              </TabsContent>
            ))}
            {offline}
          </Tabs>
        )}
        <div role="status" className="flex min-w-0 flex-col gap-2 text-ui-sm empty:hidden">
          {attempt && (
            <p className="flex items-center gap-1.5 text-muted">
              <Spinner />
              {attempt.replaces && connected
                ? `Waiting for ${label(connected)} to call Cloudfield, then revoking ${label(attempt.replaces)}…`
                : `Waiting for ${attempt.app === 'chatgpt' ? 'ChatGPT' : attempt.recoverCode || isClaudeCode(attempt.replaces) ? 'Claude Code' : 'Claude'} to connect…`}
            </p>
          )}
          {target && (
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-muted">
              <span>
                {target.kind === 'move' ? 'Moving' : 'Reconnecting'} {label(target.replaces)}
                {attempt ? '' : `: ${signsInAt(info, target.at) ? 'watch for the connection' : 'get a new code'} to continue`}. It is revoked only once its replacement calls Cloudfield; another move or reconnect waits until this one ends.
              </span>
              <Button size="sm" variant="ghost" onClick={stop}>Stop</Button>
            </div>
          )}
          {connected && (
            <Callout
              tone="done"
              title={`${label(connected)} connected`}
              actions={(
                <Button
                  ref={done}
                  size="sm"
                  variant="secondary"
                  onClick={() => {
                    setConnected(null)
                    setRemoveOld(false)
                  }}
                >
                  Done
                </Button>
              )}
            >
              With {scopeList(connected)}. Ask it “What needs me in Cloudfield?”
              {removeOld && <> Then remove your old entry with <Code>claude mcp remove &lt;old name&gt;</Code>.</>}
            </Callout>
          )}
        </div>
        {pollError && <FailureCallout failure={pollError} />}
        {mintError && <FailureCallout failure={mintError} />}
      </SettingRow>
      <SettingRow
        label="What a connector may do"
        help="You pick scopes when you connect. Reconnect to change them."
      >
        <dl className="flex min-w-0 flex-col gap-2 text-ui-sm">
          {scopes.map(([name, text]) => (
            <div key={name} className="flex min-w-0 flex-col">
              <dt className="font-medium text-text">{name}</dt>
              <dd className="text-muted">{text}</dd>
            </div>
          ))}
        </dl>
      </SettingRow>
      {connectors?.length === 0 && !info.signed_out?.length && !noEdge && (
        <SettingRow label="No MCP connectors yet" help="Your connection appears here once you select Allow on the Cloudfield page." />
      )}
      {otherRows}
      {confirming?.action === 'move' && (
        <Confirm
          title={`Move ${label(confirming.connector)} to the universal URL?`}
          description={`Add Cloudfield again in ${confirming.connector.client_name} with ${info.universal_url}${info.sign_in ? ' and sign in' : ' and paste the code'}. Once the new connection calls Cloudfield, this connector is revoked; remove the old connector in ${confirming.connector.client_name} too.`}
          action="Move"
          pending="Starting…"
          onConfirm={async () => {
            setBusy(true)
            try {
              await start(appOf(confirming.connector), { kind: 'move', replaces: confirming.connector })
            } finally {
              setBusy(false)
            }
          }}
          onDone={() => {}}
          onClose={() => setConfirming(null)}
        />
      )}
      {confirming && confirming.action !== 'move' && (confirming.action === 'reconnect' ? (
        <Confirm
          title={`Reconnect ${label(confirming.connector)}?`}
          description={`${signsIn(confirming.connector) ? 'Connect it again' : 'This gets a new code. Connect it again'} in ${confirming.connector.client_name}${signsIn(confirming.connector) ? ' and sign in' : ' and paste the code'}; you can choose other scopes. Once the new connection calls Cloudfield, this connector is revoked.`}
          action="Reconnect"
          pending="Reconnecting…"
          onConfirm={async () => {
            setBusy(true)
            try {
              await start(appOf(confirming.connector), { kind: 'reconnect', replaces: confirming.connector })
            } finally {
              setBusy(false)
            }
          }}
          onDone={() => {}}
          onClose={() => setConfirming(null)}
        />
      ) : (
        <Confirm
          title={`Revoke ${label(confirming.connector)}?`}
          description={confirming.connector.notice?.state === 'retired'
            ? `Its address is retired, so its calls already fail there. Removing it in ${confirming.connector.client_name} does not revoke it here.`
            : `Its next call fails, and ${confirming.connector.client_name} asks you to connect again${signsIn(confirming.connector) ? '' : ' with a new code'}. Removing it in ${confirming.connector.client_name} does not revoke it here.`}
          tone="danger"
          action="Revoke"
          pending="Revoking…"
          onConfirm={async () => {
            await client.connectorRevoke(confirming.connector.id)
            setConnectors((list) => list && list.filter((c) => c.id !== confirming.connector.id))
          }}
          onDone={() => {
            toast.success(`${label(confirming.connector)} revoked`)
            void refresh()
          }}
          onClose={() => setConfirming(null)}
        />
      ))}
    </SettingsSection>
  )
}
