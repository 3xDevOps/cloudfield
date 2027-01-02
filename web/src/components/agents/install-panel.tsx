import { type ReactNode, useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { ShownInstall } from '@/components/agents/agent-install'
import { Callout } from '@/components/ui/callout'
import { well } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { Spinner } from '@/components/ui/spinner'
import { StatusMark } from '@/components/ui/status-dot'
import { useSecondClock } from '@/lib/clock'
import { formatBytes, formatDuration } from '@/lib/format'
import { prefersReducedMotion } from '@/lib/hooks'
import { cn, focusRingInset } from '@/lib/utils'

const wholeSeconds = (ms: number) => (ms < 10_000 ? `${Math.max(0, Math.floor(ms / 1000))}s` : formatDuration(ms))

/** What the command printed, kept at its end unless the person scrolled up. */
function InstallOutput({ install }: { install: ShownInstall }) {
  const box = useRef<HTMLDivElement>(null)
  const following = useRef(true)
  useLayoutEffect(() => {
    if (box.current && following.current) box.current.scrollTop = box.current.scrollHeight
  }, [install.text])
  return (
    <div
      ref={box}
      role="group"
      aria-label="Install output"
      tabIndex={0}
      onScroll={({ currentTarget: el }) => { following.current = el.scrollHeight - el.scrollTop - el.clientHeight < 16 }}
      className={cn(focusRingInset, 'h-48 overflow-y-auto overscroll-contain px-3 py-2 font-code text-ui-sm leading-5 wrap-anywhere whitespace-pre-wrap text-text')}
    >
      {install.command && <p className="text-muted">$ {install.command}</p>}
      {install.text}
      {!install.text && !install.running && <p className="text-muted">The command printed nothing.</p>}
    </div>
  )
}

const phases = (name: string): Record<NonNullable<ShownInstall['phase']>, [string, string]> => ({
  waiting: ['Waiting for an agent update to end', `An update already running in your Environment ends first. ${name} installs next.`],
  starting: ['Starting your Environment', `Your own sandbox on the server. Its first start can take several minutes, longer on a new server. ${name} installs next.`],
  installing: [`Installing ${name}`, 'Most of this is downloading, which can take a few minutes. It keeps going if you leave.'],
})

/** An install that runs, with its output as it prints; one that ended, folded to a line, or open at its error with `retry`. */
export function InstallPanel({ install, name, retry }: { install: ShownInstall; name: string; retry?: ReactNode }) {
  const [open, setOpen] = useState(false)
  const phase = install.phase ?? 'installing'
  useSecondClock(install.running)
  const panel = useRef<HTMLDivElement>(null)
  useEffect(() => { panel.current?.scrollIntoView({ block: 'nearest', behavior: prefersReducedMotion() ? 'auto' : 'smooth' }) }, [install.running, phase])
  if (!install.running && !install.error) {
    return (
      <Collapsible open={open} onOpenChange={setOpen}>
        <CollapsibleTrigger><StatusMark tone="done" />Installed in {wholeSeconds(install.elapsed)}</CollapsibleTrigger>
        <CollapsibleContent className="pt-2"><div className={well}><InstallOutput install={install} /></div></CollapsibleContent>
      </Collapsible>
    )
  }
  const [title, detail] = phases(name)[phase]
  // One that failed before its command ran printed nothing: the error is all there is.
  if (!install.running && phase !== 'installing') return <Callout tone="failed" role="alert" title="Install failed" actions={retry}>{install.error}</Callout>
  return (
    <div ref={panel} className="flex min-w-0 scroll-my-4 flex-col gap-3">
      {install.error && <Callout tone="failed" role="alert" title="Install failed" actions={retry}>{install.error}</Callout>}
      <div className={cn(well, 'min-w-0 overflow-hidden')}>
        <div className="flex flex-col gap-0.5 border-b border-seam px-3 py-2">
          <div className="flex min-w-0 flex-wrap items-center gap-x-3">
            {install.running
              ? <p role="status" className="flex min-w-0 items-center gap-2 text-ui font-medium text-text"><Spinner />{title}</p>
              : <p className="text-ui font-medium text-text">Output</p>}
            <p className="ml-auto text-ui-sm text-muted tabular-nums">
              {!!install.received && <>{formatBytes(install.received)} received <span className="text-icon-faint">/</span> </>}
              {wholeSeconds(install.running ? Date.now() - install.began : install.elapsed)}
            </p>
          </div>
          {install.running && <p className="text-ui-sm text-muted">{detail}</p>}
        </div>
        {install.command && <InstallOutput install={install} />}
      </div>
    </div>
  )
}
