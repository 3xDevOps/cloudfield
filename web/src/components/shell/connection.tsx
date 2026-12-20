import type { Presence } from '@/components/ui/avatar'
import { Spinner } from '@/components/ui/spinner'
import { StateLine } from '@/components/ui/status-dot'
import { edgeHost } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import type { ConnectionState } from '@/lib/stream'
import type { EdgePath, LinkStatus } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useCommandName } from '@/store/hooks'
import type { UnreachableKind } from '@/store/server'

export const connectionLabel: Record<ConnectionState, string> = {
  connecting: 'Connecting',
  live: 'Live',
  reconnecting: 'Reconnecting',
  offline: 'Offline',
}

const connectionPresence: Record<ConnectionState, Presence | undefined> = {
  connecting: 'away',
  live: undefined,
  reconnecting: 'away',
  offline: 'offline',
}

/** Which of the four connectivity layers a failure belongs to. The gateway
 * hop is the desktop's own process, in front of all four. */
const unreachableLayer: Record<Exclude<UnreachableKind, 'network'>, string> = {
  gateway: 'Dashboard gateway',
  tailnet: 'Client to server',
  server: 'End-to-end',
  edge: 'Client to edge',
  'edge-server': 'Server registration',
  'edge-not-claimed': 'Server registration',
  'edge-refused': 'Authorization',
  'signed-out': 'Authorization',
  'not-member': 'Authorization',
  'device-revoked': 'Authorization',
  'device-pending': 'Authorization',
  'admit-failed': 'Authorization',
  'server-refused': 'Authorization',
  refused: 'Authorization',
  identity: 'Authorization',
}

/** The gateway's name for a layer outranks the client's guess from the kind. */
const pathLayer: Record<EdgePath['layer'], string> = {
  'client-edge': 'Client to edge',
  authorization: 'Authorization',
  'server-registration': 'Server registration',
  'end-to-end': 'End-to-end',
}

/** An offline computer fails the first hop of its link: to the edge, or
 * straight to the server over SSH. */
function layerOf(kind: UnreachableKind, link: Pick<LinkStatus, 'edge_url'> | null): string {
  if (kind === 'network') return link?.edge_url ? 'Client to edge' : 'Client to server'
  return unreachableLayer[kind]
}

/** What failed, on which server, and the command that comes next. */
function unreachableSentence(
  cli: string,
  kind: UnreachableKind,
  link: Pick<LinkStatus, 'addr' | 'edge_url' | 'server_id'> | null,
  at: Partial<EdgePath> | null = null,
  retiredText: string | null = null,
): string {
  const edge = at?.edge || (link?.edge_url ? edgeHost(link.edge_url) : null)
  const id = at?.server_id || link?.server_id || link?.addr
  const server = id ? `server ${id}` : 'the server'
  const sentence = kindSentence(cli, kind, edge, server, link, retiredText)
  if (!at?.online?.length) return sentence
  const online = at.online.map((s) => (s.name ? `${s.name} (${s.id})` : s.id)).join(', ')
  return `${sentence}; ${edge ?? 'the edge'} sees ${online} online, and this dashboard is linked to ${server}`
}

function kindSentence(
  cli: string,
  kind: UnreachableKind,
  edge: string | null,
  server: string,
  link: Pick<LinkStatus, 'edge_url'> | null,
  retiredText: string | null,
): string {
  switch (kind) {
    case 'network':
      return 'this computer is offline - reconnect to wifi or your VPN'
    case 'gateway':
      return `dashboard gateway is gone - restart ${cli} gui`
    case 'tailnet':
      return `no answer from ${server} - check Tailscale and the server host`
    case 'server':
      return edge
        ? `${server} did not answer through ${edge} - run sudo aether-server edge status on that host; retrying`
        : `${server} did not answer over SSH - check the server and network; retrying`
    case 'edge':
      return `${edge ?? 'the edge'} did not answer - check this computer can reach it; retrying`
    case 'edge-server':
      return `${edge ?? 'the edge'} has no live registration for ${server} - compare with sudo aether-server edge status on that host`
    case 'edge-not-claimed':
      return `${server} is connected to ${edge ?? 'the edge'} and is finishing its claim - retrying`
    case 'edge-refused':
      return retiredText
        ? `${edge ?? 'the edge'} refused the connection to ${server}: ${retiredText}`
        : `${edge ?? 'the edge'} refused the connection to ${server}`
    case 'signed-out':
      return `signed out of ${edge ?? 'the edge'} - run ${link?.edge_url ? `${cli} login --edge ${link.edge_url}` : `${cli} login`}`
    case 'not-member':
      return `not a member of ${server} - ask an admin to invite you again`
    case 'device-revoked':
      return `${server} revoked this device`
    case 'device-pending':
      return `${server} runs an older release and has not approved this device - its admin updates it, or approves it on that host`
    case 'admit-failed':
      return `${server} failed while admitting this device - connect again`
    case 'server-refused':
      return `${server} refused this device`
    case 'refused':
      return 'the gateway refused this device - it is not identified as a member'
    case 'identity':
      return `${server} cannot identify this device - check tailscaled on the server host`
  }
}

/** The connection problem in one sentence, or null while the feed is live,
 * still making its first connection, or has no server to connect to. A
 * failed request outranks a live feed: the feed going live does not prove
 * reads reach the server, so the latest failure is shown on its own. */
export function useConnectionProblem(): string | null {
  const connection = useStore((s) => s.connection)
  const unreachable = useStore((s) => s.unreachable)
  const at = useStore((s) => s.unreachableAt)
  const retiredText = useStore((s) => s.retiredText)
  const link = useStore((s) => s.linkStatus)
  const cli = useCommandName()
  if (link?.server_configured === false) return null
  if (unreachable) {
    const layer = at?.layer ? pathLayer[at.layer] : layerOf(unreachable, link)
    return `${layer} failed / ${unreachableSentence(cli, unreachable, link, at, retiredText)}`
  }
  if (connection === 'live' || connection === 'connecting') return null
  return connectionLabel[connection]
}

/** The footer's one word: a failed request is never called Live. */
export function useConnectionWord(): string {
  const connection = useStore((s) => s.connection)
  const unreachable = useStore((s) => s.unreachable !== null)
  return unreachable ? 'Unreachable' : connectionLabel[connection]
}

export function ConnectionLine({ className }: { className?: string }) {
  const problem = useConnectionProblem()
  const stale = useStore((s) => s.staleSince !== null || s.hydrationError !== null)
  // A plain reconnect is the pill's, not a failure line.
  if (!problem || problem === connectionLabel.reconnecting) return null
  return (
    // The saved-state banner carries the failure on a phone.
    <div className={cn('min-w-0', stale && 'max-md:hidden', className)}>
      <StateLine tone="failed">{problem}</StateLine>
    </div>
  )
}

/** A reconnect with nothing known to be wrong yet: a quiet pill over the page, shown once it outlasts a blip. The
 * announcer says it, so the pill is not read out twice. */
export function ReconnectPill() {
  const shown = useDelayed(useConnectionProblem() === connectionLabel.reconnecting, 600)
  if (!shown) return null
  return (
    <div aria-hidden className="pointer-events-none absolute top-3 left-1/2 z-30 flex h-7.5 -translate-x-1/2 animate-fade-in items-center gap-2 rounded-full bg-raised px-3 text-ui-sm whitespace-nowrap text-text shadow-overlay motion-reduce:animate-none">
      <Spinner />
      Reconnecting
      <span className="text-icon-faint">/</span>
      <span className="text-muted">Your sessions keep running</span>
    </div>
  )
}

// Screen readers often skip a live region that mounts together with its
// text, so this one stays mounted and only its text changes.
export function ConnectionAnnouncer() {
  return (
    <div role="status" className="sr-only">
      {useConnectionProblem()}
    </div>
  )
}

/** The connection on the viewer's own avatar: Live is the plain ring. */
export function useConnectionPresence(): Presence | undefined {
  const connection = useStore((s) => s.connection)
  const unreachable = useStore((s) => s.unreachable !== null)
  return unreachable ? 'offline' : connectionPresence[connection]
}
