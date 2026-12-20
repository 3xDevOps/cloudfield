import { useState, type ReactNode } from 'react'
import { CircleAlert, CloudOff, Hourglass, KeyRound, LogIn, Plus, RefreshCw, Server, ServerOff, ShieldOff, Unplug, WifiOff } from '@/components/icons'
import { OutsideFrame } from '@/components/shell/outside-frame'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Code } from '@/components/ui/code'
import { IconTile } from '@/components/ui/icon-tile'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { api, type Api } from '@/lib/api'
import { edgeHost, message } from '@/lib/format'
import { savedServers, switchServer } from '@/lib/saved-servers'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useCapability, useCommandName } from '@/store/hooks'
import type { UnreachableKind } from '@/store/server'
type ConnectionErrorProps = {
  kind: UnreachableKind | null
  dead: boolean
  error: string | null
  /** The edge of the local gateway's link, when it runs through one. */
  edge?: string
  /** The server id of that link. */
  serverID?: string
  /** The edge address dialed refused as retired; the error carries its text. */
  retired?: boolean
  onRetry: () => void
  client?: Api
}

type ErrorCopy = {
  icon: typeof ServerOff
  eyebrow: string
  title: string
  description: ReactNode
  action: string | null
  /** The action cannot change the outcome, so it is not the primary one. */
  quietAction?: boolean
}

/** A command the user is told to run, styled so it reads as one. */
function Cmd({ children }: { children: string }) {
  return <Code className="select-text">{children}</Code>
}

/**
 * One failure, one instruction. Which hop died decides what the user can
 * actually do about it, so each case names that hop and stops. A gateway the
 * user cannot restart - the server gateway, reached over the tailnet - must
 * never be described as one they can, which is why `gateway` is the desktop
 * origin only.
 */
function copyFor({ kind, dead, edge, serverID, retired }: ConnectionErrorProps, cli: string): ErrorCopy {
  if (dead) {
    return {
      icon: KeyRound,
      eyebrow: 'Dashboard link expired',
      title: 'This dashboard link has expired',
      description: (
        <>
          The dashboard token is no longer valid. Open a new link with{' '}
          <Cmd>{`${cli} gui`}</Cmd> and try again.
        </>
      ),
      action: null,
    }
  }

  if (kind === 'network') {
    return {
      icon: WifiOff,
      eyebrow: 'No connection',
      title: 'This computer is offline',
      description:
        'Your machine could not reach the network at all, so nothing was asked of the server yet. Reconnect to wifi or your VPN, then try again.',
      action: 'Retry connection',
    }
  }

  if (kind === 'tailnet') {
    return {
      icon: WifiOff,
      eyebrow: 'Off the tailnet',
      title: 'Cannot reach your server over the tailnet',
      description:
        'The dashboard comes from your server, and this phone got no answer from it. Check that Tailscale is connected here and that the server host is running, then retry.',
      action: 'Retry connection',
    }
  }

  if (kind === 'edge') {
    return {
      icon: CloudOff,
      eyebrow: 'Edge unreachable',
      title: 'Cannot reach the edge',
      description:
        'This computer reaches your server through the edge, and the edge did not answer, so nothing was asked of the server. The details below name the edge and the error. Check this computer can reach it, then retry.',
      action: 'Retry connection',
    }
  }

  if (kind === 'edge-server') {
    return {
      icon: ServerOff,
      eyebrow: 'Server registration',
      title: 'The edge has no live registration for your server',
      description: (
        <>
          The edge answered and holds no control connection from server{' '}
          <Cmd>{serverID ?? 'unknown'}</Cmd>: the server is stopped, offline, or its connection to the
          edge dropped. Compare with <Cmd>sudo aether-server edge status</Cmd> on that host; it reports
          the server&apos;s side of the same connection.
        </>
      ),
      action: 'Retry connection',
    }
  }

  if (kind === 'edge-not-claimed') {
    return {
      icon: ServerOff,
      eyebrow: 'Server registration',
      title: 'Your server is finishing its claim',
      description: (
        <>
          The edge holds a live connection from server <Cmd>{serverID ?? 'unknown'}</Cmd> and has
          recorded its owner, and the server has not applied the claim to that connection yet. This
          takes a moment; retry.
        </>
      ),
      action: 'Retry connection',
    }
  }

  if (kind === 'edge-refused' && retired) {
    return {
      icon: ShieldOff,
      eyebrow: 'Refused by the edge',
      title: `${edge ? edgeHost(edge) : 'The edge address'} says it is retired`,
      description: (
        <>
          It refused the connection with the text under Technical details, which names its new address. Confirm that address with whoever
          runs the edge, sign in there with <Cmd>{`${cli} login --edge <new address>`}</Cmd>, and link your server
          again.
        </>
      ),
      action: 'Retry connection',
      quietAction: true,
    }
  }

  if (kind === 'edge-refused') {
    return {
      icon: ShieldOff,
      eyebrow: 'Refused by the edge',
      title: 'The edge refused to connect this computer to your server',
      description:
        "The edge answered and refused the connection, so nothing was asked of the server. The details below carry the edge's reason.",
      action: 'Retry connection',
    }
  }

  if (kind === 'not-member') {
    return {
      icon: ShieldOff,
      eyebrow: 'Not a member',
      title: 'You are not a member of this server',
      description:
        'The edge or the server no longer counts your account as a member: an admin removed it, or revoked its invitation. Ask an admin of the server to invite you again, then retry.',
      action: 'Retry connection',
    }
  }

  if (kind === 'signed-out') {
    return {
      icon: LogIn,
      eyebrow: 'Signed out',
      title: 'This computer is signed out of the edge',
      description: (
        <>
          The edge holds no valid sign-in for this computer: it signed out, or its sign-in was
          revoked on the edge&apos;s Devices page. Sign in again with{' '}
          <Cmd>{edge ? `${cli} login --edge ${edge}` : `${cli} login`}</Cmd>, then retry.
        </>
      ),
      action: 'Retry connection',
    }
  }

  if (kind === 'device-revoked') {
    return {
      icon: ShieldOff,
      eyebrow: 'Device revoked',
      title: 'The server revoked this device',
      description:
        "This computer's device key was revoked on the server, which now refuses it on every path. A member or admin of the server revoked it; the details below carry the server's words.",
      action: null,
    }
  }

  if (kind === 'device-pending') {
    return {
      icon: Hourglass,
      eyebrow: 'Waiting for approval',
      title: 'This computer is waiting for approval',
      description:
        "Your server runs an older release in which an admin approves each new device, and nobody has approved this computer yet. Ask its admin to update the server, or to approve this computer with the command under Technical details. Then retry.",
      action: 'Retry connection',
    }
  }

  if (kind === 'admit-failed') {
    return {
      icon: CircleAlert,
      eyebrow: 'Server error',
      title: 'Your server failed while admitting this computer',
      description:
        'The server hit an error of its own before it finished admitting this computer, so nothing was refused. Retry. If it fails again, ask an admin of the server to run the log command under Technical details; if you run the server, run it yourself.',
      action: 'Retry connection',
    }
  }

  if (kind === 'server-refused') {
    return {
      icon: ShieldOff,
      eyebrow: 'Refused by the server',
      title: 'Your server refused this computer',
      description:
        "The server answered and refused this computer's device key. The details below carry the server's reason and, where there is one, the command that resolves it.",
      action: 'Retry connection',
    }
  }

  if (kind === 'server') {
    return {
      icon: ServerOff,
      eyebrow: 'Server offline',
      title: 'Cannot reach your Cloudfield server',
      description:
        'The network is up and the server did not answer over SSH. Check that the server is running and that its host is reachable, then try again.',
      action: 'Retry connection',
    }
  }

  if (kind === 'refused') {
    return {
      icon: ShieldOff,
      eyebrow: 'Access refused',
      title: 'The gateway refused this device',
      description:
        'The server answered and turned this device away: it is not identified as a member. The details below carry the reason. A tagged tailnet node, or a device the server cannot identify, has no dashboard.',
      action: 'Retry connection',
    }
  }

  if (kind === 'identity') {
    return {
      icon: ShieldOff,
      eyebrow: 'Identity unavailable',
      title: 'The server cannot identify this device',
      description:
        'The server answered but could not ask its Tailscale daemon who this device is, so nobody is signed in. On the server host, check that tailscaled is running and that the server can read its socket, then retry. The details below carry what the server saw.',
      action: 'Retry connection',
    }
  }

  if (kind === 'gateway') {
    return {
      icon: Unplug,
      eyebrow: 'Local gateway offline',
      title: 'Cannot reach the dashboard gateway',
      description: (
        <>
          The local dashboard gateway stopped answering. Restart the desktop app, or run{' '}
          <Cmd>{`${cli} gui`}</Cmd> again, then retry.
        </>
      ),
      action: 'Retry connection',
    }
  }

  return {
    icon: CircleAlert,
    eyebrow: 'Connection problem',
    title: 'The dashboard could not load',
    description:
      'The dashboard did not get a usable answer. Check your connection and try again.',
    action: 'Retry connection',
  }
}

/**
 * The whole window when the app has no data to show. It replaces the shell
 * rather than sitting inside it: an empty sidebar and an empty board around
 * a toast tell the user nothing about what broke or what to do next.
 */
export function ConnectionError({ kind, dead, error, edge, serverID, retired, onRetry, client = api }: ConnectionErrorProps) {
  const cli = useCommandName()
  const caps = useCapability()
  const link = useStore((s) => s.linkStatus)
  const navigate = useStore((s) => s.navigate)
  const [switching, setSwitching] = useState<string | null>(null)
  const [switchError, setSwitchError] = useState<string | null>(null)
  // Switching and linking go through the local gateway, which a dead token or a stopped gateway cannot reach.
  const local = !dead && kind !== 'gateway'
  const servers = local && caps.hasLocal('link.switch') ? savedServers(link) : []
  const current = servers.find((server) => server.active)
  const others = servers.filter((server) => !server.active)
  const canLink = local && caps.hasLocal('edge.link')

  const switchTo = async (name: string) => {
    setSwitchError(null)
    setSwitching(name)
    try {
      await switchServer(client, name)
    } catch (err) {
      setSwitchError(message(err))
      setSwitching(null)
    }
  }
  const content = copyFor({ kind, dead, error, edge, serverID, retired, onRetry }, cli)
  const Icon = content.icon

  return (
    <OutsideFrame>
      <section
        role="alert"
        aria-labelledby="connection-error-title"
        aria-describedby="connection-error-description"
        className="mx-auto flex w-full max-w-160 min-w-0 flex-col items-start gap-6 px-6 pt-[10vh] pb-12"
      >
        <header className="flex min-w-0 flex-col items-start gap-1.5">
          <IconTile className={cn('mb-2.5 size-8 shadow-none [&_svg]:size-4', kind === 'signed-out' ? 'bg-state-needs-you-soft text-state-needs-you' : 'bg-state-failed-soft text-state-failed')}>
            <Icon aria-hidden />
          </IconTile>
          <p className="text-ui-sm text-muted">{content.eyebrow}</p>
          <h1 id="connection-error-title" className="text-page-title">
            {content.title}
          </h1>
          {current && others.length > 0 && (
            <p className="max-w-full truncate text-ui-sm text-muted">{current.addr ? `${current.label} at ${current.addr}` : current.label}</p>
          )}
        </header>

        <p id="connection-error-description" className="max-w-145 text-ui text-muted">
          {content.description}
        </p>

        {content.action && (
          <Button type="button" variant={content.quietAction ? 'secondary' : 'primary'} disabled={switching !== null} onClick={onRetry}>
            <RefreshCw aria-hidden />
            {content.action}
          </Button>
        )}

        {(others.length > 0 || canLink) && (
          <section aria-labelledby="connection-error-servers" className="flex w-full min-w-0 flex-col gap-3">
            <h2 id="connection-error-servers" className="text-title">Use another server</h2>
            {others.length > 0 && (
              <InsetList aria-label="Other saved servers">
                {others.map((server) => (
                  <InsetListItem key={server.name}>
                    <IconTile aria-hidden className="size-6 rounded-control-sm [&_svg]:size-3.5"><Server /></IconTile>
                    <span className="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2">
                      <span className="min-w-0 truncate font-medium">{server.label}</span>
                      <span className="min-w-0 truncate text-ui-sm text-muted">{server.addr}</span>
                    </span>
                    <Button
                      type="button"
                      size="sm"
                      variant="secondary"
                      aria-label={`Switch to ${server.label}`}
                      busy={switching === server.name}
                      disabled={switching !== null && switching !== server.name}
                      onClick={() => void switchTo(server.name)}
                    >
                      {switching === server.name ? 'Switching…' : 'Switch'}
                    </Button>
                  </InsetListItem>
                ))}
              </InsetList>
            )}
            {switchError && <p role="alert" className="whitespace-pre-wrap break-words text-ui-sm text-state-failed select-text">{switchError}</p>}
            {canLink && (
              <div>
                <Button type="button" size="sm" variant={others.length > 0 ? 'ghost' : 'secondary'} disabled={switching !== null} onClick={() => navigate('onboarding', { link: 'another' })}>
                  <Plus aria-hidden />
                  Link another server
                </Button>
              </div>
            )}
          </section>
        )}

        {/* Keep the exact raw failure visible and selectable. The bounded
            block owns its scroll so it cannot push retry out of reach. */}
        {error && (
          <Collapsible defaultOpen className="w-full min-w-0 rounded-card bg-soft ring-1 ring-seam ring-inset">
            <CollapsibleTrigger className="min-h-9 px-3 text-ui-sm text-muted hover:text-text">
              Technical details
            </CollapsibleTrigger>
            <CollapsibleContent className="min-w-0 px-3 pb-3 pl-7">
              <pre className="max-h-[min(14rem,35vh)] overflow-auto font-code text-ui-sm whitespace-pre-wrap break-words text-text select-text">{error}</pre>
            </CollapsibleContent>
          </Collapsible>
        )}
      </section>
    </OutsideFrame>
  )
}
