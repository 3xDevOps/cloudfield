import { signedOutState, signedOutTitle } from '@/components/agents/agent-copy'
import { Ellipsis, Plus } from '@/components/icons'
import { LaunchNote } from '@/components/launch/launch-note'
import { agentLabel } from '@/components/launch/modes'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { FormField } from '@/components/ui/form-field'
import { Select, SelectContent, SelectItem, SelectSeparator, SelectTrigger, SelectValue } from '@/components/ui/select'
import type { AgentInfo } from '@/lib/types'
import { cn } from '@/lib/utils'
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

export const installMore = '@install'

/** The agents a launch can pick: installed ones, those that can launch first, then the server-defined custom agent. */
export function agentRows(agents: AgentInfo[], owner: string | undefined, picked: PickedLogin | undefined) {
  const sorted = agents.filter((agent) => agent.installed).sort((a, b) => rank(a) - rank(b))
  return [
    ...sorted.map((agent) => {
      const problem = agent.name === picked?.agent ? picked.problem : agent.login_problem
      return { name: agent.name, glyph: agent.glyph ?? agent.name, label: agentLabel(agent, agent.name), status: status(agent, owner, picked), title: agent.login_missing ? needsLogin(owner, false) : problem || status(agent, owner, picked), warns: Boolean(problem), enabled: launchable(agent) }
    }),
    { name: customAgent, glyph: customAgent, label: customAgent, status: 'Server-defined', title: 'Server-defined', warns: false, enabled: true },
  ]
}

/** `onSetUp` makes the last entry Install more agents…, which calls it and picks nothing. `look="more"` draws the trigger
 * as a small pill with the More icon, named `label`, for a row that shows the chosen agent itself. */
export function AgentPicker({
  label,
  agents,
  value,
  onChange,
  onSetUp,
  owner,
  picked,
  look = 'field',
  disabled = false,
}: {
  label: string
  agents: AgentInfo[]
  value: string
  onChange: (name: string) => void
  onSetUp?: () => void
  owner?: string
  picked?: PickedLogin
  look?: 'field' | 'more'
  disabled?: boolean
}) {
  const rows = agentRows(agents, owner, picked)
  const chosen = rows.find((row) => row.name === value)
  const more = look === 'more'
  const word = chosen?.status
  const trigger = more ? (
    // The rail beside it shows the choice, so the pill shows only the More icon, without the list chevron.
    <SelectTrigger look="pill" aria-label={label} className="coarse:min-w-11 coarse:justify-center [&>svg:last-child]:hidden">
      <Ellipsis aria-hidden className="size-3.5 text-icon-faint" />
    </SelectTrigger>
  ) : (
    <SelectTrigger className="w-full min-w-0">
      <SelectValue placeholder="Pick an agent">
        {chosen && (
          <span className="flex min-w-0 items-center gap-2">
            <AgentGlyph agent={chosen.glyph} colored={chosen.enabled} className="size-4" />
            <span className="min-w-0 truncate">{chosen.label}</span>
            {word && <span title={chosen.title} className={cn('max-w-[60%] truncate text-ui-sm ml-auto', chosen.warns ? 'text-state-warning' : 'text-muted')}>{word}</span>}
          </span>
        )}
      </SelectValue>
    </SelectTrigger>
  )
  return (
    <Select value={value} onValueChange={(next) => (next === installMore ? onSetUp?.() : onChange(next))} disabled={disabled}>
      {more ? trigger : <FormField label={label}>{trigger}</FormField>}
      <SelectContent className={more ? 'w-80 max-w-[calc(100vw-16px)]' : 'max-w-(--radix-select-trigger-width)'}>
        {rows.map((row) => (
          <SelectItem key={row.name} value={row.name} disabled={!row.enabled} detail={row.status ? <span title={row.title} className={cn(row.warns && 'text-state-warning')}>{row.status}</span> : undefined}>
            <span className="inline-flex items-center gap-2">
              <AgentGlyph agent={row.glyph} colored={row.enabled} className="size-4" />
              {row.label}
            </span>
          </SelectItem>
        ))}
        {onSetUp && <InstallMoreItem />}
      </SelectContent>
    </Select>
  )
}

/** The last entry of an Agent list; route its value, `installMore`, to setup so it picks nothing. */
export function InstallMoreItem() {
  return (
    <>
      <SelectSeparator />
      {/* Typing on a closed Radix select picks the first item whose textValue starts with the keys; no key types a newline. */}
      <SelectItem value={installMore} textValue={'\n'}><span className="inline-flex items-center gap-2"><Plus aria-hidden className="size-3.5 text-muted" />Install more agents…</span></SelectItem>
    </>
  )
}

export function RefusalNotes({ agents, accountName, accountPlace }: { agents: AgentInfo[]; accountName: string; accountPlace: string }) {
  const loggedOut = agents.filter((agent) => agent.installed && agent.login_missing)
  const ownOnly = agents.filter((agent) => agent.installed && agent.own_account_only)
  const unavailable = agents.filter((agent) => agent.installed && agent.unavailable)
  const names = (list: AgentInfo[]) => list.map((agent) => agentLabel(agent, agent.name)).join(', ')
  return (
    <>
      {loggedOut.length > 0 && (
        <LaunchNote tone="warning" title={`${accountName} is not signed in to ${names(loggedOut)} on this account.`}>
          {accountName} signs in from their own Environment terminal; then open New session again.
        </LaunchNote>
      )}
      {ownOnly.length > 0 && (
        <LaunchNote tone="warning" title={`Your own agent definitions run only on your own account: ${names(ownOnly)}.`}>
          Pick your own account under {accountPlace}.
        </LaunchNote>
      )}
      {unavailable.map((agent) => (
        <LaunchNote key={agent.name} tone="warning" title={`${agentLabel(agent, agent.name)} cannot launch on this account: ${agent.unavailable}`} />
      ))}
    </>
  )
}

/** `owner` is the shared account's owner; without it the account is the member's own. `signedIn`: a picked added login signs the agent in. */
export function SignedOutNote({ agent, owner, signedIn = false }: { agent: AgentInfo | undefined; owner?: string; signedIn?: boolean }) {
  const canSignIn = useCanSignIn()
  if (!agent?.installed || !agent.login_problem) return null
  const blocks = agent.login_blocks_launch && !signedIn
  return (
    <LaunchNote
      tone="warning"
      title={signedOutTitle(agent, owner)}
      action={!owner && canSignIn && <Button type="button" size="card" variant="secondary" aria-label={`Sign in to ${agentLabel(agent, agent.name)} again`} hint={`Sign in to ${agentLabel(agent, agent.name)} again`} onClick={() => openSignIn({ agent: agent.name, mode: 'again' })}>Sign in again</Button>}
    >
      <p className="font-code">{agent.login_problem}</p>
      {owner && <p className="mt-0.5">{owner} signs in again on their Agents page or with <code className="font-code">cloudfield agent login {agent.name}</code>.</p>}
      {blocks && <p className="mt-0.5">{owner ? 'Until then a launch here is refused' : 'Until you sign in again, a launch on your default login is refused'}, unless a workspace variable signs the agent in.</p>}
    </LaunchNote>
  )
}
