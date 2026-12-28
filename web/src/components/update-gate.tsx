import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { CopyableCommand } from '@/components/copyable-command'
import { ArrowUpCircle, CircleAlert, RefreshCw } from '@/components/icons'
import { OutsideFrame } from '@/components/shell/outside-frame'
import { desktopBridge } from '@/components/shell/window-bar'
import { Button } from '@/components/ui/button'
import { CopyButton } from '@/components/ui/copy-button'
import { IconTile } from '@/components/ui/icon-tile'
import { Spinner } from '@/components/ui/spinner'
import { ManualInstall, manualInstallLine, verbatim } from '@/components/update-banner-shared'
import { api, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import { savedServers, switchServer } from '@/lib/saved-servers'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useCapability, useCommandName } from '@/store/hooks'
import { applyClientUpdate, clientTarget, installTarget, manualCommand, restartClient } from '@/store/updates'

const updatingTitle = 'Updating Cloudfield'
const notAutomatic = 'Not updated automatically:'

const buildStep: Record<string, string> = {
  downloading: 'Downloading the desktop app…',
  unpacking: 'Unpacking the desktop app…',
  'fetching node': 'Fetching Node for the desktop app (first time only)…',
  'installing dependencies': 'Installing the desktop app dependencies…',
  packaging: 'Packaging the desktop app…',
  installing: 'Installing the desktop app…',
}

/**
 * The server refuses this client until it updates. Rendered in place of the
 * whole dashboard, never dismissible; the way out is updating, another
 * server, or a reload.
 */
export function UpdateGate({ client = api }: { client?: Api }) {
  const caps = useCapability()
  const cli = useCommandName()
  const required = useStore((s) => s.updateRequired)
  const update = useStore((s) => s.update)
  const build = useStore((s) => s.clientBuild)
  const held = useStore((s) => s.restartHeld)
  const link = useStore((s) => s.linkStatus)
  const target = useStore(useShallow(clientTarget))
  const cancelled = useStore((s) => (s.clientApply.name === 'cancelled' ? s.clientApply.detail : ''))
  const [switchError, setSwitchError] = useState<string | null>(null)
  const detailsRef = useRef<HTMLPreElement>(null)
  const headingRef = useRef<HTMLHeadingElement>(null)
  useEffect(() => headingRef.current?.focus(), [])

  const clientVersion = required?.client_version || update?.cli.version || ''
  const serverVersion = required?.server_version || update?.server_version || ''
  const minimum = required?.min_client_version || update?.min_client_version || serverVersion
  const reason =
    required?.message ||
    `this cloudfield is ${clientVersion} and the server runs ${serverVersion}; update this client first, then retry`
  const command = manualCommand(update)
  const cannotSelfUpdate = update !== null && update.can_self_update !== true
  const release = installTarget(update, true)
  const canApply = !cannotSelfUpdate && caps.hasLocal('update.apply') && update?.install_method !== 'manual'
  // The running gateway keeps the binary it started with until it restarts.
  const desktop = desktopBridge() !== undefined
  const afterTerminal: ReactNode = desktop ? (
    'Then quit and reopen the desktop app.'
  ) : (
    <>
      Then restart <code className="font-code">{cli} gui</code> and reload this page.
    </>
  )
  const busy = target.state === 'applying' || target.state === 'restarting'
  const automatic = useStore((s) => s.autoUpdating) && busy
  const error = target.state === 'failed' ? target.error : ''
  const others = savedServers(link).filter((server) => !server.active)
  const details = [
    `Cloudfield update required`,
    `Server: ${reason}`,
    `This client: ${clientVersion}`,
    `Server version: ${serverVersion}`,
    `Minimum client: ${minimum}`,
    update && cannotSelfUpdate ? manualInstallLine(update, release) : `Manual command: ${command}`,
    ...(error ? [`Update error: ${error}`] : []),
    ...(cancelled ? [`Update cancelled: ${cancelled}`] : []),
  ].join('\n')

  const switchTo = async (name: string) => {
    setSwitchError(null)
    try {
      await switchServer(client, name)
    } catch (err) {
      setSwitchError(message(err))
    }
  }

  return (
    <OutsideFrame>
      <section
        aria-labelledby="update-gate-title"
        className="mx-auto flex w-full max-w-160 min-w-0 flex-col gap-6 px-6 pt-[10vh] pb-12"
      >
        <header className="flex min-w-0 flex-col items-start gap-1.5">
          <IconTile className="mb-2.5 size-8 bg-state-warning-soft text-state-warning shadow-none [&_svg]:size-4">
            <ArrowUpCircle aria-hidden />
          </IconTile>
          <p className="text-ui-sm text-muted">Update required</p>
          <h1 id="update-gate-title" ref={headingRef} tabIndex={-1} className="text-page-title outline-none">
            {automatic ? updatingTitle : 'Update Cloudfield to keep using this server'}
          </h1>
        </header>

        <div className="flex min-w-0 flex-col gap-4">
          <p className="max-w-145 text-ui text-muted">
            The server said: <span className="text-text">{reason}</span>. It accepts clients from {minimum}.
            Updating changes only this computer.
          </p>

          {target.state === 'ready_to_restart' ? (
            <div className="flex flex-col items-start gap-2 rounded-card bg-canvas p-4 shadow-card">
              <p className="font-medium">Cloudfield {target.latest} is installed.</p>
              {desktop ? (
                <p className="text-ui-sm text-muted">Quit and reopen the desktop app to use it.</p>
              ) : (
                <>
                  <p className="text-ui-sm text-muted">
                    This dashboard is still served by the old <code className="font-code">{cli} gui</code>. Stop it,
                    start it again, then reload.
                  </p>
                  <Button size="sm" onClick={() => window.location.reload()}>Reload</Button>
                </>
              )}
            </div>
          ) : update && cannotSelfUpdate ? (
            <ManualInstall update={update} target={release} />
          ) : (
            <div className="flex flex-col items-start gap-3">
              {held ? (
                <Button onClick={() => void restartClient(useStore, client)}>
                  <RefreshCw aria-hidden />
                  Restart now
                </Button>
              ) : canApply && (
                <Button disabled={busy} onClick={() => void applyClientUpdate(useStore, client)}>
                  {busy ? <Spinner className="text-current" /> : <ArrowUpCircle aria-hidden />}
                  {target.state === 'applying' ? 'Updating…' : target.state === 'restarting' ? 'Relaunching…' : 'Update now'}
                </Button>
              )}
              <div role="status" className="flex w-full flex-col gap-1 text-ui-sm">
                {target.state === 'applying' && (
                  <p className="text-muted">
                    {build?.phase && buildStep[build.phase]
                      ? buildStep[build.phase]
                      : `Downloading and verifying ${target.latest || 'the release'}…`}
                  </p>
                )}
                {target.state === 'restarting' && (
                  <p className="text-muted">{held ? 'Update ready. Restart to finish.' : 'Restarting the dashboard on the new version…'}</p>
                )}
                {update?.auto_blocked && target.state === 'required' && (
                  <p className="break-words text-muted">{notAutomatic} {update.auto_blocked}</p>
                )}
                {error && (
                  <>
                    <p className="flex items-center gap-1.5 font-medium text-state-failed">
                      <CircleAlert className="size-3.5" aria-hidden />
                      The update failed. Nothing on the server changed.
                    </p>
                    <p className={cn(verbatim, 'text-state-failed')}>{error}</p>
                  </>
                )}
                {cancelled && (
                  <>
                    <p className="text-muted">Update cancelled, nothing was changed.</p>
                    <p className="whitespace-pre-wrap break-words font-code text-muted">{cancelled}</p>
                  </>
                )}
              </div>
              {!automatic && (
                <>
                  <p className="text-ui-sm text-muted">
                    {canApply ? 'Or update from a terminal on this computer:' : 'Update from a terminal on this computer:'}
                  </p>
                  <div className="w-full"><CopyableCommand command={command} /></div>
                  <p className="text-ui-sm text-muted">{afterTerminal}</p>
                </>
              )}
            </div>
          )}

          <div className="flex flex-wrap items-center gap-2 border-t border-seam pt-4">
            <CopyButton text={details} source={detailsRef} variant="ghost" size="sm">Copy details</CopyButton>
            <Button size="sm" variant="ghost" onClick={() => window.location.reload()}>
              <RefreshCw aria-hidden />
              Reload
            </Button>
            {others.map((other) => (
              <Button key={other.name} size="sm" variant="ghost" className="max-w-full min-w-0" onClick={() => void switchTo(other.name)}>
                <span className="truncate">Switch to {other.label}{other.addr && ` (${other.addr})`}</span>
              </Button>
            ))}
          </div>
          {switchError && <p className={cn(verbatim, 'text-state-failed')}>{switchError}</p>}
          <pre ref={detailsRef} aria-hidden className="sr-only">{details}</pre>
        </div>
      </section>
    </OutsideFrame>
  )
}
