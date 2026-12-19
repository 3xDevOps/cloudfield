import { type ReactNode, useCallback, useEffect, useId, useRef, useState } from 'react'
import { toast } from 'sonner'
import { CopyableCommand } from '@/components/copyable-command'
import { GitHub } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { CopyButton } from '@/components/ui/copy-button'
import { Input } from '@/components/ui/input'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Skeleton } from '@/components/ui/skeleton'
import { ApiError, type Api } from '@/lib/api'
import { parseClaim, parseJoin } from '@/lib/claim-link'
import { message } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import type { EdgeAccount, EdgeLinkResult, EdgeServer, Member } from '@/lib/types'
import type { HandedLink } from '@/lib/url-state'
import { cn } from '@/lib/utils'
import { roleLabel } from '@/routes/members/roster'
import { ErrorLine, type SignIn } from '@/routes/onboarding/edge-link'
import { StatusMark } from '@/components/ui/status-dot'

const installCommand = 'curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --role server'

function role(name: string): string {
  return roleLabel[name as Member['role']] ?? name
}

/** The servers the signed-in account reaches, each opened from its row, and
 * the row of a claim or invite link. A server from the edge's list is
 * trusted only once the person confirms its id: the edge lists it, and an
 * edge that lists a false id could send a first link to another server.
 * A claim or invite link names its server id itself. */
export function ServerPicker({
  client,
  edge,
  account,
  notice,
  retired,
  link,
  current,
  signIn,
  onServers,
  onLink,
  onLinked,
}: {
  client: Api
  edge: string
  account: EdgeAccount
  /** The signed-in edge's retiring notice. */
  notice: ReactNode
  /** The edge address is retired: its refusals do not change on a retry,
   * and a server list it gave before is stale. */
  retired: boolean
  link: HandedLink | null
  current?: { server: string; open: () => void }
  signIn: SignIn
  onServers: (servers: EdgeServer[]) => void
  onLink: (link: HandedLink) => void
  onLinked: (result: EdgeLinkResult) => void
}) {
  const [servers, setServers] = useState<EdgeServer[] | null>(null)
  /** The edge says an invitation lists another server once GitHub confirms the login again. */
  const [stale, setStale] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState<string | null>(null)
  const [trusting, setTrusting] = useState<string | null>(null)
  const [refused, setRefused] = useState<{ row: string; text: string; again?: string } | null>(null)
  const cancelledRow = useRef<string | null>(null)

  const load = useCallback(async () => {
    setError(null)
    try {
      const list = await client.localEdgeServers(edge)
      setServers(list.servers)
      setStale(list.identity_stale === true)
      onServers(list.servers)
    } catch (err) {
      setError(message(err))
    }
  }, [client, edge, onServers])

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => setRefused(null), [link])

  const open = async (row: string, run: () => Promise<EdgeLinkResult>) => {
    setBusy(row)
    setRefused(null)
    try {
      const result = await run()
      if (result.remote_error) toast.error(result.remote_error)
      // Busy until the dashboard moves onto the server it opened.
      onLinked(result)
    } catch (err) {
      setBusy(null)
      const refusal = err instanceof ApiError ? err.data?.refusal : undefined
      if (refusal?.kind === 'not-signed-in' || refusal?.kind === 'token-revoked') {
        signIn.signOut(message(err))
        return
      }
      const again =
        refusal?.kind === 'join-wrong' && refusal.user && refusal.account ? 'Sign in with another account'
          : refusal?.kind === 'identity-stale' ? 'Sign in again'
            : undefined
      setRefused({ row, text: message(err), again })
    }
  }

  const loading = useDelayed(servers === null && error === null)
  const join = link?.kind === 'join' ? parseJoin(link.link) : null
  const claim = link?.kind === 'claim' ? parseClaim(link.link) : null
  const invited = join && servers?.find((s) => s.id === join.server)
  const listed = servers?.filter((s) => s.id !== join?.server).sort((a, b) => Number(!!b.invited) - Number(!!a.invited)) ?? []
  const login = account.login ? `@${account.login}` : account.email ?? account.name ?? account.subject
  const refusal = (row: string) =>
    refused?.row === row && (
      <div className="flex basis-full flex-col items-start gap-2">
        <ErrorLine>{refused.text}</ErrorLine>
        {refused.again && (
          <Button size="sm" variant="secondary" disabled={signIn.starting} onClick={() => void signIn.signIn()}>
            <GitHub aria-hidden />
            {refused.again}
          </Button>
        )}
      </div>
    )

  const linkRow = join ? (
    <InsetListItem className="flex-wrap">
      <Presence />
      <Row name={invited?.name ?? join.server} meta={invited ? `${role(invited.role)} · Invite link` : 'Invite link'} />
      <Button size="sm" disabled={busy !== null} aria-label={`Join ${invited?.name ?? join.server}`} onClick={() => void open('link', () => client.localEdgeJoin(link!.link))}>
        {busy === 'link' ? 'Joining…' : 'Join'}
      </Button>
      {refusal('link')}
    </InsetListItem>
  ) : claim ? (
    <InsetListItem className="flex-wrap">
      <Presence />
      <Row name="Your new server" meta={`Claim link · makes ${login} its admin`} />
      <Button size="sm" disabled={busy !== null} onClick={() => void open('link', () => client.localEdgeClaim(claim.code, edge))}>
        {busy === 'link' ? 'Claiming…' : 'Claim'}
      </Button>
      {refusal('link')}
    </InsetListItem>
  ) : null

  const none = servers?.length === 0 && !linkRow
  return (
    <div className="flex w-full flex-col gap-6">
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
      {!retired && stale && (
        <div className="flex min-w-0 flex-col items-start gap-2.5 rounded-panel border border-seam px-3 py-2.5 text-ui text-muted">
          <p>You have an invitation to a server. Your GitHub sign-in is over 24 hours old, so sign in again to see it.</p>
          <Button size="sm" disabled={signIn.starting} onClick={() => void signIn.signIn()}>
            <GitHub aria-hidden />
            Sign in again
          </Button>
        </div>
      )}
      {!retired && none && !stale && (
        <p className="rounded-panel border border-seam px-3 py-2.5 text-ui text-muted">
          No servers yet. Ask the person who runs your server to invite {login}, or set up your own below.
        </p>
      )}
      {!retired && !none && (
        <InsetList aria-label="Your servers">
          {linkRow}
          {loading && [0, 1].map((n) => (
            <InsetListItem key={n}>
              <Skeleton className="h-8 flex-1" />
            </InsetListItem>
          ))}
          {listed.map((server) => (
            <InsetListItem key={server.id} className="flex-wrap">
              <Presence online={server.online} />
              <Row
                name={server.name}
                muted={!server.online}
                meta={server.invited ? `Invited as ${role(server.role).toLowerCase()}` : `${role(server.role)} · ${server.online ? 'Online' : 'Offline'}`}
              />
              {current?.server === server.id ? (
                <Button size="sm" variant="secondary" aria-label={`Open ${server.name}`} onClick={current.open}>
                  Open
                </Button>
              ) : (
                trusting !== server.id && (
                  <Button
                    ref={(button) => {
                      if (button && cancelledRow.current === server.id) {
                        cancelledRow.current = null
                        button.focus()
                      }
                    }}
                    size="sm"
                    variant={server.invited ? 'primary' : 'secondary'}
                    disabled={busy !== null}
                    aria-label={`${server.invited ? 'Join' : 'Open'} ${server.name}`}
                    onClick={() => setTrusting(server.id)}
                  >
                    {server.invited ? 'Join' : 'Open'}
                  </Button>
                )
              )}
              {trusting === server.id && (
                <Trust
                  server={server}
                  busy={busy === server.id}
                  onTrust={() => void open(server.id, async () => ({ ...(await client.localEdgeLink(server.id, edge)), server_name: server.name }))}
                  onCancel={() => {
                    cancelledRow.current = server.id
                    setTrusting(null)
                  }}
                />
              )}
              {refusal(server.id)}
            </InsetListItem>
          ))}
        </InsetList>
      )}
      {!retired && <LinkField onLink={onLink} />}
      {/* Keyed so a pasted link folds it: the link's row is what to use next. */}
      {!retired && (servers !== null || error) && <OwnServer key={String(none && !stale)} defaultOpen={none && !stale} />}
    </div>
  )
}

/** A check when the edge sees the server online, Zz when it does not. A link's row leaves the slot
 * empty: its server is not this account's yet. */
function Presence({ online }: { online?: boolean }) {
  return (
    <span aria-hidden className="flex size-3.5 shrink-0 items-center justify-center">
      {online !== undefined && <StatusMark tone={online ? 'done' : 'disconnected'} />}
    </span>
  )
}

function Row({ name, meta, muted = false }: { name: string; meta: string; muted?: boolean }) {
  return (
    <span className="flex min-w-0 flex-1 flex-col">
      <span className={cn('truncate font-medium', muted ? 'text-muted' : 'text-text')}>{name}</span>
      <span className="truncate text-ui-sm text-muted">{meta}</span>
    </span>
  )
}

/** The one step between a listed server and trusting it on this computer. */
function Trust({ server, busy, onTrust, onCancel }: { server: EdgeServer; busy: boolean; onTrust: () => void; onCancel: () => void }) {
  const id = useRef<HTMLElement>(null)
  const trust = useRef<HTMLButtonElement>(null)
  useEffect(() => trust.current?.focus(), [])
  return (
    <section aria-label={`Check ${server.name}`} className="flex min-w-0 basis-full flex-col gap-3 rounded-control bg-chrome p-3 text-ui-sm text-muted">
      <p className="text-text">
        Anyone can name a server {server.name}; its ID proves which one it is. Ask the person who runs it to read you the ID their
        server shows, and {server.invited ? 'join' : 'open it'} only if it matches:
      </p>
      <span className="flex items-center gap-1">
        <code ref={id} className="min-w-0 font-code break-all text-text select-all">{server.id}</code>
        {/* A touch-sized button overhangs the gaps, so the ID keeps the box's 12px rhythm. */}
        <span className="flex coarse:-my-3">
          <CopyButton text={server.id} label="Copy server ID" source={id} />
        </span>
      </span>
      <p>They run:</p>
      <CopyableCommand command="sudo aether-server edge status" />
      <div className="flex gap-2">
        <Button ref={trust} size="sm" disabled={busy} onClick={onTrust}>
          {busy ? (server.invited ? 'Joining…' : 'Opening…') : server.invited ? 'Trust and join' : 'Trust and open'}
        </Button>
        <Button size="sm" variant="ghost" disabled={busy} onClick={onCancel}>
          Cancel
        </Button>
      </div>
      {server.invited && <p>Have an invite link from them? Paste it below instead; it skips this check.</p>}
    </section>
  )
}

/** Takes either kind of link and hands it up; the row it makes says which it was. */
function LinkField({ onLink }: { onLink: (link: HandedLink) => void }) {
  const id = useId()
  const [text, setText] = useState('')
  const [error, setError] = useState<string | null>(null)
  return (
    <form
      aria-labelledby={id}
      className="flex min-w-0 flex-col gap-1"
      onSubmit={(e) => {
        e.preventDefault()
        const link = text.trim()
        const kind = parseJoin(link) ? 'join' : parseClaim(link) ? 'claim' : null
        if (!kind) {
          setError('That is not a claim or invite link.')
          return
        }
        setText('')
        onLink({ kind, link })
      }}
    >
      <label id={id} htmlFor={`${id}-input`} className="text-ui font-medium text-text">
        Have a link to a server?
      </label>
      <div className="flex min-w-0 gap-2">
        <Input
          id={`${id}-input`}
          className="min-w-0 flex-1 font-code placeholder:font-sans"
          autoComplete="off"
          placeholder="Paste an invite or claim link"
          aria-invalid={error ? true : undefined}
          value={text}
          onChange={(e) => {
            setText(e.target.value)
            setError(null)
          }}
        />
        <Button type="submit" variant="secondary" disabled={!text.trim()}>
          Use link
        </Button>
      </div>
      {error && <p role="alert" className="text-ui-sm text-state-failed">{error}</p>}
    </form>
  )
}

function OwnServer({ defaultOpen }: { defaultOpen: boolean }) {
  return (
    <Collapsible defaultOpen={defaultOpen}>
      {/* Pulled left by its padding and the chevron's inset, so the arrow lines up with the label above. */}
      <CollapsibleTrigger className="-ml-2 w-auto text-muted">Set up your own server</CollapsibleTrigger>
      <CollapsibleContent className="flex flex-col gap-2 pt-2 pl-5 text-ui-sm text-muted">
        <p>On a Linux machine with Docker, run:</p>
        <CopyableCommand command={installCommand} />
        <p>
          Run the command under “Start the server here” in the setup output. Then paste the claim link above. Whoever
          uses it first becomes the server&apos;s admin. It
          lasts 30 minutes; to print a new one, run:
        </p>
        <CopyableCommand command="sudo cloudfield-server edge claim-code" />
      </CollapsibleContent>
    </Collapsible>
  )
}
