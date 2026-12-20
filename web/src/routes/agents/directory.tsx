import { type ComponentProps, type ReactNode, useRef } from 'react'
import { AgentList } from '@/components/agents/agent-list'
import { ArrowDown, TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { StatusMark } from '@/components/ui/status-dot'
import { cn, focusRing } from '@/lib/utils'

const heading = 'flex min-w-0 items-baseline gap-2 text-ui font-medium text-text'
const count = 'text-ui-sm font-normal text-icon-faint tabular-nums'

/** The page's centred column; its title repeats the toolbar's heading, and the phone's top bar shows it instead. */
export function AgentsColumn({ children }: { children: ReactNode }) {
  return (
    <div className="mx-auto flex w-full max-w-235 min-w-0 flex-col gap-8 px-4 py-6 sm:px-6 md:pt-12">
      <p aria-hidden className="text-page-title text-text max-md:hidden">Agents</p>
      {children}
    </div>
  )
}

export function Directory({ agents, notice, headline, mark, detail, settingsPanel, ...actions }: ComponentProps<typeof AgentList> & {
  notice: ReactNode
  headline: string
  mark: 'working' | 'done' | 'needs-you' | 'warning'
  detail: ReactNode
  settingsPanel: ReactNode
}) {
  const gallery = useRef<HTMLHeadingElement>(null)
  const installed = agents.filter((agent) => agent.installed)
  const more = agents.filter((agent) => !agent.installed)
  const first = installed.length === 0
  const title = first ? 'Available agents' : 'More agents'
  const catalog = more.length > 0 && (
    <section className="flex min-w-0 flex-col gap-2.5">
      <h2 ref={gallery} tabIndex={-1} className={cn(focusRing, heading, 'scroll-mt-5 rounded-chip')}>
        {title} <span className={count}>{more.length}</span>
      </h2>
      {actions.installCli
        ? <p className="text-ui text-muted">This gateway cannot install agents. Use the CLI on your computer.</p>
        : first && <p className="text-ui text-muted">Install a coding CLI once for all workspaces.</p>}
      <AgentList agents={more} {...actions} label={first ? 'Agents' : title} />
    </section>
  )
  return (
    <div className={cn('min-h-full w-full', detail && '@min-[900px]/agents:grid @min-[900px]/agents:h-full @min-[900px]/agents:grid-cols-[minmax(0,1fr)_min(50%,40rem)]')}>
      <div className={cn('min-w-0', detail && 'hidden @min-[900px]/agents:block @min-[900px]/agents:overflow-y-auto')}>
        <AgentsColumn>
          {!detail && notice}
          {first && catalog}
          {!first && (
            <section className="flex min-w-0 flex-col gap-2.5">
              <div className="flex min-h-7 items-center gap-2">
                {mark === 'warning' ? <TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" /> : <StatusMark tone={mark} />}
                <h2 className={heading}>{headline}</h2>
                {more.length > 0 && !detail && (
                  <Button variant="quiet" size="sm" className="ml-auto" aria-label={`More agents (${more.length})`}
                    onClick={() => { gallery.current?.focus(); gallery.current?.scrollIntoView({ block: 'start' }) }}>
                    <ArrowDown />More agents
                  </Button>
                )}
              </div>
              <AgentList agents={installed} {...actions} />
            </section>
          )}
          {!first && catalog}
          {settingsPanel}
        </AgentsColumn>
      </div>
      {detail && <div className="min-w-0 px-4 pb-6 sm:px-6 @min-[900px]/agents:overflow-y-auto @min-[900px]/agents:border-l @min-[900px]/agents:border-seam">{notice && <div className="pt-4">{notice}</div>}{detail}</div>}
    </div>
  )
}
