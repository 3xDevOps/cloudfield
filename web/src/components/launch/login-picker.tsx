import { LaunchNote } from './launch-note'
import { OptionValue } from './option-value'
import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { creditsRefused, kindWords, loginAgent, usageLimited } from '@/components/agents/agent-logins'
import { Coins, KeyRound, Plus } from '@/components/icons'
import { Label } from '@/components/ui/label'
import { Checkbox } from '@/components/ui/checkbox'
import { Select, SelectContent, SelectItem, SelectSeparator, SelectTrigger, SelectValue } from '@/components/ui/select'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { AgentLogin, UsageProvider } from '@/lib/types'
import { currentWindows, exhaustedPercent, loginLimit, windowFor } from '@/routes/settings/usage'

const automatic = '@automatic'
const addLogin = '@add'

/** The member's own logins, read anew each time `enabled` turns on or `attempt` changes; null while off or reading. `addedRefused` is agent.login.list's added_refused. */
export function useOwnLogins(client: Pick<Api, 'agentLoginState'>, enabled: boolean, attempt = 0, agent = loginAgent): { logins: AgentLogin[] | null; addedRefused: string | null; error: string | null } | null {
  const [read, setRead] = useState<{ attempt: number; logins: AgentLogin[] | null; addedRefused: string | null; error: string | null } | null>(null)
  useEffect(() => {
    if (!enabled) return
    let live = true
    client.agentLoginState(agent).then(
      (list) => live && setRead(list.agent === agent
        ? { attempt, logins: list.logins, addedRefused: list.added_refused || null, error: null }
        : { attempt, logins: null, addedRefused: null, error: 'The server returned logins for another agent.' }),
      (err: unknown) => live && setRead({ attempt, logins: null, addedRefused: null, error: message(err) }),
    )
    return () => {
      live = false
      // A list read before must not stand for the next one: a login removed since would still be offered.
      setRead(null)
    }
  }, [client, enabled, attempt, agent])
  return enabled && read?.attempt === attempt ? read : null
}

function orList(names: string[]): string {
  return names.length < 2 ? names.join('') : `${names.slice(0, -1).join(', ')} or ${names[names.length - 1]}`
}

/** Whom the logins billed per use charge: their organisations where the sign-in named one, else the member's account. */
function payers(logins: AgentLogin[]): string {
  return orList([...new Set(logins.map((login) => login.organization_name || 'your account'))])
}

function CostLine({ children }: { children: ReactNode }) {
  return (
    <p className="flex items-start gap-1.5 text-ui-sm text-text">
      <span className="flex h-lh shrink-0 items-center"><Coins aria-hidden className="size-3.5 shrink-0 text-muted" /></span>
      <span className="min-w-0 break-words">{children}</span>
    </p>
  )
}

/** The one box for whether the session may move to another login, or account with `accounts`; it sets `no_fallback`. */
export function MoveChoice({ accounts, moves, onMoves, disabled }: {
  accounts: boolean
  moves: boolean
  onMoves: (on: boolean) => void
  disabled?: boolean
}) {
  const id = useId()
  return (
    <div className="flex min-h-7 items-center gap-2.5 coarse:min-h-11">
      <Checkbox id={id} checked={moves} disabled={disabled} onCheckedChange={(on) => onMoves(on === true)} />
      <Label htmlFor={id}>{accounts ? 'Move to another login or account when one runs out' : 'Move to another login when one runs out'}</Label>
    </div>
  )
}

/** The automatic logins billed per use a move could reach from the login the session starts on. */
function perUseReach(logins: AgentLogin[], start: AgentLogin | undefined) {
  return logins.filter((login) => login.automatic && login.per_use && login !== start)
}

/** Whether a launch with this Login choice can be billed per use, which LoginPicker spells out in its cost lines. */
export function billedPerUse(logins: AgentLogin[], value: string, moves: boolean) {
  const start = value ? logins.find((login) => login.id === value) : logins.find((login) => login.automatic)
  if (value && !start) return false
  return !!start?.per_use || (moves && perUseReach(logins, start).length > 0)
}

/**
 * Which of the member's own logins a launch starts on, as a pill in New session's options row; '' lets the server choose.
 * A `value` the list no longer holds shows no choice. `usage` is any login's usage already read, by login id, for its
 * limit state, `model` the one the session asks for. `onAdd` makes the last entry Add a login…, disabled with `addRefused` when the server refuses added logins.
 */
export function LoginPicker({ logins, value, onChange, onAdd, addRefused, usage = {}, now, model, disabled }: {
  logins: AgentLogin[]
  value: string
  onChange: (login: string) => void
  onAdd?: () => void
  addRefused?: string
  usage?: Record<string, UsageProvider | undefined>
  now: number
  model?: string
  disabled?: boolean
}) {
  const first = logins.find((login) => login.automatic)
  const known = value === '' || logins.some((login) => login.id === value)
  const detail = (login: AgentLogin) => [kindWords(login), login.per_use && 'billed per use', !login.automatic && 'Automatic off', loginLimit(usage[login.id], now, login.usage_limit, model)?.words].filter(Boolean).join(' / ')
  // Radix's typeahead on the closed field picks items too, and Add a login… is an action, not a value.
  const listOpen = useRef(false)
  return (
    <Select value={known ? value || automatic : ''} onOpenChange={(open) => { listOpen.current = open }} onValueChange={(next) => next === addLogin ? listOpen.current && onAdd?.() : onChange(next === automatic ? '' : next)} disabled={disabled}>
      <SelectTrigger look="pill" aria-label="Login">
        <OptionValue icon={<KeyRound className="size-4" />} caption="Login"><SelectValue placeholder="Pick a login" /></OptionValue>
      </SelectTrigger>
      <SelectContent className="w-72 max-w-[calc(100vw-16px)]">
        <SelectItem value={automatic} description={first ? `Tries ${first.name} first` : undefined}>Automatic</SelectItem>
        {logins.map((login) => (
          <SelectItem key={login.id} value={login.id} description={detail(login)}>{login.name}</SelectItem>
        ))}
        {onAdd && (
          <>
            <SelectSeparator />
            <SelectItem value={addLogin} disabled={!!addRefused} description={addRefused}><span className="inline-flex items-center gap-2"><Plus aria-hidden className="size-3.5 text-muted" />Add a login…</span></SelectItem>
          </>
        )}
      </SelectContent>
    </Select>
  )
}

/** Whether a login at its plan limit keeps its place, since its sessions spend usage credits. */
function onCredits(login: AgentLogin, now: number): boolean {
  return !!login.usage_credits && !usageLimited(login) && !creditsRefused(login, now)
}

/** What usage calls `model` where no login of `logins` can serve it and one is out of that model's own limit, which the server refuses. */
function modelOut(logins: AgentLogin[], usage: Record<string, UsageProvider | undefined>, now: number, model: string): string | undefined {
  if (logins.some((login) => !loginLimit(usage[login.id], now, login.usage_limit, model) || onCredits(login, now))) return undefined
  return logins.flatMap((login) => currentWindows(usage[login.id], now).filter((window) => windowFor(window, model) && window.used_percent >= exhaustedPercent).map((window) => window.model!)).sort()[0]
}

/** What LoginPicker's choice does: where a session asking for `model` starts and moves, given `moves` and whether it may go to `otherAccounts`, and what it can be billed per use. */
export function LoginHelp({ logins, value, usage = {}, now, model = '', moves, otherAccounts = false }: {
  logins: AgentLogin[]
  value: string
  usage?: Record<string, UsageProvider | undefined>
  now: number
  model?: string
  moves: boolean
  otherAccounts?: boolean
}) {
  const first = logins.find((login) => login.automatic)
  const picked = logins.find((login) => login.id === value)
  if (value !== '' && !picked) return null
  const out = moves && !otherAccounts && modelOut(logins.filter((login) => login.automatic || login === picked), usage, now, model)
  if (out) {
    return <LaunchNote tone="warning" title={`No login has ${out} usage left; choose another model`} />
  }
  const pickedLimit = picked && loginLimit(usage[picked.id], now, picked.usage_limit, model)
  const limitName = pickedLimit?.model ? `${pickedLimit.model} limit` : 'limit'
  const passedOver = logins.some((login) => login.automatic && login !== picked)
    ? ', so the session may start on your first other automatic login with usage left.'
    : otherAccounts
      ? ', and you have no other automatic login, so the session may start on another account with usage left.'
      : ', but you have no other automatic login, so the session starts here.'
  const reach = perUseReach(logins, picked ?? first)
  const never = reach.length ? `: it never moves to ${orList(reach.map((login) => login.name))}` : ''
  const help = picked
    ? !moves
      ? `Stays on this login${never}.`
      : pickedLimit
        ? onCredits(picked, now)
          ? `At its ${limitName}, but set to use usage credits: the session starts here, and moves on or stops if Claude refuses.`
          : `At its ${pickedLimit.own === undefined ? '' : `${pickedLimit.own}% `}${limitName}${passedOver}`
        : picked.per_use
          ? "No usage windows: it moves on only if Anthropic reports it out of credit; otherwise it stops with Anthropic's error."
          : 'Moves to your first other automatic login with usage left when this one runs out.'
    : moves
      ? ''
      : `Starts on your first automatic login, even at its limit, and stays on it${never}.`
  return (
    <>
      {help && <p className="text-ui-sm text-muted">{help}</p>}
      {picked?.per_use && <CostLine>{picked.name} is billed per use to {payers([picked])}.</CostLine>}
      {!picked && first?.per_use && <CostLine>Can start on {first.name}, billed per use to {payers([first])}.</CostLine>}
      {moves && reach.length > 0 && <CostLine>Can move to {orList(reach.map((login) => login.name))}, billed per use to {payers(reach)}.</CostLine>}
    </>
  )
}
