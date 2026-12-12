import { type ComponentProps, type ReactNode, useRef } from 'react'
import { AgentList } from '@/components/agents/agent-list'
import { ArrowDown, CircleAlert, CircleCheck } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { cn, focusRing } from '@/lib/utils'

export function Directory({ agents, headline, attention, detail, settingsPanel, ...actions }: ComponentProps<typeof AgentList> & {
  headline: string
  attention: boolean
  detail: ReactNode
  settingsPanel: ReactNode
}) {
  const gallery = useRef<HTMLHeadingElement>(null)
  const installed = agents.filter((agent) => agent.installed)
  const more = agents.filter((agent) => !agent.installed)
  const first = installed.length === 0
  const split = !first && (!!detail || more.length > 0)
  const title = first ? 'Available agents' : 'More agents'
  const State = attention ? CircleAlert : CircleCheck
  const catalog = more.length > 0 && (
    <section className={cn('px-5 py-6 sm:p-8', !first && 'bg-chrome sm:px-6')}>
      <h2 ref={gallery} tabIndex={-1} className={cn(focusRing, 'mb-4 flex scroll-mt-5 items-center gap-2 text-[length:calc(var(--title-size)+4px)] font-semibold')}>
        {title} <span className="text-(length:--title-size) font-normal text-muted">{more.length}</span>
      </h2>
      {actions.installCli
        ? <p className="mb-3 text-ui text-muted">This gateway cannot install agents. Use the CLI on your computer.</p>
        : first && <p className="mb-3 text-ui text-muted">Install a coding CLI once for all workspaces.</p>}
      <AgentList agents={more} {...actions} label={first ? 'Agents' : title} />
    </section>
  )
  return (
    <div className={cn('mx-auto min-h-full w-full max-w-3xl', split && 'max-w-7xl @min-[900px]/agents:grid',
      detail ? '@min-[900px]/agents:h-full @min-[900px]/agents:grid-cols-2' : '@min-[900px]/agents:grid-cols-[minmax(0,1fr)_minmax(21rem,38%)]')}>
      <div className={cn('min-w-0 pb-6', detail && 'hidden @min-[900px]/agents:block @min-[900px]/agents:overflow-y-auto')}>
        {first && catalog}
        <div className={cn('px-5 sm:px-8', detail && 'sm:px-6')}>
          {!first && (
            <>
              <div className={cn('flex items-center gap-2 py-2.5 @min-[900px]/agents:py-5', attention && 'gap-3 py-4 @min-[900px]/agents:py-8')}>
                <span className={cn('grid shrink-0 place-items-center text-state-done', attention && 'size-10 rounded-full bg-state-needs-you/10 text-state-needs-you @min-[900px]/agents:size-12')}>
                  <State className="size-5 @min-[900px]/agents:size-6" />
                </span>
                <div className={cn('flex min-w-0 flex-wrap items-baseline gap-x-4', attention && 'flex-col')}>
                  <h2 className={cn('text-(length:--title-size) font-semibold @min-[900px]/agents:text-[length:calc(var(--title-size)+4px)]', attention && 'text-[length:calc(var(--title-size)+4px)] @min-[900px]/agents:text-stat')}>{headline}</h2>
                  {!attention && <span className="text-ui-sm text-muted @min-[900px]/agents:text-ui">Available in all workspaces</span>}
                </div>
                {more.length > 0 && !detail && (
                  <Button variant="link" className="ml-auto min-h-11 text-ui-sm @min-[900px]/agents:hidden" aria-label={`More agents (${more.length})`}
                    onClick={() => { gallery.current?.focus(); gallery.current?.scrollIntoView({ block: 'start' }) }}>
                    <ArrowDown />More agents
                  </Button>
                )}
              </div>
              <AgentList agents={installed} {...actions} />
            </>
          )}
          {settingsPanel}
        </div>
      </div>
      {detail ? <div className="min-w-0 bg-chrome px-5 pb-6 sm:px-6 @min-[900px]/agents:overflow-y-auto">{detail}</div> : !first && catalog}
    </div>
  )
}
