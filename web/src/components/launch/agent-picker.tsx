import { useState } from 'react'
import { RadioGroup as RadioGroupPrimitive } from 'radix-ui'
import { signedOutState, signedOutTitle } from '@/components/agents/agent-copy'
import { agentLabel } from '@/components/launch/modes'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Label } from '@/components/ui/label'
import { phoneScreen, useMediaQuery } from '@/lib/hooks'
import type { AgentInfo } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { openSignIn, useCanSignIn } from '@/store/sign-in-dialog'

export function launchable(agent: AgentInfo): boolean {
  return agent.installed === true && agent.login_missing !== true && agent.own_account_only !== true && !agent.unavailable
}

/** Never listed by agent.list; launches only where the deployment pinned it with --agent-definitions. */
export const customAgent = 'custom'

function rank(agent: AgentInfo): number {
  return launchable(agent) ? 0 : 1
}

/** Display names run to 64 characters, so `clip` keeps a row's own name in view. */
export function needsLogin(owner = 'the owner', clip = true): string {
  return `Needs ${clip && owner.length > 13 ? `${owner.slice(0, 12)}…` : owner}'s login`
}

/** An added login picked in Login: the launch runs on it, not on the default login agent.list speaks of. */
export type PickedLogin = { agent: string; problem?: string }

function status(agent: AgentInfo, owner: string | undefined, picked: PickedLogin | undefined): string {
  if (agent.login_missing) return needsLogin(owner)
  if (agent.own_account_only) return 'Your account only'
  if (agent.unavailable) return 'Unavailable'
  if (agent.name === picked?.agent) return picked.problem ? 'Signed out' : 'Ready'
  if (agent.login_problem) return signedOutState(agent)
  if (agent.source !== 'shipped' || agent.login_found === undefined) return ''
  return agent.login_found ? 'Ready' : 'Sign in after launch'
}

export function AgentPicker({
  label,
  agents,
  value,
  onChange,
  onSetUp,
  owner,
  picked,
  disabled = false,
}: {
  label: string
  agents: AgentInfo[]
  value: string
  onChange: (name: string) => void
  onSetUp?: () => void
  owner?: string
  picked?: PickedLogin
  disabled?: boolean
}) {
  const phone = useMediaQuery(phoneScreen)
  const [browsing, setBrowsing] = useState(false)
  const sorted = agents.filter((agent) => agent.installed).sort((a, b) => rank(a) - rank(b))
  const rows = [
    ...sorted.map((agent) => {
      const problem = agent.name === picked?.agent ? picked.problem : agent.login_problem
      return { name: agent.name, glyph: agent.glyph ?? agent.name, label: agentLabel(agent, agent.name), status: status(agent, owner, picked), title: agent.login_missing ? needsLogin(owner, false) : problem || status(agent, owner, picked), warns: Boolean(problem), enabled: launchable(agent) }
    }),
    { name: customAgent, glyph: customAgent, label: customAgent, status: 'Server-defined', title: 'Server-defined', warns: false, enabled: true },
  ]
  const chosen = rows.find((row) => row.name === value)
  const collapsed = phone && !browsing && chosen !== undefined
  return (
    <div className="flex flex-col gap-1">
      <div className="flex min-w-0 items-center justify-between gap-2">
        <Label asChild>
          <p>{label}</p>
        </Label>
        {collapsed && (
          <Button type="button" variant="link" size="sm" disabled={disabled} onClick={() => setBrowsing(true)} aria-label={`Change ${label.toLowerCase()}`}>
            Change
          </Button>
        )}
      </div>
      <RadioGroupPrimitive.Root
        aria-label={label}
        value={value}
        onValueChange={(name) => {
          onChange(name)
          setBrowsing(false)
        }}
        disabled={disabled}
        className="flex flex-col"
      >
        {(collapsed ? [chosen] : rows).map((row) => {
          const selected = row.name === value
          return (
            <div
              key={row.name}
              className={cn('flex h-8 min-w-0 items-center rounded-control coarse:h-11', selected ? 'bg-selection' : row.enabled && 'hover:bg-hover-chrome')}
            >
              <RadioGroupPrimitive.Item
                value={row.name}
                disabled={!row.enabled}
                className={cn(focusRingInset, 'flex h-full min-w-0 flex-1 cursor-pointer items-center gap-2 rounded-control px-2 text-left disabled:cursor-not-allowed')}
              >
                <AgentGlyph agent={row.glyph} colored={row.enabled} className="size-4" />
                <span className={cn('min-w-0 truncate text-ui', row.enabled ? 'text-text' : 'text-muted')}>{row.label}</span>
                <span title={row.title} className={cn('ml-auto max-w-[60%] shrink-0 truncate text-ui-sm', selected ? 'text-text' : row.warns ? 'text-state-needs-you' : 'text-muted')}>{row.status}</span>
              </RadioGroupPrimitive.Item>
            </div>
          )
        })}
      </RadioGroupPrimitive.Root>
      {onSetUp && (
        <Button type="button" variant="link" size="sm" className="self-start" disabled={disabled} onClick={onSetUp}>
          Install more agents...
        </Button>
      )}
    </div>
  )
}

export function RefusalNotes({ agents, accountName, accountPlace }: { agents: AgentInfo[]; accountName: string; accountPlace: string }) {
  const loggedOut = agents.filter((agent) => agent.installed && agent.login_missing)
  const ownOnly = agents.filter((agent) => agent.installed && agent.own_account_only)
  const unavailable = agents.filter((agent) => agent.installed && agent.unavailable)
  if (!loggedOut.length && !ownOnly.length && !unavailable.length) return null
  const names = (list: AgentInfo[]) => list.map((agent) => agentLabel(agent, agent.name)).join(', ')
  return (
    <Callout tone="needs-you" role="status">
      {loggedOut.length > 0 && (
        <p>
          {accountName} is not logged in to {names(loggedOut)}, so {loggedOut.length === 1 ? 'it' : 'they'} cannot launch on this account. {accountName} logs in from their own Environment terminal; then open this dialog again.
        </p>
      )}
      {ownOnly.length > 0 && (
        <p>
          Your own agent definitions run only on your own account: {names(ownOnly)}. To launch one, choose your own account under {accountPlace}.
        </p>
      )}
      {unavailable.map((agent) => (
        <p key={agent.name}>
          {agentLabel(agent, agent.name)} cannot launch on this account: {agent.unavailable}
        </p>
      ))}
    </Callout>
  )
}

/** `owner` is the shared account's owner; without it the account is the member's own. `signedIn`: a picked added login signs the agent in. */
export function SignedOutNote({ agent, owner, signedIn = false }: { agent: AgentInfo | undefined; owner?: string; signedIn?: boolean }) {
  const canSignIn = useCanSignIn()
  if (!agent?.installed || !agent.login_problem) return null
  const blocks = agent.login_blocks_launch && !signedIn
  return (
    <Callout
      tone="needs-you"
      role="status"
      title={signedOutTitle(agent, owner)}
      actions={!owner && canSignIn && <Button type="button" size="sm" variant="secondary" aria-label={`Sign in to ${agentLabel(agent, agent.name)} again`} hint={`Sign in to ${agentLabel(agent, agent.name)} again`} onClick={() => openSignIn({ agent: agent.name, mode: 'again' })}>Sign in again</Button>}
    >
      <p className="font-code text-ui-sm">{agent.login_problem}</p>
      {(owner || blocks) && (
        <p className="mt-1">
          {owner && <>{owner} signs in again on their Agents page or with <code className="font-code">cloudfield agent login {agent.name}</code>.</>}
          {blocks && (owner ? ' Until then a launch here is refused' : 'Until you sign in again, a launch on your default login is refused') + ', unless a workspace variable signs the agent in.'}
        </p>
      )}
    </Callout>
  )
}
