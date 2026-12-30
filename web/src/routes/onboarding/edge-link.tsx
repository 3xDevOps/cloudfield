// The local gateway runs the GitHub sign-in and keeps the device token;
// this screen never sees it.

import { type Dispatch, type Ref, type SetStateAction, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { toast } from 'sonner'
import { Confirm } from '@/components/confirm'
import { CopyableCommand } from '@/components/copyable-command'
import { ExternalLink, GitHub } from '@/components/icons'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CopyButton } from '@/components/ui/copy-button'
import { Radio, RadioGroup } from '@/components/ui/radio'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { well } from '@/components/ui/code'
import type { Api } from '@/lib/api'
import { parseClaim, parseJoin } from '@/lib/claim-link'
import { edgeHost, message, providerName } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import { savedServers } from '@/lib/saved-servers'
import type { EdgeAccount, EdgeLinkResult, EdgeLogin, EdgeServer, EdgeStatus, EdgeStatusNotice } from '@/lib/types'
import type { HandedLink } from '@/lib/url-state'
import { cn } from '@/lib/utils'
import { ServerPicker } from '@/routes/onboarding/servers'
import { useStore } from '@/store'
import { useCommandName } from '@/store/hooks'

const pollMs = 2000

type Phase =
  | { name: 'checking' }
  | { name: 'signed-out' }
  | { name: 'waiting'; login: EdgeLogin }
  | { name: 'signed-in'; edges: SignedInEdge[]; chosen: string | null }

type SignedInEdge = { edge: string; account: EdgeAccount }

// Pre-wrapped: a server's refusal lists the commands that fix it, one per line.
// Under a title the text is the detail, so it is muted.
export function ErrorLine({ title, children }: { title?: string; children: string }) {
  return (
    <Callout tone="failed" role="alert" title={title} className="self-stretch text-left whitespace-pre-wrap">
      {title ? <span className="text-muted">{children}</span> : children}
    </Callout>
  )
}

export type SignIn = {
  phase: Phase
  setPhase: Dispatch<SetStateAction<Phase>>
  error: string | null
  /** The error says why a saved sign-in stopped working, not why one in progress failed. */
  revoked: boolean
  starting: boolean
  signIn: () => Promise<void>
  /** Stops waiting on the code, at the gateway too, so confirming it later signs nothing in. */
  cancel: () => Promise<void>
  /** Back to signing in, saying why. */
  signOut: (error: string) => void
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

/** The edge a claim or invite link names, as the gateway spells it. */
function linkEdge(link: HandedLink | null): string | undefined {
  if (!link) return undefined
  const edge = link.kind === 'join' ? parseJoin(link.link)?.edge : parseClaim(link.link)?.edge
  return edge === undefined ? undefined : edgeOrigin(edge)
}

/** edge.status with each edge's retiring notice. It is asked on a sign-in
 * and again when the window gets focus; the latest request wins, and a
 * failed one keeps the last answer, which lasts as long as the sign-in. */
function useEdgeNotices(client: Api, signedIn: boolean): EdgeStatus | null {
  const [status, setStatus] = useState<EdgeStatus | null>(null)
  useEffect(() => {
    if (!signedIn) return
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
      setStatus(null)
    }
  }, [client, signedIn])
  return signedIn ? status : null
}

/** The gateway's edge sign-in as edge.status reports it, started here and
 * polled until it ends. With `edge`, only that edge counts. */
function useEdgeSignIn(client: Api, edge?: string): SignIn {
  const [phase, setPhase] = useState<Phase>({ name: 'checking' })
  const [error, setError] = useState<string | null>(null)
  const [revoked, setRevoked] = useState(false)
  const [starting, setStarting] = useState(false)

  useEffect(() => {
    let ignore = false
    // A link for an address already signed in to keeps the screen as it is
    // while the status read confirms it.
    setPhase((p) =>
      p.name === 'signed-in' && edge !== undefined && p.edges.some((e) => e.edge === edge)
        ? { ...p, edges: p.edges.filter((e) => e.edge === edge), chosen: edge }
        : { name: 'checking' },
    )
    setError(null)
    setRevoked(false)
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
              // handed link's; an answer without its entry yet is polled again.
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
    setRevoked(false)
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

  const cancel = async () => {
    if (phase.name !== 'waiting') return
    try {
      await client.localEdgeLoginCancel(phase.login.edge)
    } catch (err) {
      setError(message(err))
    }
    setPhase((p) => (p.name === 'waiting' ? { name: 'signed-out' } : p))
  }

  const signOut = (why: string) => {
    setError(why)
    setRevoked(true)
    setPhase({ name: 'signed-out' })
  }

  return { phase, setPhase, error, revoked, starting, signIn, cancel, signOut }
}

/** The sign-in button, then the code to confirm while the gateway waits. */
function SignInBody({ signIn: { phase, error, revoked, starting, signIn }, primary }: { signIn: SignIn; primary: Ref<HTMLButtonElement> }) {
  const code = useRef<HTMLSpanElement>(null)
  return (
    <div className="flex w-full flex-col items-center gap-4">
      {error && <ErrorLine title={phase.name !== 'signed-out' ? undefined : revoked ? 'Signed out.' : 'Sign-in did not finish.'}>{error}</ErrorLine>}
      {phase.name === 'waiting' ? (
        <>
          <DeviceCode ref={code} code={phase.login.user_code} />
          <div className="flex w-full flex-col gap-2 sm:flex-row">
            <CopyButton ref={primary} text={phase.login.user_code} source={code} variant="primary" size="lg" className="sm:flex-1">
              Copy code
            </CopyButton>
            <Button variant="secondary" size="lg" className="sm:flex-1" onClick={() => window.open(phase.login.verification_uri, '_blank', 'noopener,noreferrer')}>
              <ExternalLink aria-hidden />
              Open sign-in page
            </Button>
          </div>
        </>
      ) : phase.name === 'signed-out' ? (
        <Button ref={primary} size="lg" className="w-full" disabled={starting} onClick={() => void signIn()}>
          <GitHub aria-hidden />
          {starting ? 'Signing in…' : error ? 'Sign in again' : 'Sign in with GitHub'}
        </Button>
      ) : (
        <div className="h-9.25 coarse:h-11" />
      )}
    </div>
  )
}

/** The one-time code in read-only slots, one per character, split where the code has its dash. The slots stay inline
 * boxes in a block: a flex or grid row would copy one character per line. */
function DeviceCode({ code, ref }: { code: string; ref: Ref<HTMLSpanElement> }) {
  return (
    <span ref={ref} data-slot="device-code" className="block font-code text-stat whitespace-nowrap text-text select-all">
      {[...code].map((char, i) => (char === '-'
        ? <span key={i} className="mx-1.5 text-muted">-</span>
        : <span key={i} className="mx-0.5 inline-grid h-11 w-8 place-items-center rounded-control bg-soft shadow-thumb sm:mx-0.75 sm:w-9">{char}</span>))}
    </span>
  )
}

const leads: Record<'none' | HandedLink['kind'], string> = {
  none: 'Use your GitHub account to find your servers.',
  join: 'Sign in with the GitHub account your invitation names to join its server.',
  claim: 'Sign in with GitHub to claim your new server. You become its admin.',
}

/** Signing in with GitHub, then the servers the account reaches. */
export function EdgeSignIn({
  client,
  link,
  current,
  bar,
  onLink,
  onLinked,
}: {
  client: Api
  /** The top bar's slot for who is signed in and Sign out; without one they show under the title. */
  bar?: HTMLElement | null
  /** A claim or invite link the person opened or pasted. The edge it names
   * is the only one signed in to. */
  link: HandedLink | null
  /** The server this computer is linked to now, which opens without a link. */
  current?: { edge: string; server: string; open: () => void }
  onLink: (link: HandedLink) => void
  onLinked: (result: EdgeLinkResult, account: EdgeAccount) => void
}) {
  const edge = linkEdge(link)
  const signIn = useEdgeSignIn(client, edge)
  const { phase, setPhase } = signIn
  const saved = savedServers(useStore((s) => s.linkStatus))
  const primary = useRef<HTMLButtonElement>(null)
  const settled = useRef(false)
  useLayoutEffect(() => {
    if (phase.name === 'checking') return
    // The first state the screen shows takes no focus; a later one takes it when the control in use left with the old one.
    if (settled.current && (document.activeElement ?? document.body) === document.body) primary.current?.focus()
    settled.current = true
  }, [phase.name, signIn.starting])
  const [confirming, setConfirming] = useState(false)
  const [listed, setListed] = useState<EdgeServer[]>([])
  const notices = useEdgeNotices(client, phase.name === 'signed-in')
  const checking = useDelayed(phase.name === 'checking', 400)
  // Each notices answer also says which edges are signed in now: the choice
  // follows it, keeps the chosen edge while it is there, and falls back as
  // on entering when it is not. The replacement a notice names is never
  // chosen for the person.
  useEffect(() => {
    if (!notices) return
    setPhase((p) => {
      if (p.name !== 'signed-in') return p
      const next = signedInPhase(notices, edge)
      if (!next || next.name !== 'signed-in') return { name: 'signed-out' }
      return p.chosen !== null && next.edges.some((e) => e.edge === p.chosen) ? { ...next, chosen: p.chosen } : next
    })
  }, [notices, edge, setPhase])

  if (phase.name !== 'signed-in') {
    return (
      <div key="sign-in" className="relative flex w-full max-w-104 flex-col items-center">
      {checking && (
        <div aria-hidden className="absolute inset-x-0 top-0 flex flex-col items-center gap-3">
          <Skeleton className="h-6 w-3/5 rounded-full" />
          <Skeleton className="h-2.5 w-4/5 rounded-full" />
          <Skeleton className="mt-6 h-9.25 w-full" />
        </div>
      )}
      <div className={cn('signin-rise flex w-full flex-col items-center gap-2 text-center', phase.name === 'checking' && 'invisible')}>
        <h1 className="text-page-title text-text">Sign in to Cloudfield</h1>
        <p className="text-ui text-muted">{phase.name === 'waiting' ? 'Enter this code in your browser.' : leads[link?.kind ?? 'none']}</p>
        <div key={phase.name} className="mt-6 flex w-full justify-center">
          <SignInBody signIn={signIn} primary={primary} />
        </div>
        <p role="status" className="mt-2 text-ui-sm text-muted">
          {phase.name === 'waiting' && (
            <span className="flex items-center gap-2 animate-[signin-rise_var(--duration-signin-rise)_var(--ease-enter)_calc(2*var(--stagger-rise))_both] motion-reduce:animate-none">
              <Spinner />
              Waiting for you to confirm the code
            </span>
          )}
        </p>
        {phase.name === 'waiting' && (
          <Button variant="secondary" className="mt-2" onClick={() => void signIn.cancel()}>
            Cancel
          </Button>
        )}
      </div>
      </div>
    )
  }

  const picked = phase.edges.find((e) => e.edge === phase.chosen)
  const shown = picked ?? phase.edges[0]
  const login = shown.account.login ?? shown.account.email ?? shown.account.name ?? shown.account.subject
  const who = shown.account.login ? `@${login}` : login
  const signOut = async () => {
    await client.localEdgeLogout(shown.edge)
    setPhase(signedInPhase(await client.localEdgeStatus(), edge) ?? { name: 'signed-out' })
  }
  // Signing out revokes this computer at the edge, which cuts every saved
  // link through that edge.
  const host = edgeHost(shown.edge)
  const active = current?.edge === shown.edge ? listed.find((s) => s.id === current.server)?.name ?? current.server : null
  const others = saved.some((s) => !s.active && s.edge === shown.edge)
  const cut = active && others
    ? `${active} and the other servers this computer reaches through ${host}`
    : active ? `${active} on this computer` : others ? `the servers this computer reaches through ${host}` : null
  const identity = (
    <span className="flex min-w-0 items-center gap-2 text-ui text-muted">
      <Avatar name={login} size="header" />
      <span className="min-w-0 truncate">
        <span className="max-sm:sr-only">Signed in as </span><span className="font-medium text-text">{who}</span>
      </span>
      <Button size="sm" variant="ghost" onClick={() => (cut ? setConfirming(true) : void signOut().catch((err: unknown) => toast.error(message(err))))}>
        Sign out
      </Button>
    </span>
  )
  return (
    <div key="servers" className="signin-rise flex w-full flex-col items-center gap-2 text-center">
      <h1 className="text-page-title text-text">Your servers</h1>
      {bar ? createPortal(identity, bar) : identity}
      {confirming && cut && (
        <Confirm
          title={`Sign out ${who}?`}
          description={`Signing out disconnects ${cut} until you sign in again.`}
          action="Sign out"
          pending="Signing out…"
          onConfirm={signOut}
          onClose={() => setConfirming(false)}
        />
      )}
      <div className="mt-6 flex w-full flex-col gap-4 text-left">
        <EdgeChoice edges={phase.edges} chosen={phase.chosen} notices={notices} onChoose={(e) => setPhase({ ...phase, chosen: e })} />
        {phase.edges.map((e) => e.edge !== picked?.edge && retiringNotice(e.edge, notices))}
        {picked && (
          <ServerPicker
            key={`${picked.edge} ${picked.account.id}`}
            client={client}
            edge={picked.edge}
            account={picked.account}
            notice={retiringNotice(picked.edge, notices)}
            retired={notices?.edges.find((e) => e.edge === picked.edge)?.retiring?.state === 'retired'}
            link={link}
            current={current?.edge === picked.edge ? current : undefined}
            signIn={signIn}
            onServers={setListed}
            onLink={onLink}
            onLinked={(result) => onLinked(result, picked.account)}
          />
        )}
      </div>
    </div>
  )
}

export function LinkByCommand({ link, command }: { link: string; command: string }) {
  return (
    <section aria-label="Link from a terminal" className="flex w-full max-w-120 min-w-0 flex-col gap-3 text-left text-ui">
      <p>This dashboard cannot link a server itself. Open this link in the Cloudfield desktop app:</p>
      <p className={cn(well, 'px-3 py-2 font-code text-ui-sm break-all text-text select-all')}>{link}</p>
      <p className="text-muted">or run on the computer to link:</p>
      <CopyableCommand command={command} />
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
  /** The latest notices answer, to mark an address that says it is leaving. */
  notices: EdgeStatus | null
  onChoose: (edge: string) => void
}) {
  const id = useId()
  if (edges.length < 2) return null
  return (
    <fieldset className="flex min-w-0 flex-col gap-1.5 text-ui">
      <legend id={id} className="mb-1.5">
        This computer is signed in at {edges.length} addresses. Show the servers of:
      </legend>
      <RadioGroup aria-labelledby={id} value={chosen ?? ''} onValueChange={onChoose} className="gap-0">
        {edges.map((e, i) => {
          const state = notices?.edges.find((n) => n.edge === e.edge)?.retiring?.state
          return (
            <label key={e.edge} htmlFor={`${id}-${i}`} className="flex min-h-7 min-w-0 cursor-pointer items-center gap-2 coarse:min-h-11">
              <Radio id={`${id}-${i}`} value={e.edge} />
              <span className="min-w-0 [overflow-wrap:anywhere]">
                <span className="font-code">{edgeHost(e.edge)}</span> as {accountName(e.account)}
                {state && <span className="whitespace-nowrap text-muted">, says it is {state}</span>}
              </span>
            </label>
          )
        })}
      </RadioGroup>
    </fieldset>
  )
}
