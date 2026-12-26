import { signedOutState, signedOutTitle } from '@/components/agents/agent-copy'
import { Ellipsis, Plus } from '@/components/icons'
import { note, quickAction, type Note } from '@/components/launch/launch-note'
import { agentLabel } from '@/components/launch/modes'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { FormField } from '@/components/ui/form-field'
import { Select, SelectContent, SelectItem, SelectSeparator, SelectTrigger, SelectValue } from '@/components/ui/select'
import type { AgentInfo } from '@/lib/types'
import { cn } from '@/lib/utils'
import { openSignIn } from '@/store/sign-in-dialog'

export function launchable(agent: AgentInfo): boolean {
  return agent.installed === true
}

/** Never listed by agent.list; launches only where the deployment pinned it with --agent-definitions. */
export const customAgent = 'custom'

function rank(agent: AgentInfo): number {
  return launchable(agent) ? 0 : 1
}

/** An added login picked in Login: the launch runs on it, not on the default login agent.list speaks of. */
export type PickedLogin = { agent: string; problem?: string }

function status(agent: AgentInfo, picked: PickedLogin | undefined): string {
  if (agent.name === picked?.agent) return picked.problem ? 'Signed out' : 'Ready'
  if (agent.login_problem) return signedOutState(agent)
  if (agent.source !== 'shipped' || agent.login_found === undefined) return ''
  return agent.login_found ? 'Ready' : 'Sign in after launch'
}

export const installMore = '@install'

/** The agents a launch can pick: installed ones, those that can launch first, then the server-defined custom agent. */
export function agentRows(agents: AgentInfo[], picked: PickedLogin | undefined) {
  const sorted = agents.filter((agent) => agent.installed).sort((a, b) => rank(a) - rank(b))
  return [
    ...sorted.map((agent) => {
      const problem = agent.name === picked?.agent ? picked.problem : agent.login_problem
      return { name: agent.name, glyph: agent.glyph ?? agent.name, label: agentLabel(agent, agent.name), status: status(agent, picked), title: problem || status(agent, picked), warns: Boolean(problem), enabled: launchable(agent) }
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
  picked,
  look = 'field',
  disabled = false,
}: {
  label: string
  agents: AgentInfo[]
  value: string
  onChange: (name: string) => void
  onSetUp?: () => void
  picked?: PickedLogin
  look?: 'field' | 'more'
  disabled?: boolean
}) {
  const rows = agentRows(agents, picked)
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

export function signedOutNote(agent: AgentInfo | undefined, signedIn: boolean, canSignIn: boolean): Note | null {
  if (!agent?.installed || !agent.login_problem) return null
  const blocks = agent.login_blocks_launch && !signedIn
  const name = `Sign in to ${agentLabel(agent, agent.name)} again`
  const signIn = canSignIn ? () => openSignIn({ agent: agent.name, mode: 'again' }) : undefined
  return note('signed-out', {
    tone: 'warning',
    title: signedOutTitle(agent),
    action: signIn && <Button type="button" size="card" variant="secondary" aria-label={name} hint={name} onClick={signIn}>Sign in again</Button>,
    quick: signIn && quickAction('Sign in', name, signIn),
    children: (
      <>
        <p className="font-code">{agent.login_problem}</p>
        {blocks && <p className="mt-0.5">Until you sign in again, a launch on your default login is refused, unless a workspace variable signs the agent in.</p>}
      </>
    ),
  })
}
