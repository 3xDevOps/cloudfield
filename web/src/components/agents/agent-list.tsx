import { type ReactNode, useEffect, useRef } from 'react'
import { enhancedSupported, label, ready, signedOutState, supportWords } from '@/components/agents/agent-copy'
import { savedCodexKind } from '@/components/agents/codex-login'
import { Ellipsis, LogIn, Play, Plus, RotateCw, Trash2, TriangleAlert } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { IconTile } from '@/components/ui/icon-tile'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { StateBadge, StatusMark } from '@/components/ui/status-dot'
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
  if (agent.login_problem) return kind ? `${signedOutState(agent)} / ${kind}` : signedOutState(agent)
  if (agent.login_found === undefined) return 'Installed'
  if (inSettings && !agent.login_found && agent.source === 'shipped' && (agent.name === 'claude' || agent.name === 'codex')) {
    return 'Installed / No default login found'
  }
  const login = kind ? `Login found / ${kind}` : agent.login_found ? 'Login found' : 'No login found'
  return `Installed / ${login}`
}

// Narrow: tile, name, action, menu, with the badge and mode on a second line. From 44rem every row shares the columns.
const row = 'grid min-w-0 grid-cols-[1.75rem_minmax(0,1fr)_auto_auto] items-center gap-x-2.5 gap-y-1.5 py-2.5 pr-2.5 pl-3.5 @min-[44rem]/list:grid-cols-[1.75rem_minmax(0,1fr)_8.5rem_8.5rem_8rem_auto]'
const actionCell = 'col-start-3 row-start-1 flex justify-end @min-[44rem]/list:col-start-5'
const menuCell = 'col-start-4 row-start-1 flex w-7 justify-center coarse:w-11 @max-[44rem]/list:empty:hidden @min-[44rem]/list:col-start-6'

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
    <List
      ref={list}
      aria-label={listLabel}
      className={settings ? '@container/list flex min-w-0 flex-col divide-y divide-seam overflow-hidden rounded-card bg-canvas shadow-card' : undefined}
    >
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
        const button = (runnable || signIn || setup) && (
          <Button
            size="sm"
            variant={agent.name === primary && !recover && !refused ? 'primary' : 'secondary'}
            data-agent-action={agent.name}
            data-launch-opener={runnable ? `agent:${agent.name}` : undefined}
            aria-label={refused ? `See why ${name} sign-in is unavailable` : !runnable && signIn ? `${signInWords} to ${name}` : `${action} ${name}`}
            onClick={() => (runnable ? onRun(agent) : signIn ? signIn(agent) : setup?.(agent))}
          >
            {settings && (runnable ? <Play /> : installed ? !refused && <LogIn /> : <Plus />)}
            {action}
          </Button>
        )
        const more = ((runnable && setup) || removable) && (
          <Menu>
            <MenuTrigger asChild>
              <Button size="icon" variant="ghost" label={`More for ${name}`}>
                <Ellipsis />
              </Button>
            </MenuTrigger>
            <MenuContent align="end">
              {runnable && setup && <MenuItem icon={<RotateCw />} onSelect={() => setup(agent)}>Set up again</MenuItem>}
              {removable && <MenuItem icon={<Trash2 />} tone="danger" onSelect={() => onRemove(agent)}>Remove…</MenuItem>}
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
                    {problem ? <TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" /> : <StatusMark tone={available ? 'done' : 'neutral'} />}
                    <span>{facts(agent, !!compactAction)}</span>
                  </span>
                  <span className={compactAction ? 'inline-flex items-center gap-1.5' : 'contents'}>
                    <span aria-hidden className="text-icon-faint">/</span>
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
        const tile = <IconTile><AgentGlyph agent={glyph} colored className="size-4" /></IconTile>
        if (!installed) {
          return (
            <li key={agent.name} className={row}>
              {tile}
              <div className="col-start-2 row-start-1 flex min-w-0 flex-col text-ui-sm text-muted @min-[44rem]/list:col-end-5">
                <h3 className="truncate text-ui font-medium text-text">{name}</h3>
                {support}
                {installCli && agent.source === 'shipped' && (
                  <code className="mt-1 font-code wrap-anywhere text-text select-all">{installCli} agent add {agent.name}</code>
                )}
              </div>
              <div className={actionCell}>{button}</div>
              <div className={menuCell}>{more}</div>
            </li>
          )
        }
        const issue = warning?.(agent)
        const status = problem
          ? shown && shown.length > 1 ? `default login ${signedOutState(agent).toLowerCase()}` : signedOutState(agent)
          : !available ? 'No login found' : issue ?? (agent.login_found === undefined ? 'Installed' : onRun ? 'Ready' : 'Login found')
        const badge = problem || !available || issue === 'Needs attention' ? <Badge tone="warning">{status}</Badge>
          : <StateBadge tone={issue ? 'working' : 'done'}>{status}</StateBadge>
        return (
          <li key={agent.name} className={cn(row, selected === agent.name && 'bg-selection')}>
            {tile}
            <h3 className="col-start-2 row-start-1 min-w-0 truncate text-ui font-medium text-text">{name}</h3>
            <div className="col-start-2 col-end-[-1] row-start-2 flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 @min-[44rem]/list:contents">
              <div className="flex min-w-0 @min-[44rem]/list:col-start-3 @min-[44rem]/list:row-start-1">{badge}</div>
              {mode && <div className="min-w-0 @min-[44rem]/list:col-start-4 @min-[44rem]/list:row-start-1">{mode(agent)}</div>}
            </div>
            <div className={actionCell}>{button}</div>
            <div className={menuCell}>{more}</div>
            <div className="col-start-2 col-end-[-1] row-start-3 hidden min-w-0 flex-col gap-2.5 has-[>:not(:empty)]:flex @min-[44rem]/list:row-start-2">
              {problem && problem.toLowerCase() !== status.toLowerCase() && <p className="font-code text-ui-sm wrap-anywhere text-muted">{problem}</p>}
              <div className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-2 empty:hidden">
                {settings(agent, !!runnable, recover && (
                  <Button size="sm" variant="secondary" aria-label={`Sign in again to ${name}`} onClick={() => signIn(agent)}>Sign in again</Button>
                ))}
              </div>
              {summary?.(agent)}
              {below?.(agent)}
            </div>
          </li>
        )
      })}
    </List>
  )
}
