import { type ReactNode, useEffect, useRef } from 'react'
import { enhancedSupported, label, ready, signedOutState, supportWords } from '@/components/agents/agent-copy'
import { savedCodexKind } from '@/components/agents/codex-login'
import { Ellipsis, LogIn, Play } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { IconTile } from '@/components/ui/icon-tile'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { StatusDot } from '@/components/ui/status-dot'
import { cn } from '@/lib/utils'
import type { AgentInfo, AgentLogin } from '@/lib/types'

/** An added login can run the agent while its default login cannot. */
export function usable(agent: AgentInfo, logins?: AgentLogin[] | null, addedRefused?: string | null): boolean {
  if (ready(agent)) return true
  if (!agent.installed || addedRefused) return false
  return !!logins?.some((login) => login.id !== 'default' && login.kind !== undefined && !login.problem)
}

function facts(agent: AgentInfo, logins: AgentLogin[] | undefined, grouped: boolean): string {
  if (agent.installed !== true) return 'Not installed'
  if (logins && logins.length > 1) return agent.login_problem ? `${logins.length} logins · default login ${signedOutState(agent).toLowerCase()}` : `${logins.length} logins`
  const kind = savedCodexKind(agent)
  if (agent.login_problem) return kind ? `${signedOutState(agent)} · ${kind}` : signedOutState(agent)
  if (agent.login_found === undefined) return 'Installed'
  const login = kind ? `Login found · ${kind}` : agent.login_found ? 'Login found' : 'No login found'
  return grouped ? login : `Installed · ${login}`
}

export function AgentList({
  agents,
  label: listLabel = 'Agents',
  onSetUp,
  canInstall = true,
  installCli,
  onRun,
  onRemove,
  onSignIn,
  settings,
  below,
  logins,
  addedRefused,
  returnFocusTo,
  primary,
}: {
  agents: AgentInfo[]
  label?: string
  onSetUp?: (agent: AgentInfo) => void
  canInstall?: boolean
  installCli?: string
  onRun?: (agent: AgentInfo) => void
  onRemove?: (agent: AgentInfo) => void
  /** Signs the agent's default login in, where it has a login command. */
  onSignIn?: (agent: AgentInfo) => void
  /** The Agents page groups installed agents and puts their settings after the main action. */
  settings?: (agent: AgentInfo, runnable: boolean) => ReactNode
  below?: (agent: AgentInfo) => ReactNode
  /** The agent's logins, where it keeps added ones. */
  logins?: (agent: AgentInfo) => AgentLogin[] | undefined
  addedRefused?: string | null
  returnFocusTo?: string
  primary?: string
}) {
  const list = useRef<HTMLUListElement>(null)
  useEffect(() => {
    if (!returnFocusTo) return
    const actions = list.current?.querySelectorAll<HTMLElement>('[data-agent-action]') ?? []
    Array.from(actions).find((action) => action.dataset.agentAction === returnFocusTo)?.focus()
  }, [returnFocusTo])
  return (
    <InsetList ref={list} aria-label={listLabel} className={settings ? '@container/list' : undefined}>
      {agents.map((agent) => {
        const name = label(agent)
        const installed = agent.installed === true
        const catalog = settings && !installed
        const showCommand = catalog && installCli && agent.source === 'shipped'
        const shown = logins?.(agent)
        const available = usable(agent, shown, addedRefused)
        const runnable = available && onRun
        const removable = onRemove && (agent.source === 'member' || installed)
        const setup = canInstall || (installed && agent.source === 'shipped') ? onSetUp : undefined
        const signIn = onSignIn && installed && agent.login_command ? onSignIn : undefined
        const signInWords = agent.login_problem ? 'Sign in again' : 'Sign in'
        const problem = installed && agent.login_problem
        const recover = runnable && signIn && problem
        const action = runnable ? 'Run' : signIn ? signInWords : installed ? 'Log in' : 'Set up'
        return (
          <InsetListItem key={agent.name} className={cn('flex-wrap gap-y-2', settings && '@container gap-x-1 py-3 @xs/list:gap-x-2')}>
            <IconTile className="size-8">
              <AgentGlyph agent={agent.glyph ?? agent.name} colored className="size-5" />
            </IconTile>
            <span className={cn('flex flex-1 flex-col', settings ? 'min-w-0' : 'min-w-48', catalog && '@3xl/list:contents')}>
              <span className={cn('text-ui font-medium text-text', settings ? 'wrap-anywhere' : 'truncate', catalog && '@3xl/list:min-w-0 @3xl/list:flex-1')}>{name}</span>
              <span className={cn('flex min-w-0 flex-wrap items-center gap-x-1.5 text-ui-sm text-muted', settings && installed && 'flex-nowrap wrap-anywhere', settings && problem && 'text-state-needs-you', catalog && '@3xl/list:order-last @3xl/list:basis-1/2 @3xl/list:pl-3')}>
                {(!settings || installed) && (
                  <>
                    <StatusDot tone={problem ? 'needs-you' : available ? 'done' : 'neutral'} />
                    <span>{facts(agent, shown, !!settings)}</span>
                  </>
                )}
                {!settings && <span aria-hidden>·</span>}
                {(!settings || !installed) && (
                  <span aria-label={enhancedSupported(agent) ? 'Supports Standard and Enhanced' : 'Supports Standard only'}>{supportWords(agent)}</span>
                )}
                {showCommand && (
                  <code className="mt-1 min-w-0 basis-full font-code wrap-anywhere text-text select-all">{installCli} agent add {agent.name}</code>
                )}
              </span>
              {!settings && problem && <span className="font-code text-ui-sm break-words text-muted">{problem}</span>}
            </span>
            <span className={settings ? 'contents' : 'ml-auto flex flex-wrap items-center justify-end gap-2 max-sm:order-1'}>
              {(runnable || signIn || setup) && (
                <Button
                  size={settings ? 'md' : 'sm'}
                  variant={agent.name === primary && !recover ? 'primary' : 'secondary'}
                  className={settings ? cn('min-w-21 coarse:min-w-22 coarse:px-2', (runnable || signIn) && 'justify-start') : undefined}
                  data-agent-action={agent.name}
                  aria-label={!runnable && signIn ? `${signInWords} to ${name}` : `${action} ${name}`}
                  onClick={() => (runnable ? onRun(agent) : signIn ? signIn(agent) : setup?.(agent))}
                >
                  {settings && (runnable ? <Play /> : signIn ? <LogIn className={problem ? 'hidden @xs:block' : undefined} /> : null)}
                  {action}
                </Button>
              )}
            </span>
            {(runnable && setup) || removable ? (
              <Menu>
                <MenuTrigger asChild>
                  <Button size="icon" variant="ghost" label={`More for ${name}`}>
                    <Ellipsis />
                  </Button>
                </MenuTrigger>
                <MenuContent align="end">
                  {runnable && setup && <MenuItem onSelect={() => setup(agent)}>Set up again</MenuItem>}
                  {removable && <MenuItem onSelect={() => onRemove(agent)}>Remove…</MenuItem>}
                </MenuContent>
              </Menu>
            ) : settings && !showCommand && <span aria-hidden className="size-7 shrink-0 coarse:size-11" />}
            {settings && installed && (
              <>
                <div className="flex min-w-0 basis-full flex-wrap items-center gap-2 @md:pl-10 @3xl/list:basis-1/2 @3xl/list:pl-3 [&>button]:min-h-7 coarse:[&>button]:min-h-11">
                  {recover && (
                    <Button variant={agent.name === primary ? 'primary' : 'secondary'} aria-label={`Sign in again to ${name}`} onClick={() => signIn(agent)}>Sign in again</Button>
                  )}
                  {settings(agent, !!runnable)}
                </div>
                <div className="flex min-w-0 basis-full flex-col gap-2 empty:hidden @md:pl-10">
                  {problem && <span className="font-code text-ui-sm wrap-anywhere text-muted">{problem}</span>}
                  {below?.(agent)}
                </div>
              </>
            )}
          </InsetListItem>
        )
      })}
    </InsetList>
  )
}
