import { useEffect, useRef, useState } from 'react'
import { Cable, Copy, ExternalLink, Globe } from '@/components/icons'
import { Button, buttonVariants } from '@/components/ui/button'
import { Code } from '@/components/ui/code'
import { EmptyState } from '@/components/ui/empty-state'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { SectionLabel } from '@/components/ui/section-label'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import { Tooltip } from '@/components/ui/tooltip'
import { api, type LocalForwardStatusResult } from '@/lib/api'
import { copyText } from '@/lib/clipboard'
import { message } from '@/lib/format'
import { forwardCommand, forwardURL, openOnThisComputer, portAddress, refreshForwards, runOnly, runOnlyReason, useForwards } from '@/lib/ports'
import type { DevPort } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useCapability } from '@/store/hooks'
import { CopyButton } from '@/components/ui/copy-button'

const pollEvery = 3000

const nothingListening = 'Nothing in this session is listening on a port yet. Start a server in the Terminal, or ask the agent to, and it appears here.'

export interface Ports {
  forwards?: LocalForwardStatusResult['forwards']
  forwardError?: string
  /** Null until a read answers, and again after one fails. */
  list: DevPort[] | null
  error: string
}

/** The run's listening ports, re-read every three seconds while the caller
 * is mounted, `live` holds and the tab is visible. Null on a server that
 * cannot list them. */
export function usePorts(runID: string, live: boolean): Ports | null {
  const cap = useCapability()
  const enabled = cap.hasMethod('dev.port.list') && live
  const status = useForwards(enabled && cap.hasLocal('forward.status') ? `run:${runID}` : null)
  const [ports, setPorts] = useState<Ports & { runID: string }>()
  useEffect(() => {
    if (!enabled) return
    let mounted = true
    let reading = false
    const read = async () => {
      if (reading || document.hidden) return
      reading = true
      try {
        const result = await api.devPortList({ run_id: runID })
        if (mounted) setPorts({ runID, list: result.ports, error: '' })
      } catch (cause) {
        if (mounted) setPorts({ runID, list: null, error: message(cause) })
      } finally { reading = false }
    }
    void read()
    const timer = setInterval(() => void read(), pollEvery)
    return () => {
      mounted = false
      clearInterval(timer)
    }
  }, [runID, enabled])
  if (!enabled) return null
  const current = ports?.runID === runID ? ports : null
  return { list: current?.list ?? null, error: current?.error ?? '', forwards: status?.forwards, forwardError: status?.error }
}

type Detail =
  | { port: number; kind: 'failed' | 'info'; text: string }
  | { port: number; kind: 'forwarded'; url: string }
  | { port: number; kind: 'command' }

function PortList({ runID, ports, available, onOpen }: {
  runID: string
  ports: Ports
  /** False while the run's Browser cannot open a page. */
  available: boolean
  /** Opens an address in the run's Browser. */
  onOpen: (address: string) => void
}) {
  const cap = useCapability()
  const local = cap.hasLocal('forward.start')
  const site = cap.hasLocal('forward.site')
  const [detail, setDetail] = useState<Detail | null>(null)
  const [forwarding, setForwarding] = useState<number | null>(null)
  const command = useRef<HTMLElement>(null)

  const toggle = async (port: DevPort, stop: boolean) => {
    if (forwarding !== null) return
    setDetail(null)
    setForwarding(port.port)
    try {
      if (stop) await api.localForwardStop(`run:${runID}`, port.port)
      else if (site) await api.localForwardSite(`run:${runID}`, port.port)
      else if (!local) setDetail({ port: port.port, kind: 'command' })
      else if (runOnly(port)) setDetail({ port: port.port, kind: 'info', text: runOnlyReason(port) })
      else {
        const url = await openOnThisComputer(api, runID, port.port)
        if (!cap.hasLocal('forward.status')) setDetail({ port: port.port, kind: 'forwarded', url })
      }
      if (site || local) refreshForwards()
    } catch (cause) {
      setDetail({ port: port.port, kind: 'failed', text: message(cause) })
    } finally {
      setForwarding(null)
    }
  }

  return (
    <div className="flex w-full flex-col gap-2">
      {!available && <p className="text-left text-ui-sm text-muted">The shared browser is unavailable. You can still open a forwarded site on this computer.</p>}
      <ul aria-label="Listening ports" className="flex min-w-0 flex-col gap-2">
        {ports.list?.map((port) => {
          const address = portAddress(port)
          const forward = ports.forwards?.find((item) => item.port === port.port)
          const url = forward && forwardURL(forward)
          const mapped = forward && forward.local_port !== port.port
          return (
            <li key={port.port} className="@container/port flex min-w-0 items-center gap-1">
              <Button
                variant="ghost"
                className={cn('min-w-0 flex-1 justify-start gap-2 px-1.5 font-normal text-text coarse:px-2', forward && 'aria-disabled:opacity-100')}
                aria-label={port.process ? `Open ${address}, ${port.process}` : `Open ${address}`}
                aria-disabled={!available || undefined}
                onClick={() => { if (available) onOpen(forward?.scheme ? `${forward.scheme}://${address}` : address) }}
              >
                <Cable aria-hidden className="text-icon-faint" />
                <span className="flex min-w-0 font-code">
                  <span className={cn('truncate', mapped && 'coarse:@max-[344px]/port:hidden')}>{address.slice(0, address.lastIndexOf(':') + 1)}</span>{port.port}
                </span>
                {mapped && <span className="shrink-0 font-code text-accent">→ {forward.local_port}</span>}
                {port.process && (
                  <span className={cn('min-w-0 flex-1 truncate text-left font-normal text-muted',
                    mapped ? '@max-[330px]/port:hidden coarse:hidden' : 'coarse:@max-[344px]/port:hidden')}>
                    {port.process}
                  </span>
                )}
              </Button>
              {site || forward ? (
                <>
                  <Tooltip content="Forward to this computer">
                    <span className="inline-flex items-center px-1 coarse:px-2">
                      <Switch size="compact" checked={!!forward} aria-label={`Forward to this computer: port ${port.port}`}
                        aria-busy={forwarding === port.port || undefined}
                        className="aria-disabled:cursor-not-allowed aria-disabled:opacity-muted coarse:after:-inset-x-2"
                        disabled={!ports.forwards || (!!forward && !cap.hasLocal('forward.stop'))}
                        aria-disabled={forwarding !== null || undefined}
                        onCheckedChange={(on) => void toggle(port, !on)} />
                    </span>
                  </Tooltip>
                  <Button variant="ghost" size="icon-sm" label={url ? `Copy ${url}` : `Copy local address for port ${port.port}`}
                    disabled={!url} onClick={() => { if (url) void copyText(url, null) }}>
                    {forwarding === port.port ? <Spinner /> : <Copy />}
                  </Button>
                  <Tooltip content="Open on this computer">
                    <a href={url} target="_blank" rel="noreferrer" aria-label={url ?? `Open ${port.port} on this computer`}
                      aria-disabled={!url || undefined} className={buttonVariants({ variant: 'ghost', size: 'icon' })}>
                      <ExternalLink aria-hidden />
                    </a>
                  </Tooltip>
                </>
              ) : (
                <Button
                  variant="ghost"
                  size="icon"
                  label={local ? `Open ${port.port} on this computer` : `Open ${port.port} on your own computer`}
                  hint="Open on this computer"
                  aria-disabled={forwarding !== null || undefined}
                  onClick={() => void toggle(port, false)}
                >
                  {forwarding === port.port ? <Spinner /> : <ExternalLink />}
                </Button>
              )}
            </li>
          )
        })}
      </ul>
      {ports.forwardError && <p role="alert" className="break-words text-ui-sm text-state-failed">{ports.forwardError}</p>}
      {detail && (
        <div role={detail.kind === 'failed' ? 'alert' : 'status'} className={cn('text-ui-sm break-words', detail.kind === 'failed' ? 'text-state-failed' : 'text-muted')}>
          {detail.kind === 'forwarded' ? (
            <>
              Port {detail.port} is forwarded to{' '}
              <a href={detail.url} target="_blank" rel="noreferrer" className="text-accent underline-offset-2 hover:underline">{detail.url}</a>
              {' '}on this computer. To stop it, choose Forward a port… in the session’s More menu.
            </>
          ) : detail.kind === 'command' ? (
            <>
              This dashboard is served by your Cloudfield server, which cannot open a port on your computer. Run this there, then open localhost:{detail.port}.
              <span className="mt-1 block">
                <span className="inline-flex max-w-full items-center gap-1">
                  <Code ref={command}>{forwardCommand(runID, detail.port)}</Code>
                  <CopyButton text={forwardCommand(runID, detail.port)} label="Copy the command" source={command} />
                </span>
              </span>
            </>
          ) : detail.text}
        </div>
      )}
    </div>
  )
}

/** The toolbar's count of listening ports and the list behind it. */
export function PortsControl({ runID, ports, available, onOpen }: {
  runID: string
  ports: Ports | null
  available: boolean
  onOpen: (address: string) => void
}) {
  const [open, setOpen] = useState(false)
  if (!ports) return null
  const count = ports.list?.length ?? 0
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button variant="ghost" size="sm" aria-label={count ? `Ports, ${count} listening` : 'Ports'} hint="Listening ports" className="gap-1.5 px-2 font-normal">
          <Cable />
          <span aria-hidden className="hidden @2xl:inline">Ports</span>
          {count > 0 && <span className="text-text tabular-nums">{count}</span>}
        </Button>
      </PopoverTrigger>
      <PopoverContent data-browser={runID} align="end" className="flex max-h-[var(--radix-popover-content-available-height)] w-[min(396px,calc(100vw-16px))] flex-col gap-2 overflow-y-auto">
        <SectionLabel>Listening in this session</SectionLabel>
        {ports.error ? <p role="alert" className="break-words text-state-failed">{ports.error}</p>
          : !ports.list ? <Spinner label="Reading the session’s ports" />
            : ports.list.length === 0 ? <p className="text-muted">{nothingListening}</p>
              : <PortList key={runID} runID={runID} ports={ports} available={available} onOpen={(address) => { setOpen(false); onOpen(address) }} />}
      </PopoverContent>
    </Popover>
  )
}

/** What the pane shows before a page is open: the listening ports first. */
export function OpenAPage({ runID, ports, onOpen }: { runID: string; ports: Ports | null; onOpen: (address: string) => void }) {
  const beside = useCapability().hasLocal('forward.site')
    ? null
    : <>This browser runs on the server beside the session, so <span className="font-code">localhost</span> is the session’s own app, not your machine.</>
  if (ports?.list?.length) {
    return (
      <EmptyState
        icon={<Globe />}
        title="Open a page"
        className="max-w-md [&>div:last-child]:w-full"
        action={(
          <div className="flex w-full flex-col gap-2 text-left">
            <div className="rounded-card bg-text/3 p-1.5 ring-1 ring-seam ring-inset">
              <PortList key={runID} runID={runID} ports={ports} available onOpen={onOpen} />
            </div>
            {beside && <p className="text-center text-ui-sm text-muted">{beside}</p>}
          </div>
        )}
      >
        Pick a port the session is listening on, or type an address above.
      </EmptyState>
    )
  }
  return (
    <EmptyState icon={<Globe />} title="Open a page">
      {ports?.list ? `${nothingListening} Any other address goes in the field above.` : <>Type an address above and press Enter. {beside}</>}
      {ports?.error && <span role="alert" className="mt-2 block break-words text-state-failed">{ports.error}</span>}
    </EmptyState>
  )
}
