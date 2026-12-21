import { type ReactNode, useEffect, useRef } from 'react'
import { enhancedSupported, label, ready, signedOutState, supportWords } from '@/components/agents/agent-copy'
import { savedCodexKind } from '@/components/agents/codex-login'
import { CircleAlert, CircleCheck, Ellipsis, LogIn, Play, Plus } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { IconTile } from '@/components/ui/icon-tile'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { StatusDot } from '@/components/ui/status-dot'
import { cn, focusRingInset } from '@/lib/utils'
import type { AgentInfo, AgentLogin } from '@/lib/types'

/** An added login can run the agent while its default login cannot. */
export function usable(agent: AgentInfo, logins?: AgentLogin[] | null, addedRefused?: string | null): boolean {
  if (ready(agent)) return true
  if (!agent.installed || addedRefused) return false
  return !!logins?.some((login) => login.id !== 'default' && login.kind !== undefined && !login.problem)
}

function facts(agent: AgentInfo, inSettings: boolean): string {
  if (inSettings && agent.installed === undefined) return 'Installation unknown'
  if (agent.installed !== true) return 'Not installed'
  const kind = savedCodexKind(agent)
  if (agent.login_problem) return kind ? `${signedOutState(agent)} · ${kind}` : signedOutState(agent)
  if (agent.login_found === undefined) return 'Installed'
  if (inSettings && !agent.login_found && agent.source === 'shipped' && (agent.name === 'claude' || agent.name === 'codex')) {
    return 'Installed · No default login found'
  }
  const login = kind ? `Login found · ${kind}` : agent.login_found ? 'Login found' : 'No login found'
  return `Installed · ${login}`
}

export const agentAction = 'bg-accent text-on-accent hover:not-aria-disabled:bg-(--accent-text) hover:not-aria-disabled:text-on-accent hover:not-aria-disabled:shadow-button-hover'

export function AgentList({
  agents,
  label: listLabel = 'Agents',
  compactAction,
  onSetUp,
  canInstall = true,
  installCli,
  onRun,
  onRemove,
  onSignIn,
  signInOnly,
  settings,
  mode,
  summary,
  selected,
  warning,
  below,
  logins,
  addedRefused,
  returnFocusTo,
  primary,
}: {
  agents: AgentInfo[]
  label?: string
  compactAction?: (agent: AgentInfo) => ReactNode
  onSetUp?: (agent: AgentInfo) => void
  canInstall?: boolean
  installCli?: string
  onRun?: (agent: AgentInfo) => void
  onRemove?: (agent: AgentInfo) => void
  /** Signs the agent's default login in, where it has a login command. */
  onSignIn?: (agent: AgentInfo) => void
  /** Limits onSignIn to the agent of this name; the others keep Log in. */
  signInOnly?: string
  /** The Agents page groups installed agents and puts their settings after the main action. */
  settings?: (agent: AgentInfo, runnable: boolean, recovery: ReactNode) => ReactNode
  mode?: (agent: AgentInfo) => ReactNode
  summary?: (agent: AgentInfo) => ReactNode
  selected?: string
  warning?: (agent: AgentInfo) => string | undefined
  below?: (agent: AgentInfo) => ReactNode
  /** The agent's logins, where it keeps added ones. */
  logins?: (agent: AgentInfo) => AgentLogin[] | undefined
  addedRefused?: (agent: AgentInfo) => string | null | undefined
  returnFocusTo?: string
  primary?: string
}) {
  const list = useRef<HTMLUListElement>(null)
  useEffect(() => {
    if (!returnFocusTo) return
    const actions = list.current?.querySelectorAll<HTMLElement>('[data-agent-action]') ?? []
    const target = Array.from(actions).find((action) => action.dataset.agentAction === returnFocusTo)
    if (target) (target.querySelector('button') ?? target).focus()
  }, [returnFocusTo])
  const List = settings ? 'ul' : InsetList
  return (
    <List ref={list} aria-label={listLabel} className={settings ? '@container/list min-w-0' : undefined}>
      {agents.map((agent) => {
        const name = label(agent)
        const glyph = agent.glyph ?? agent.name
        const installed = agent.installed === true
        const shown = logins?.(agent)
        const available = usable(agent, shown, addedRefused?.(agent))
        const runnable = available && onRun
        const removable = onRemove && (agent.source === 'member' || installed)
        const setup = canInstall || (installed && agent.source === 'shipped') ? onSetUp : undefined
        const signIn = onSignIn && installed && agent.login_command && (!signInOnly || agent.name === signInOnly) ? onSignIn : undefined
        const signInWords = agent.login_problem ? 'Sign in again' : 'Sign in'
        const problem = installed && agent.login_problem
        const recover = runnable && signIn && problem
        // The server signs this agent in nowhere: the action gives its reason, and is no main action.
        const refused = !runnable && !!signIn && !!agent.sign_in_refused
        const action = runnable ? 'Run' : refused ? 'See why' : signIn ? signInWords : installed ? 'Log in' : 'Set up'
        const accent = settings && installed && (runnable || signIn) && !refused
        const button = (runnable || signIn || setup) && (
          <Button
            size={settings ? 'md' : 'sm'}
            variant={accent ? 'ghost' : agent.name === primary && !recover && !refused ? 'primary' : 'secondary'}
            className={settings ? cn(
              'h-11 min-w-21 coarse:min-h-11',
              installed ? 'gap-2 px-3.5 font-semibold @min-[27rem]/list:h-8.5 @min-[27rem]/list:min-w-20' : 'sm:h-8',
              accent && agentAction,
            ) : undefined}
            data-agent-action={agent.name}
            aria-label={refused ? `See why ${name} sign-in is unavailable` : !runnable && signIn ? `${signInWords} to ${name}` : `${action} ${name}`}
            onClick={() => (runnable ? onRun(agent) : signIn ? signIn(agent) : setup?.(agent))}
          >
            {settings && runnable && <Play className="size-4" />}
            {settings && !runnable && signIn && !refused && <LogIn className={cn('size-4', problem && '@min-[27rem]/list:@max-[32rem]/list:hidden')} />}
            {settings && !installed && <Plus className="size-4" />}
            {action}
          </Button>
        )
        const more = ((runnable && setup) || removable) && (
          <Menu>
            <MenuTrigger asChild>
              <Button size="icon" variant="ghost" label={`More for ${name}`} className={settings ? 'size-11 coarse:min-h-11 coarse:min-w-11 @min-[27rem]/list:size-8.5' : undefined}>
                <Ellipsis />
              </Button>
            </MenuTrigger>
            <MenuContent align="end">
              {runnable && setup && <MenuItem onSelect={() => setup(agent)}>Set up again</MenuItem>}
              {removable && <MenuItem onSelect={() => onRemove(agent)}>Remove…</MenuItem>}
            </MenuContent>
          </Menu>
        )
        const support = <span aria-label={enhancedSupported(agent) ? 'Supports Standard and Enhanced' : 'Supports Standard only'}>{supportWords(agent)}</span>
        if (!settings) {
          return (
            <InsetListItem
              key={agent.name}
              className={cn('flex-wrap gap-y-2', compactAction && focusRingInset)}
              data-agent-action={compactAction && agent.name}
              tabIndex={compactAction && -1}
            >
              <IconTile className="size-8"><AgentGlyph agent={glyph} colored className="size-5" /></IconTile>
              <span className={cn('flex flex-1 flex-col', compactAction ? 'min-w-0 basis-36 wrap-anywhere' : 'min-w-48')}>
                <span className={cn('text-ui font-medium text-text', !compactAction && 'truncate')}>{name}</span>
                <span className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-ui-sm text-muted">
                  <span className={compactAction ? 'inline-flex min-w-0 items-center gap-1.5' : 'contents'}>
                    <StatusDot tone={problem ? 'needs-you' : available ? 'done' : 'neutral'} />
                    <span>{facts(agent, !!compactAction)}</span>
                  </span>
                  <span className={compactAction ? 'inline-flex items-center gap-1.5' : 'contents'}>
                    <span aria-hidden>·</span>
                    {support}
                  </span>
                </span>
                {problem && <span className="font-code text-ui-sm break-words text-muted">{problem}</span>}
              </span>
              {compactAction ? compactAction(agent) : <span className="ml-auto flex flex-wrap items-center justify-end gap-2 max-sm:order-1">{button}</span>}
              {more}
            </InsetListItem>
          )
        }
        if (!installed) {
          return (
            <li key={agent.name} className="flex min-w-0 items-center gap-4 py-3 sm:min-h-20 @max-[19rem]/list:gap-2">
              <span className="grid w-8 shrink-0 place-items-center sm:w-9">
                <AgentGlyph agent={glyph} colored className="size-6.5 sm:size-7.5" />
              </span>
              <div className="flex min-w-0 flex-1 flex-col text-ui-sm wrap-anywhere text-muted sm:gap-0.5">
                <span className="text-prose font-medium text-text sm:font-semibold">{name}</span>
                {support}
                {installCli && agent.source === 'shipped' && (
                  <code className="mt-1 font-code text-text select-all">{installCli} agent add {agent.name}</code>
                )}
              </div>
              {button}
              {more}
            </li>
          )
        }
        const issue = warning?.(agent)
        const needsLogin = !available || !!problem || !!issue
        const StateIcon = needsLogin ? CircleAlert : CircleCheck
        const status = problem
          ? shown && shown.length > 1 ? `default login ${signedOutState(agent).toLowerCase()}` : signedOutState(agent)
          : !available ? 'No login found' : issue ?? (agent.login_found === undefined ? 'Installed' : onRun ? 'Ready' : 'Login found')
        return (
          <li key={agent.name} className={cn(
            'grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1.5 border-t border-seam py-3.5 @max-[19rem]/list:grid-cols-1',
            '@min-[27rem]/list:grid-cols-[minmax(0,1fr)_auto_auto] @min-[27rem]/list:gap-x-2.5 @min-[27rem]/list:gap-y-2 @min-[27rem]/list:py-6',
            selected === agent.name && 'relative -mx-6 border-transparent bg-chrome px-6 before:absolute before:inset-y-0 before:left-0 before:w-0.75 before:bg-accent [&+li]:border-transparent',
          )}>
            <div className="col-start-1 row-start-1 flex min-w-0 items-center gap-3">
              <span className="grid w-9 shrink-0 place-items-center @min-[27rem]/list:w-11">
                <AgentGlyph agent={glyph} colored className="size-8 @min-[27rem]/list:size-9" />
              </span>
              <div className="min-w-0 wrap-anywhere">
                <h3 className="text-title @min-[27rem]/list:text-[length:calc(var(--title-size)+2px)] @min-[27rem]/list:leading-6.5">{name}</h3>
                <div className={cn('flex items-center gap-1.25 text-ui-sm leading-5 font-medium @min-[27rem]/list:mt-0.5', needsLogin ? 'text-state-needs-you' : 'text-state-done')}>
                  <StateIcon aria-hidden className="size-3.5 shrink-0" />{status}
                </div>
              </div>
            </div>
            <div className={cn('col-end-[-1] row-start-1 flex items-center gap-1 @max-[19rem]/list:row-start-2 @max-[19rem]/list:justify-between @min-[27rem]/list:gap-2.5', more && '-mr-2')}>
              {button}
              {more}
            </div>
            <div className="col-span-full flex min-w-0 flex-col gap-2 empty:hidden @min-[27rem]/list:pl-14">
              {problem && problem.toLowerCase() !== status.toLowerCase() && <span className="font-code text-ui-sm wrap-anywhere text-muted">{problem}</span>}
              {summary?.(agent)}
            </div>
            <div className="col-span-full flex min-w-0 flex-wrap items-center justify-between gap-x-4 gap-y-1 @min-[27rem]/list:contents">
              {mode && (
                <div className={cn(
                  'min-w-0 @min-[27rem]/list:col-start-2 @min-[27rem]/list:row-start-1',
                  selected === agent.name && '@min-[27rem]/list:[&_[data-slot=select-trigger]]:bg-canvas',
                )}>
                  {mode(agent)}
                </div>
              )}
              <div className="col-span-full contents min-w-0 flex-wrap items-center gap-x-4 gap-y-1 empty:hidden @min-[27rem]/list:mt-0.5 @min-[27rem]/list:flex @min-[27rem]/list:pl-14">
                {settings(agent, !!runnable, recover && (
                  <Button variant="secondary" className="h-11 coarse:min-h-11 @min-[27rem]/list:h-8.5" aria-label={`Sign in again to ${name}`} onClick={() => signIn(agent)}>Sign in again</Button>
                ))}
              </div>
            </div>
            <div className="col-span-full flex min-w-0 flex-col gap-2 empty:hidden @min-[27rem]/list:pl-14">
              {below?.(agent)}
            </div>
          </li>
        )
      })}
    </List>
  )
}
