import { Gauge, GitBranchPlus } from 'lucide-react'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { ChevronDown, ChevronUp, GitBranch } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { WorkspaceIcon } from '@/components/ui/workspace-icon'
import { accessLabel, asFallback, type Readiness, ReadinessText } from '@/components/launch/account-picker'
import { heldLimits, limitsText, type LimitsDraft, loweredText, parseLimits, RunLimitsFields } from '@/components/launch/run-limits'
import { AgentsError, offersAgents, SubsessionAgents } from '@/components/launch/subsession-agents'
import { type ChildSettings, launchLimitsFeature, type Member, type RunLimits, type Workspace } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useIsSuperAdmin } from '@/store/hooks'

/** `order` stays null, the server's automatic order, until the reader reorders or unticks an account. */
export type Fallback = { off: boolean; order: string[] | null; excluded: string[] }

export const automaticFallback: Fallback = { off: false, order: null, excluded: [] }

function candidates(fallback: Fallback, accounts: Member[], skip: string): string[] {
  const order = fallback.order ?? []
  return [...order, ...accounts.map((member) => member.id).filter((id) => !order.includes(id))].filter((id) => id !== skip)
}

/** Once the list was changed, an account the order does not hold stays unticked until ticked. */
function ticked(fallback: Fallback, id: string): boolean {
  return !fallback.excluded.includes(id) && (!fallback.order || fallback.order.includes(id))
}

/** `logins`: the launch is on an account with several logins, which a session still moves between with every other account unticked. */
export function fallbackParams(fallback: Fallback, accounts: Member[], skip: string, logins = false): { fallback_account_member_ids?: string[]; no_fallback?: boolean } {
  if (fallback.off) return { no_fallback: true }
  if (!fallback.order) return {}
  const ids = candidates(fallback, accounts, skip).filter((id) => ticked(fallback, id))
  if (ids.length) return { fallback_account_member_ids: ids }
  // An empty list reads as automatic on the server; the launch account alone reads as its own logins only.
  return logins ? { fallback_account_member_ids: [skip] } : { no_fallback: true }
}

/** Whether `fallback` names `account` alone: with several logins on that account, its own logins only; else Off. */
export function ownLoginsOnly(fallback: Fallback, accounts: Member[], account: string): boolean {
  const ids = fallbackParams(fallback, accounts, account, true).fallback_account_member_ids
  return ids?.length === 1 && ids[0] === account
}

export function FallbackOptions({
  accounts,
  ownAccountID,
  account,
  logins = false,
  fallback,
  onFallback,
  status,
}: {
  accounts: Member[]
  ownAccountID: string
  account: string
  /**
   * The launch is on the member's own account and it has several logins, which a session also moves between. The dialog's
   * move switch then holds whether it moves at all, and this holds only the other accounts' order, or nothing.
   */
  logins?: boolean
  fallback: Fallback
  onFallback: (fallback: Fallback) => void
  status: (member: Member) => Readiness | null
}) {
  const ids = candidates(fallback, accounts, account)
  const owner = accounts.find((member) => member.id === account)?.display_name ?? account
  const params = fallbackParams(fallback, accounts, account, logins)
  const ownOnly = ownLoginsOnly(fallback, accounts, account)
  const target = fallback.order ? 'the first ticked account, top to bottom, with usage left' : 'the ticked account with the most usage left'
  // Editing the shown list keeps the hidden launch account's place and tick
  // (last, ticked, coming from automatic), and leaves every account it did
  // not show ticked unticked.
  const ordered = (shown: string[]) => {
    const all = fallback.order?.includes(account) ? candidates(fallback, accounts, '') : [...shown, account]
    let next = 0
    return {
      order: all.map((id) => (id === account ? id : shown[next++])),
      excluded: [...fallback.excluded, ...all.filter((id) => !fallback.excluded.includes(id) && !ticked(fallback, id))],
    }
  }
  const move = (index: number, by: number) => {
    const order = [...ids]
    ;[order[index], order[index + by]] = [order[index + by], order[index]]
    onFallback({ ...fallback, ...ordered(order) })
  }
  const toggle = (id: string, on: boolean) => {
    const next = ordered(ids)
    onFallback({ ...fallback, order: next.order, excluded: on ? next.excluded.filter((other) => other !== id) : [...next.excluded, id] })
  }
  if (logins && (ids.length === 0 || params.no_fallback)) return null
  return (
    <Collapsible>
      <CollapsibleTrigger>
        {logins ? (
          <>
            {/* "after your logins" never breaks: shut, it is the one place that says the member's logins come first. */}
            <span className="min-w-0">
              <span className="font-medium">Fallback accounts</span>{' '}
              <span className="text-muted">
                {ownOnly ? <>None, <span className="whitespace-nowrap">your logins only</span></> : <>{params.fallback_account_member_ids ? 'In your order' : 'Most usage left first'}, <span className="whitespace-nowrap">after your logins</span></>}
              </span>
            </span>
          </>
        ) : (
          <>
            <span className="shrink-0 font-medium">Fallback</span>
            <span className="shrink-0 text-muted">{params.no_fallback ? 'Off' : params.fallback_account_member_ids ? 'Ordered' : 'Automatic'}, if</span>
            <span className="min-w-0 truncate text-muted">{owner}</span>
            <span className="shrink-0 text-muted">runs out</span>
          </>
        )}
      </CollapsibleTrigger>
      <CollapsibleContent className="flex flex-col gap-1 pt-2 pl-5">
        {!logins && (
          <label className="flex min-h-7 cursor-pointer items-center gap-2 text-ui coarse:min-h-11">
            <Checkbox checked={!fallback.off} onCheckedChange={(on) => onFallback({ ...fallback, off: on !== true })} />
            Fall back to another account
          </label>
        )}
        {!fallback.off && (
          <>
            {ids.length > 0 && <ul aria-label="Fallback accounts" className={cn('flex flex-col', !logins && 'pl-6')}>
              {ids.map((id, index) => {
                const member = accounts.find((item) => item.id === id)
                const name = member?.display_name ?? id
                return (
                  <li key={id} className="flex min-h-7 min-w-0 items-center gap-1 coarse:min-h-11">
                    <label className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 py-0.5 text-ui">
                      <Checkbox checked={ticked(fallback, id)} onCheckedChange={(on) => toggle(id, on === true)} />
                      <span className="flex min-w-0 flex-col">
                        <span className="flex min-w-0 items-baseline gap-2">
                          <span className="min-w-0 truncate">{name}</span>
                          {member && <span className="shrink-0 text-ui-sm text-muted">{accessLabel(member, ownAccountID)}</span>}
                        </span>
                        {member && <ReadinessText ready={asFallback(status(member))} className="ml-0 max-w-full" />}
                      </span>
                    </label>
                    <Button type="button" variant="ghost" size="icon-sm" label={`Move ${name} up`} disabled={index === 0} onClick={() => move(index, -1)}>
                      <ChevronUp />
                    </Button>
                    <Button type="button" variant="ghost" size="icon-sm" label={`Move ${name} down`} disabled={index === ids.length - 1} onClick={() => move(index, 1)}>
                      <ChevronDown />
                    </Button>
                  </li>
                )
              })}
            </ul>}
            <p className="text-ui-sm text-muted">
              {logins
                ? "Moves at 95% usage at launch, or at the vendor's limit mid-session."
                : `At 95% of ${owner}'s usage at launch, or the vendor's limit mid-session, the session moves to ${target}.`}
            </p>
          </>
        )}
      </CollapsibleContent>
    </Collapsible>
  )
}

export type ChildRunsChoice = '' | 'on' | 'off'

/** Whether this run may start child runs; it follows the member setting until changed, and only a change is sent. */
export function ChildRunsOption({ value, onChange, enabled, settings, readError, unavailable, disabled }: {
  value: ChildRunsChoice
  onChange: (value: ChildRunsChoice) => void
  /** The member setting, unknown until read. */
  enabled: boolean | undefined
  /** The member's whole setting, whose agents the option offers while on. */
  settings?: ChildSettings | null
  /** Why the setting could not be read; the box then sets this run alone. */
  readError?: string | null
  /** Why this run cannot start child runs whatever the setting says. */
  unavailable?: string
  disabled?: boolean
}) {
  const on = !unavailable && (value ? value === 'on' : enabled === true)
  return (
    <div className="flex flex-col gap-1">
      <div className="flex min-h-7 items-center gap-2.5 coarse:min-h-11">
        <Checkbox
          id="launch-child-runs"
          aria-describedby="launch-child-runs-help"
          checked={on}
          disabled={disabled || !!unavailable || (enabled === undefined && !readError)}
          onCheckedChange={(checked) => {
            const next = checked === true
            onChange(enabled !== undefined && next === enabled ? '' : next ? 'on' : 'off')
          }}
        />
        <Label htmlFor="launch-child-runs">Subsessions</Label>
      </div>
      <p id="launch-child-runs-help" className="pl-6.5 text-ui-sm text-muted">
        {unavailable ?? (enabled === undefined ? (readError ? `Could not read your setting: ${readError}` : 'Reading your subsessions setting…') : value ? 'Lets the agent start other agents. This session only.' : 'Lets the agent start other agents.')}
      </p>
      {on && settings && offersAgents(settings) && (
        <>
          <div className="flex min-h-7 items-center gap-3 pl-6.5 coarse:min-h-11">
            <Label htmlFor="launch-child-agents" className="text-muted">Subsession agents</Label>
            <SubsessionAgents id="launch-child-agents" settings={settings} disabled={disabled} />
          </div>
          <div className="pl-6.5"><AgentsError settings={settings} /></div>
        </>
      )}
    </div>
  )
}

/** The session's branch name, sent as typed; blank lets the agent name it. */
export function BranchField({ value, onChange, base, extras, refused, disabled }: {
  value: string
  onChange: (value: string) => void
  /** The branch the session starts from, unknown without a workspace. */
  base: string | undefined
  /** Extra repositories are picked, which keep their automatic names. */
  extras: boolean
  /** The shown launch refusal is for this name. */
  refused: boolean
  disabled?: boolean
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex items-baseline gap-1.5">
        <Label htmlFor="launch-branch" className="flex items-center gap-1.5 text-ui-sm text-muted"><GitBranchPlus aria-hidden className="size-3.5" />New branch name</Label>

      </div>
      <Input
        id="launch-branch"
        aria-describedby="launch-branch-help"
        aria-invalid={refused || undefined}
        className="font-code placeholder:font-sans"
        placeholder="Automatic"
        autoComplete="off"
        autoCapitalize="off"
        spellCheck={false}
        value={value}
        disabled={disabled}
        onChange={(event) => onChange(event.target.value)}
      />
      <p id="launch-branch-help" className="sr-only">
        {value.trim() ? 'Uses this name without adding a prefix.' : base ? <>The agent will name a new branch off <code className="font-code">{base}</code>.</> : 'The agent will name the branch.'}
        {extras && ' Extra repos keep automatic names.'}
      </p>
    </div>
  )
}

/** The workspace a session launches in, as a pill in New session's tools row, with the branch it starts from. */
export function WorkspacePicker({ workspaces, value, onChange, branch, disabled }: {
  workspaces: Workspace[]
  value: string
  onChange: (id: string) => void
  branch?: string
  disabled?: boolean
}) {
  const chosen = workspaces.find((item) => item.id === value)
  return (
    <Select value={chosen ? value : ''} onValueChange={onChange} disabled={disabled}>
      <SelectTrigger look="pill" aria-label="Workspace">
        <SelectValue placeholder="Pick a workspace">
          {chosen && (
            <span className="flex min-w-0 items-center gap-1.5">
              <WorkspaceIcon workspace={chosen} />
              <span className="min-w-0 truncate font-medium">{chosen.name}</span>
              {branch && (
                <span className="flex min-w-0 shrink-[3] items-center gap-1 text-muted">
                  <GitBranch aria-hidden className="size-3" />
                  <code className="min-w-0 truncate font-code text-ui-sm">{branch}</code>
                </span>
              )}
            </span>
          )}
        </SelectValue>
      </SelectTrigger>
      <SelectContent className="w-72 max-w-[calc(100vw-16px)]">
        {workspaces.map((item) => (
          <SelectItem key={item.id} value={item.id} textValue={item.name} detail={<code className="font-code">{item.base_branch}</code>}>
            <span className="flex min-w-0 items-center gap-2"><WorkspaceIcon workspace={item} /><span className="min-w-0 truncate">{item.name}</span></span>
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

export function WorkspaceLine({ workspace }: { workspace: Workspace | undefined }) {
  return (
    <p aria-label="Target workspace" className="flex min-w-0 items-center gap-1.5 text-ui-sm text-muted">
      {workspace ? (
        <>
          <GitBranch aria-hidden className="size-3.5 shrink-0" />
          <span className="min-w-0 truncate">
            <span className="text-text">{workspace.name}</span> from <code className="font-code">{workspace.base_branch}</code>
          </span>
        </>
      ) : (
        'Pick a workspace in the sidebar first.'
      )}
    </p>
  )
}

/** The run's own limits, collapsed until opened; an empty field follows the server's limit. */
export function RunLimitsOption({ value, onChange, effective, disabled }: {
  value: LimitsDraft
  onChange: (value: LimitsDraft) => void
  /** What a run with no override gets, unknown until read. */
  effective: RunLimits | undefined
  disabled?: boolean
}) {
  const parsed = parseLimits(value)
  const superAdmin = useIsSuperAdmin()
  const holds = useStore((s) => !!s.info?.features?.includes(launchLimitsFeature))
  const ceiling = holds && !superAdmin ? effective : undefined
  const held = parsed.limits && ceiling ? heldLimits(parsed.limits, ceiling) : parsed.limits
  const summary = held ? limitsText(held) : ''
  const lowered = parsed.limits && ceiling ? loweredText(parsed.limits, ceiling) : ''
  const help = lowered
    ? `This session gets ${lowered}: that is the server limit. A super admin can raise it in Settings > Server > Session limits.`
    : !holds
      ? 'Empty fields use the server limit, shown in grey.'
      : superAdmin
      ? 'Empty fields use the server limit, shown in grey. As a super admin you may go above it.'
      : 'Up to the server limit, shown in grey. Empty fields use it.'
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button type="button" variant="ghost" size="sm" className="min-w-0"><Gauge aria-hidden />
        <span className="font-medium">Session limits</span>
        {summary && <span className="min-w-0 truncate text-muted">{summary}</span>}
        </Button>
      </PopoverTrigger>
      <PopoverContent aria-label="Session limits" className="flex flex-col gap-2">
        <RunLimitsFields idPrefix="launch-limit" value={value} onChange={onChange} placeholders={effective} disabled={disabled} />
        <p className={parsed.error ? 'text-ui-sm text-state-failed' : lowered ? 'text-ui-sm text-state-warning' : 'text-ui-sm text-muted'} role={parsed.error ? 'alert' : 'status'}>
          {parsed.error ?? help}
        </p>
      </PopoverContent>
    </Popover>
  )
}
