// The local gateway runs the edge device flow and keeps the device token;
// this screen never sees it.

import { type Dispatch, type ReactNode, type SetStateAction, useCallback, useEffect, useId, useRef, useState } from 'react'
import { toast } from 'sonner'
import { CopyableCommand } from '@/components/copyable-command'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Radio, RadioGroup } from '@/components/ui/radio'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { StatusDot } from '@/components/ui/status-dot'
import { ApiError, type Api } from '@/lib/api'
import { parseClaim, parseJoin } from '@/lib/claim-link'
import { edgeHost, message, providerName } from '@/lib/format'
import { isApprovalCode, shellQuote } from '@/lib/shell'
import type { EdgeAccount, EdgeLinkResult, EdgeLogin, EdgeStatus, EdgeStatusNotice, EdgeRefusal, EdgeServer } from '@/lib/types'
import type { HandedLink } from '@/lib/url-state'
import { useStore } from '@/store'
import { useCommandName } from '@/store/hooks'
import type { Capability } from '@/lib/capability'

const pollMs = 2000

type Phase =
  | { name: 'checking' }
  | { name: 'signed-out' }
  | { name: 'waiting'; login: EdgeLogin }
  | { name: 'signed-in'; edges: SignedInEdge[]; chosen: string | null }

type SignedInEdge = { edge: string; account: EdgeAccount }

// Pre-wrapped: a server's refusal lists the commands that fix it, one per line.
function ErrorLine({ children }: { children: string }) {
  return <Callout tone="failed" role="alert" className="self-stretch whitespace-pre-wrap">{children}</Callout>
}

type SignIn = {
  phase: Phase
  setPhase: Dispatch<SetStateAction<Phase>>
  error: string | null
  starting: boolean
  signIn: () => Promise<void>
}

/** The edges edge.status reports this machine signed in to, only `edge`
 * when the sign-in is for it; null when there is none. */
function signedInPhase(status: EdgeStatus, edge: string | undefined, chosen?: string): Phase | null {
  const edges = status.edges.flatMap((e) => (e.account && (!edge || e.edge === edge) ? [{ edge: e.edge, account: e.account }] : []))
  if (edges.length === 0) return null
  return { name: 'signed-in', edges, chosen: chosen ?? (edges.length === 1 ? edges[0].edge : null) }
}

/** edge as the gateway spells an edge's relay origin, as edgeproto.Origin
 * does: scheme and host in lower case, no trailing slash, an explicit port
 * kept. Anything else is returned unchanged. */
function edgeOrigin(edge: string): string {
  const m = /^(https?):\/\/([^/?#@\s]+)\/?$/i.exec(edge)
  return m ? `${m[1].toLowerCase()}://${m[2].toLowerCase()}` : edge
}

/** edge.status with each edge's retiring notice, for the screen that shows
 * them. It is asked while that screen is visible on a sign-in, on becoming
 * so and again when the window gets focus; the latest request wins, a failed
 * one keeps the last answer, and hiding the screen drops the requests in
 * flight. The last answer lasts as long as the sign-in. */
function useEdgeNotices(client: Api, signedIn: boolean, visible: boolean): EdgeStatus | null {
  const [status, setStatus] = useState<EdgeStatus | null>(null)
  useEffect(() => {
    if (!signedIn) return
    return () => setStatus(null)
  }, [signedIn])
  useEffect(() => {
    if (!signedIn || !visible) return
    let latest = 0
    let live = true
    const ask = () => {
      const n = ++latest
      client.localEdgeStatus(true).then(
        (answer) => {
          if (live && n === latest) setStatus(answer)
        },
        () => {},
      )
    }
    ask()
    window.addEventListener('focus', ask)
    return () => {
      live = false
      window.removeEventListener('focus', ask)
    }
  }, [client, signedIn, visible])
  return signedIn ? status : null
}

/** The gateway's edge sign-in as edge.status reports it, started here and
 * polled until it ends. With `edge`, only that edge counts. */
function useEdgeSignIn(client: Api, edge?: string): SignIn {
  const [phase, setPhase] = useState<Phase>({ name: 'checking' })
  const [error, setError] = useState<string | null>(null)
  const [starting, setStarting] = useState(false)

  useEffect(() => {
    let ignore = false
    setPhase({ name: 'checking' })
    setError(null)
    void (async () => {
      try {
        const status = await client.localEdgeStatus()
        if (ignore) return
        const login = !edge || status.login?.edge === edge ? status.login : undefined
        if (login?.state === 'pending') {
          setPhase({ name: 'waiting', login })
          return
        }
        if (login?.state === 'failed' && login.error) setError(login.error)
        const signedIn = signedInPhase(status, edge)
        if (signedIn) {
          setPhase(signedIn)
          return
        }
        const unreadable = status.edges.find((e) => (!edge || e.edge === edge) && e.error)?.error
        if (unreadable) setError(unreadable)
        setPhase({ name: 'signed-out' })
      } catch (err) {
        if (ignore) return
        setError(message(err))
        setPhase({ name: 'signed-out' })
      }
    })()
    return () => {
      ignore = true
    }
  }, [client, edge])

  const waitingEdge = phase.name === 'waiting' ? phase.login.edge : null
  const waitingCode = phase.name === 'waiting' ? phase.login.user_code : null
  useEffect(() => {
    if (!waitingEdge) return
    let live = true
    let timer: ReturnType<typeof setTimeout>
    const poll = () => {
      timer = setTimeout(() => {
        client.localEdgeStatus().then(
          (status) => {
            if (!live) return
            const login = status.login
            if (login?.edge !== waitingEdge || login.user_code !== waitingCode) {
              setError('Sign-in was replaced by another window. Try again.')
              setPhase({ name: 'signed-out' })
            } else if (login.state === 'signed_in' && login.account) {
              // Matched on the gateway's own spelling of the edge, not a
              // handed claim's; an answer without its entry yet is polled again.
              const next = signedInPhase(status, edge === undefined ? undefined : login.edge, login.edge)
              if (!next || !status.edges.some((e) => e.edge === login.edge && e.account)) {
                poll()
                return
              }
              setError(null)
              setPhase(next)
            } else if (login.state === 'failed') {
              setError(login.error ?? 'sign in failed')
              setPhase({ name: 'signed-out' })
            } else {
              poll()
            }
          },
          (err: unknown) => {
            if (!live) return
            // The gateway is local; keep waiting, and say what it answered.
            setError(message(err))
            poll()
          },
        )
      }, pollMs)
    }
    poll()
    return () => {
      live = false
      clearTimeout(timer)
    }
  }, [client, edge, waitingEdge, waitingCode])

  const signIn = async () => {
    setStarting(true)
    setError(null)
    // Opened before the await so it is not blocked as a popup. The desktop
    // shell refuses blank windows and opens the address in the system browser.
    const popup = window.open('about:blank', '_blank')
    if (popup) popup.opener = null
    try {
      const login = await client.localEdgeLogin(edge)
      if (popup) popup.location.replace(login.verification_uri)
      else window.open(login.verification_uri, '_blank', 'noopener,noreferrer')
      setPhase({ name: 'waiting', login })
    } catch (err) {
      popup?.close()
      setError(message(err))
    } finally {
      setStarting(false)
    }
  }

  return { phase, setPhase, error, starting, signIn }
}

function SignInProgress({ signIn: { phase, error, starting, signIn } }: { signIn: SignIn }) {
  return (
    <>
      {error && <ErrorLine>{error}</ErrorLine>}
      {phase.name === 'signed-out' && (
        <Button size="sm" disabled={starting} onClick={() => void signIn()}>
          {starting ? 'Signing in…' : 'Sign in with GitHub'}
        </Button>
      )}
      {phase.name === 'waiting' && (
        <div className="flex min-w-0 flex-col gap-2">
          <p>
            Open{' '}
            <a
              href={phase.login.verification_uri}
              target="_blank"
              rel="noopener noreferrer"
              className="break-all font-code text-accent underline underline-offset-2"
            >
              {phase.login.verification_uri}
            </a>{' '}
            and confirm this code:
          </p>
          <p className="font-code text-title tracking-wider select-all">
            {phase.login.user_code}
          </p>
          {edgeHost(phase.login.signin_origin) !== edgeHost(phase.login.edge) && (
            <p className="text-muted">
              <span className="font-code">{edgeHost(phase.login.signin_origin)}</span> signs you in
              for the edge <span className="font-code">{edgeHost(phase.login.edge)}</span>.
            </p>
          )}
          <p role="status" className="text-muted">
            Waiting for you to confirm the code in the browser…
          </p>
        </div>
      )}
    </>
  )
}

export function LinkBeforeSignIn({ onHand }: { onHand: (link: HandedLink) => void }) {
  const [text, setText] = useState('')
  const [error, setError] = useState<string | null>(null)
  return (
    <form
      className="flex min-w-0 max-w-sm flex-col items-start gap-2"
      onSubmit={(e) => {
        e.preventDefault()
        const link = text.trim()
        if (parseJoin(link)) onHand({ kind: 'join', link })
        else if (parseClaim(link)) onHand({ kind: 'claim', link })
        else setError('That is not an invitation or claim link.')
      }}
    >
      <FormField
        className="self-stretch"
        label="Have an invitation or claim link?"
        error={error ?? undefined}
      >
        <Input className="font-code" autoComplete="off" value={text} onChange={(e) => { setText(e.target.value); setError(null) }} />
      </FormField>
      <Button type="submit" size="sm" variant="secondary" disabled={!text.trim()}>
        Open link
      </Button>
    </form>
  )
}

export function EdgeSignIn({
  client,
  claim,
  onHand,
  onLinked,
  onSignedOut,
  visible,
}: {
  client: Api
  /** A claim link handed to the dashboard, filled into the claim form. The
   * edge it names is the only one signed in to. */
  claim?: string
  /** Whether the person sees this screen; it stays mounted while hidden so
   * a sign-in in flight keeps going. Becoming visible counts as entering. */
  visible: boolean
  /** Called with a join link, or a claim link naming another edge, pasted
   * into the claim form. */
  onHand: (link: HandedLink) => void
  onLinked: (result: EdgeLinkResult) => void
  onSignedOut: (signedOut: boolean) => void
}) {
  const handed = claim === undefined ? undefined : parseClaim(claim)?.edge
  const claimEdge = handed === undefined ? undefined : edgeOrigin(handed)
  const signIn = useEdgeSignIn(client, claimEdge)
  const { phase, setPhase } = signIn
  const notices = useEdgeNotices(client, phase.name === 'signed-in', visible)
  // Each notices answer also says which edges are signed in now: the choice
  // follows it, keeps the chosen edge while it is there, and falls back as
  // on entering when it is not. The replacement a notice names is never
  // chosen for the person.
  useEffect(() => {
    if (!notices) return
    setPhase((p) => {
      if (p.name !== 'signed-in') return p
      const next = signedInPhase(notices, claimEdge)
      if (!next || next.name !== 'signed-in') return { name: 'signed-out' }
      return p.chosen !== null && next.edges.some((e) => e.edge === p.chosen) ? { ...next, chosen: p.chosen } : next
    })
  }, [notices, claimEdge, setPhase])
  const picked = phase.name === 'signed-in' ? phase.edges.find((e) => e.edge === phase.chosen) : undefined
  const signedOut = phase.name === 'signed-out'
  useEffect(() => {
    onSignedOut(signedOut)
    return () => onSignedOut(false)
  }, [signedOut, onSignedOut])

  return (
    <section aria-label="Sign in" className="flex min-w-0 flex-col items-start gap-3 text-ui">
      {phase.name !== 'signed-in' && (
        <p className="text-text">
          {claim !== undefined ? (
            <>
              Claim link received. Sign in{claimEdge && <> to <span className="font-code">{linkHost(claimEdge)}</span></>} with
              GitHub to claim the server.
            </>
          ) : (
            <>
              This computer and the server both connect out to Cloudfield&apos;s relay, the edge, so neither needs an open
              port. Sign in with GitHub to see the servers your account reaches.
            </>
          )}
        </p>
      )}
      <SignInProgress signIn={signIn} />
      {phase.name === 'signed-in' && (
        <EdgeChoice
          edges={phase.edges}
          chosen={phase.chosen}
          notices={notices}
          onChoose={(edge) => setPhase({ ...phase, chosen: edge })}
        />
      )}
      {phase.name === 'signed-in' &&
        phase.edges.map((e) => e.edge !== picked?.edge && retiringNotice(e.edge, notices))}
      {picked && (
        <ServerPicker
          key={`${picked.edge} ${picked.account.id} ${claim ?? ''}`}
          client={client}
          edge={picked.edge}
          account={picked.account}
          notice={retiringNotice(picked.edge, notices)}
          retired={notices?.edges.find((e) => e.edge === picked.edge)?.retiring?.state === 'retired'}
          claim={claim}
          onHand={onHand}
          onLinked={onLinked}
        />
      )}
    </section>
  )
}

const joinRetryMs = 5000

/** A join link handed to the dashboard. Without the gateway's edge.join, as
 * on a dashboard served over a tailnet, it shows the command instead. */
export function JoinLink({
  client,
  caps,
  link,
  onLinked,
}: {
  client: Api
  caps: Capability
  link: string
  onLinked: (result: EdgeLinkResult) => void
}) {
  const join = parseJoin(link)
  if (!join) return <ErrorLine>{`${link} is not a join link`}</ErrorLine>
  if (!caps.hasLocal('edge.join')) {
    // The https form: cmd.exe splits an aether://join link at & through cloudfield.cmd.
    const https = `${join.edge}/join/${join.server}/${join.invitation}${new URL(link.trim()).hash}`
    return <LinkByCommand link={link} command={`cloudfield link ${shellQuote(https)}`} />
  }
  return <JoinPanel client={client} link={link} join={join} onLinked={onLinked} />
}

export function LinkByCommand({ link, command }: { link: string; command: string }) {
  return (
    <section aria-label="Link from a terminal" className="flex min-w-0 flex-col gap-2 text-ui">
      <p>This dashboard cannot link a server itself. Open this link in the Cloudfield desktop app:</p>
      <p className="break-all font-code select-all">{link}</p>
      <p>or run on the computer to link:</p>
      <CopyableCommand command={command} />
    </section>
  )
}

function JoinPanel({
  client,
  link,
  join,
  onLinked,
}: {
  client: Api
  link: string
  join: { edge: string; server: string }
  onLinked: (result: EdgeLinkResult) => void
}) {
  const signIn = useEdgeSignIn(client, join.edge)
  const { phase, setPhase } = signIn
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [pending, setPending] = useState<{ refusal: EdgeRefusal; text: string } | null>(null)
  const [resign, setResign] = useState<string | null>(null)
  const live = useRef(true)
  const retry = useRef<ReturnType<typeof setTimeout>>(undefined)

  useEffect(() => {
    live.current = true
    return () => {
      live.current = false
      clearTimeout(retry.current)
    }
  }, [])

  useEffect(() => {
    if (phase.name === 'waiting') setResign(null)
  }, [phase.name])

  const attempt = async () => {
    setBusy(true)
    setError(null)
    setResign(null)
    try {
      const result = await client.localEdgeJoin(link)
      if (result.remote_error) toast.error(result.remote_error)
      // The gateway now serves the joined server, so the dashboard follows
      // it even after this panel is gone.
      if (live.current) onLinked(result)
      else useStore.getState().reconnect()
    } catch (err) {
      if (!live.current) return
      const refusal = err instanceof ApiError ? err.data?.refusal : undefined
      if (refusal?.kind === 'device-pending') {
        setPending({ refusal, text: message(err) })
        retry.current = setTimeout(() => void attempt(), joinRetryMs)
        return
      }
      setPending(null)
      if (refusal?.kind === 'join-wrong' && refusal.user && refusal.account) setResign('Sign in with another account')
      if (refusal?.kind === 'identity-stale') setResign('Sign in again')
      if (refusal?.kind === 'not-signed-in' || refusal?.kind === 'token-revoked') setPhase({ name: 'signed-out' })
      setError(message(err))
    } finally {
      if (live.current) setBusy(false)
    }
  }

  const account = phase.name === 'signed-in' ? phase.edges[0]?.account : undefined

  if (pending) {
    return (
      <section aria-label="Join" role="status" className="flex min-w-0 flex-col gap-2 text-ui">
        {isApprovalCode(pending.refusal.approval_code) ? (
          <p className="whitespace-pre-wrap">{pending.text}</p>
        ) : (
          <>
            <p className="font-medium">
              Waiting for an admin of {pending.refusal.server ?? join.server} to approve this device
            </p>
            <dl className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-ui-sm">
              <dt className="text-muted">Device</dt>
              <dd className="min-w-0 break-all">{pending.refusal.device}</dd>
              <dt className="text-muted">Device key</dt>
              <dd className="min-w-0 break-all font-code">{pending.refusal.fingerprint}</dd>
            </dl>
          </>
        )}
        <p className="text-muted">This page asks again every {joinRetryMs / 1000} seconds.</p>
      </section>
    )
  }

  return (
    <section aria-label="Join" className="flex min-w-0 flex-col items-start gap-3 text-ui">
      <p className="font-medium">
        You are invited to the server <span className="font-code">{join.server}</span>.
      </p>
      {error && <ErrorLine>{error}</ErrorLine>}
      {account && resign ? (
        <>
          <SignInProgress signIn={signIn} />
          <Button size="sm" disabled={signIn.starting} onClick={() => void signIn.signIn()}>
            {signIn.starting ? 'Signing in…' : resign}
          </Button>
        </>
      ) : account ? (
        <>
          <p>
            This device is signed in to <span className="font-code">{edgeHost(join.edge)}</span> as{' '}
            <span className="font-medium">{accountName(account)}</span>. The server admits only the account the
            invitation names.
          </p>
          <Button size="sm" disabled={busy} onClick={() => void attempt()}>
            {busy ? 'Joining…' : 'Join'}
          </Button>
        </>
      ) : (
        phase.name !== 'checking' && (
          <>
            <p>
              Sign in to <span className="font-code">{edgeHost(join.edge)}</span> with the GitHub account your admin
              invited.
            </p>
            <SignInProgress signIn={signIn} />
          </>
        )
      )}
    </section>
  )
}

/** edge's notice and whether this machine is signed in at its replacement,
 * both from the one answer notices. */
function retiringNotice(edge: string, notices: EdgeStatus | null) {
  const notice = notices?.edges.find((e) => e.edge === edge)?.retiring
  if (!notice) return null
  // Tokens are per exact origin: another spelling is another sign-in.
  const signedInThere = notices!.edges.some((o) => o.edge === notice.replacement && o.account)
  return <RetiringNotice key={edge} edge={edge} notice={notice} signedInThere={signedInThere} />
}

/** What an edge address says of itself, as text: nothing authenticates
 * it, so nothing here fills in or signs in at the address it names. */
export function RetiringNotice({ edge, notice, signedInThere }: { edge: string; notice: EdgeStatusNotice; signedInThere: boolean }) {
  const cli = useCommandName()
  return (
    <Callout
      tone={notice.state === 'retired' ? 'failed' : 'needs-you'}
      className="self-stretch"
      title={
        <>
          <span className="font-code">{edgeHost(edge)}</span> says it{' '}
          {notice.state === 'retired' ? 'is retired' : 'is retiring'}
          {notice.state === 'retiring' && notice.date && (
            <>
              {' '}on <span className="whitespace-nowrap">{notice.date}</span>
            </>
          )}{' '}
          and that its new address is <span className="break-words font-code">{notice.replacement}</span>.
        </>
      }
    >
      <p className="text-muted">
        {signedInThere ? (
          <>
            You are already signed in at <span className="font-code">{notice.replacement}</span>.
          </>
        ) : (
          <>
            Confirm that address with whoever runs the edge before you sign in there. Then run{' '}
            <span className="whitespace-nowrap font-code">{cli} login --edge &lt;new address&gt;</span>.
          </>
        )}
      </p>
    </Callout>
  )
}

function accountName(account: EdgeAccount): string {
  const name = account.login ?? account.email ?? account.name ?? account.subject
  const provider = providerName[account.provider] ?? account.provider
  return `${name} (${provider})`
}

function EdgeChoice({
  edges,
  chosen,
  notices,
  onChoose,
}: {
  edges: SignedInEdge[]
  chosen: string | null
  /** The latest notices answer, to mark an edge that says it is leaving. */
  notices: EdgeStatus | null
  onChoose: (edge: string) => void
}) {
  const id = useId()
  if (edges.length < 2) return null
  return (
    <fieldset className="flex min-w-0 flex-col gap-1.5">
      <legend id={id} className="mb-1.5">
        You are signed in to {edges.length} edges. Link through:
      </legend>
      <RadioGroup aria-labelledby={id} value={chosen ?? ''} onValueChange={onChoose} className="gap-0">
        {edges.map((e, i) => {
          const state = notices?.edges.find((n) => n.edge === e.edge)?.retiring?.state
          return (
            <label key={e.edge} htmlFor={`${id}-${i}`} className="flex min-h-7 min-w-0 cursor-pointer items-center gap-2 coarse:min-h-11">
              <Radio id={`${id}-${i}`} value={e.edge} />
              <span className="min-w-0 [overflow-wrap:anywhere]">
                <span className="font-code">{edgeHost(e.edge)}</span> as {accountName(e.account)}
                {state && <span className="whitespace-nowrap text-muted"> · says it is {state}</span>}
              </span>
            </label>
          )
        })}
      </RadioGroup>
    </fieldset>
  )
}

const policyLine: Record<EdgeServer['access_policy'], string> = {
  account: 'signing in is enough',
  'approved-devices': 'a new device waits for approval',
}

function ServerPicker({
  client,
  edge,
  account,
  notice,
  retired,
  claim,
  onHand,
  onLinked,
}: {
  client: Api
  edge: string
  account: EdgeAccount
  /** The signed-in edge's retiring notice, shown under the line that names it. */
  notice: ReactNode
  /** The edge address is retired: its refusals do not change on a retry,
   * and a server list it gave before is stale. */
  retired: boolean
  claim?: string
  onHand: (link: HandedLink) => void
  onLinked: (result: EdgeLinkResult) => void
}) {
  const [servers, setServers] = useState<EdgeServer[] | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [code, setCode] = useState(claim ?? '')
  const [serverID, setServerID] = useState('')
  const [confirming, setConfirming] = useState<EdgeServer | null>(null)

  const load = useCallback(async () => {
    setError(null)
    try {
      setServers((await client.localEdgeServers(edge)).servers)
    } catch (err) {
      setError(message(err))
    }
  }, [client, edge])

  useEffect(() => {
    void load()
  }, [load])

  const link = async (run: () => Promise<EdgeLinkResult>) => {
    setBusy(true)
    setError(null)
    try {
      const result = await run()
      if (result.remote_error) toast.error(result.remote_error)
      onLinked(result)
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }

  const claimForm = (
    <form
      aria-label="Add a server"
      className="flex min-w-0 max-w-sm flex-col items-start gap-2"
      onSubmit={(e) => {
        e.preventDefault()
        if (parseJoin(code)) {
          onHand({ kind: 'join', link: code.trim() })
          return
        }
        const claim = parseClaim(code)
        if (claim?.edge && !sameEdge(claim.edge, edge)) {
          onHand({ kind: 'claim', link: code.trim() })
          return
        }
        void link(() => client.localEdgeClaim(claim?.code ?? code.trim(), edge))
      }}
    >
      <FormField
        className="self-stretch"
        label="Claim or invite link"
        help={<>The claim link <span className="font-code">cloudfield-server setup</span> printed, valid for 30 minutes (<span className="font-code">sudo aether-server edge claim-code</span> prints a new one), or an invite link from an admin. Claiming makes {accountName(account)} the server&apos;s admin.</>}
      >
        <Input className="font-code" autoComplete="off" value={code} disabled={busy} onChange={(e) => setCode(e.target.value)} />
      </FormField>
      <Button type="submit" size="sm" disabled={busy || !code.trim()}>
        {busy ? 'Claiming…' : 'Claim and link'}
      </Button>
    </form>
  )

  return (
    <div className="flex min-w-0 flex-col gap-3 self-stretch">
      <p>
        Signed in to <span className="font-code">{edgeHost(edge)}</span> as{' '}
        <span className="font-medium">{accountName(account)}</span>.
      </p>
      {retired && notice}
      {error && (
        <div className="flex min-w-0 flex-col items-start gap-2">
          <ErrorLine>{error}</ErrorLine>
          {servers === null && !retired && (
            <Button size="sm" variant="secondary" onClick={() => void load()}>
              Retry
            </Button>
          )}
        </div>
      )}
      {!retired && notice}
      {!retired && servers?.length === 0 && (
        <p className="text-muted">
          Your account reaches no servers yet. Paste the claim link <span className="font-code">cloudfield-server setup</span>{' '}
          printed, or the invite link an admin sent {account.login ?? account.email ?? 'your account'}.
        </p>
      )}
      {!retired && servers && servers.length > 0 && (
        <InsetList aria-label="Your servers">
          {servers.map((server) => (
            <InsetListItem key={server.id}>
              <StatusDot tone={server.online ? 'done' : 'neutral'} />
              <span className="flex min-w-0 flex-1 flex-col">
                <span className="truncate font-medium">{server.name}</span>
                <span className="truncate text-ui-sm text-muted">
                  {server.online ? 'Online' : 'Offline'} · {server.role} · {policyLine[server.access_policy]}
                </span>
              </span>
              <Button
                size="sm"
                variant="secondary"
                disabled={busy}
                aria-label={`Link ${server.name}`}
                onClick={() => setConfirming(server)}
              >
                Link
              </Button>
            </InsetListItem>
          ))}
        </InsetList>
      )}
      {!retired && confirming && (
        <ConfirmPin
          key={confirming.id}
          client={client}
          edge={edge}
          server={confirming}
          busy={busy}
          onCancel={() => setConfirming(null)}
          onConfirm={() =>
            void link(async () => ({
              ...(await client.localEdgeLink(confirming.id, edge)),
              server_name: confirming.name,
            }))
          }
        />
      )}
      {!retired && claimForm}
      {!retired && (
        <Collapsible>
          <CollapsibleTrigger>Other ways to link</CollapsibleTrigger>
          <CollapsibleContent className="flex flex-col gap-4 pt-2 pl-5">
            <form
              aria-label="Link by server id"
              className="flex min-w-0 max-w-sm flex-col items-start gap-2"
              onSubmit={(e) => {
                e.preventDefault()
                void link(() => client.localEdgeLink(serverID.trim(), edge))
              }}
            >
              <FormField
                className="self-stretch"
                label="Server id from your admin"
                help={<>The admin reads it from <span className="font-code">aether-server edge status</span>. The link accepts only the server this id names.</>}
              >
                <Input className="font-code" autoComplete="off" value={serverID} disabled={busy} onChange={(e) => setServerID(e.target.value)} />
              </FormField>
              <Button type="submit" size="sm" variant="secondary" disabled={busy || !serverID.trim()}>
                Link by id
              </Button>
            </form>
          </CollapsibleContent>
        </Collapsible>
      )}
    </div>
  )
}

function sameEdge(a: string, b: string): boolean {
  try {
    return new URL(a).origin === new URL(b).origin
  } catch {
    return a === b
  }
}

function linkHost(edge: string): string {
  try {
    return new URL(edge).host
  } catch {
    return edge
  }
}

/** The id comes from the edge, so only comparing it with the admin's rules
 * out an edge that lists a false one. */
function ConfirmPin({
  client,
  edge,
  server,
  busy,
  onCancel,
  onConfirm,
}: {
  client: Api
  edge: string
  server: EdgeServer
  busy: boolean
  onCancel: () => void
  onConfirm: () => void
}) {
  const [fingerprint, setFingerprint] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let live = true
    client.localEdgeHostKey(server.id, edge).then(
      (key) => {
        if (live) setFingerprint(key.fingerprint)
      },
      (err: unknown) => {
        if (live) setError(message(err))
      },
    )
    return () => {
      live = false
    }
  }, [client, edge, server.id])

  return (
    <section
      aria-label="Confirm server"
      className="flex min-w-0 flex-col gap-2 rounded-panel border border-seam p-3"
    >
      <p className="font-medium">Link {server.name}?</p>
      <dl className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-ui-sm">
        <dt className="text-muted">Server id</dt>
        <dd className="min-w-0 break-all font-code">{server.id}</dd>
        <dt className="text-muted">Host key</dt>
        <dd className="min-w-0 break-all font-code">
          {fingerprint ?? (error ? 'not read' : 'reading…')}
        </dd>
      </dl>
      {error && <ErrorLine>{error}</ErrorLine>}
      <p className="text-ui-sm text-muted">
        From now on this link accepts only this host key, directly and through the edge. An edge that lists a false
        id can send a first link to another server: compare the id with the one{' '}
        <span className="font-code">aether-server edge status</span> prints on the server, or ask its admin.
      </p>
      <div className="flex min-w-0 flex-wrap gap-2">
        <Button size="sm" disabled={busy || fingerprint === null} onClick={onConfirm}>
          {busy ? 'Linking…' : 'Link and pin'}
        </Button>
        <Button size="sm" variant="secondary" disabled={busy} onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </section>
  )
}
