import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { creditsRefused, kindWords, loginAgent, usageLimited } from '@/components/agents/agent-logins'
import { Coins, KeyRound, Plus } from '@/components/icons'
import { Label } from '@/components/ui/label'
import { Checkbox } from '@/components/ui/checkbox'
import { Select, SelectContent, SelectItem, SelectSeparator, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Tooltip } from '@/components/ui/tooltip'
import { note, type Note } from '@/components/launch/launch-note'
import { stationFold } from '@/components/launch/station-fold'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { AgentLogin, UsageProvider } from '@/lib/types'
import { currentWindows, exhaustedPercent, loginLimit, modelWindows } from '@/routes/settings/usage'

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
      <LoginTrigger value={!known ? 'Pick a login' : logins.find((login) => login.id === value)?.name ?? 'Automatic'} />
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

/**
 * The login as a pill on New session's mode line: its key, then the login, which folds away where the line has no
 * room for it whole and is then said by the tooltip.
 */
export function LoginTrigger({ value }: { value: string }) {
  return (
    // On a wrapper, since a trigger takes the tooltip's open state as its own.
    <Tooltip content={`Login: ${value}`}>
      <span className="flex min-w-0">
        <SelectTrigger look="pill" aria-label="Login" fold={stationFold.login} className="coarse:min-w-11 coarse:justify-center">
          <KeyRound aria-hidden className="size-3.5" />
          <span className={stationFold.login}><SelectValue placeholder="Pick a login" /></span>
        </SelectTrigger>
      </span>
    </Tooltip>
  )
}

/** Whether a login at its plan limit keeps its place, since its sessions spend usage credits. */
function onCredits(login: AgentLogin, now: number): boolean {
  return !!login.usage_credits && !usageLimited(login) && !creditsRefused(login, now)
}

/**
 * What usage calls `model` where no subscription login a launch that asks for it could start on can serve it: every one is read, out of plan
 * usage and off usage credits, and one is out of the model's own limit. The server then falls to a login billed per use, where `perUse` says
 * one it can run on is automatic, and otherwise refuses a launch whose own start is out of the model.
 */
export function modelOut({ logins, value, usage = {}, now, model = '', moves, otherAccounts = false, isolated = false }: LoginNotesProps): { model: string; perUse: boolean } | undefined {
  if (!moves || otherAccounts) return undefined
  const picked = logins.find((login) => login.id === value)
  if (value !== '' && (!picked || picked.per_use)) return undefined
  // As the server has it: an added Console login cannot run an Isolated session, the default one can.
  const perUse = logins.some((item) => item.automatic && item.per_use && !item.problem && !(isolated && item.id !== 'default' && item.kind === 'console'))
  const plans = logins.filter((item) => (item.automatic || item === picked) && !item.per_use)
  const read = plans.map((item) => loginLimit(usage[item.id], now, item.usage_limit, model))
  if (read.some((limit, i) => !limit || limit.own !== undefined || onCredits(plans[i]!, now))) return undefined
  const start = picked ?? logins.find((login) => login.automatic)
  const window = plans.filter((item) => perUse || item === start)
    .flatMap((item) => modelWindows(currentWindows(usage[item.id], now), model)).find((item) => item.used_percent >= exhaustedPercent)
  return window && { model: window.model!, perUse }
}

/** What pays in `workspaceID` instead of the member's logins, asked while `enabled`; undefined until the server says. */
export function usePayer(client: Pick<Api, 'agentLoginState'>, enabled: boolean, workspaceID: string): string | undefined {
  const [read, setRead] = useState<{ workspaceID: string; paidBy?: string }>()
  useEffect(() => {
    if (!enabled || !workspaceID) return
    let live = true
    // Unanswered or refused, nothing is said of a start.
    client.agentLoginState(loginAgent, workspaceID).then((list) => live && setRead({ workspaceID, paidBy: list.paid_by }), () => {})
    return () => {
      live = false
      setRead(undefined)
    }
  }, [client, enabled, workspaceID])
  return enabled && read?.workspaceID === workspaceID ? read.paidBy : undefined
}

interface LoginNotesProps {
  logins: AgentLogin[]
  value: string
  usage?: Record<string, UsageProvider | undefined>
  now: number
  model?: string
  moves: boolean
  otherAccounts?: boolean
  isolated?: boolean
}

/** What LoginPicker's choice does: where a session asking for `model` starts and moves, given `moves` and whether it may go to
 * `otherAccounts`, then whether it can be billed per use, and to whom. `paidBy` is usePayer's answer. */
export function loginNotes({ paidBy, ...props }: LoginNotesProps & { paidBy?: string }): Note[] {
  const { logins, value, usage = {}, now, model = '', moves, otherAccounts = false } = props
  const first = logins.find((login) => login.automatic)
  const picked = logins.find((login) => login.id === value)
  if (value !== '' && !picked) return []
  const out = paidBy === '' ? modelOut(props) : undefined
  const others = logins.some((login) => login.automatic && login !== picked)
  const pickedLimit = picked && loginLimit(usage[picked.id], now, picked.usage_limit, model)
  const limitName = pickedLimit?.model ? `${pickedLimit.model} limit` : 'limit'
  const passedOver = others
    ? ', so the session may start on your first other automatic login with usage left.'
    : otherAccounts
      ? ', and you have no other automatic login, so the session may start on another account with usage left.'
      // The server refuses it, unless a workspace variable or Claude Code's settings pay, which this page cannot tell.
      : picked && modelWindows(currentWindows(usage[picked.id], now), model).some((window) => window.used_percent >= exhaustedPercent)
        ? ', but you have no other automatic login, so the launch may be refused.'
        : ', but you have no other automatic login, so the session starts here.'
  const reach = perUseReach(logins, picked ?? first)
  const never = reach.length ? `: it never moves to ${orList(reach.map((login) => login.name))}` : ''
  const none = out?.perUse
    ? `No subscription login has ${out.model} usage left, so the session can only start on a login billed per use.`
    : out && others && `No login has ${out.model} usage left, so the launch may be refused.`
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
  const costs = [
    picked?.per_use && `${picked.name} is billed per use to ${payers([picked])}.`,
    !picked && first?.per_use && `Can start on ${first.name}, billed per use to ${payers([first])}.`,
    moves && reach.length > 0 && `Can move to ${orList(reach.map((login) => login.name))}, billed per use to ${payers(reach)}.`,
  ].filter((line): line is string => !!line)
  return [
    ...(none || help ? [note('login-help', { tone: none ? 'warning' : 'neutral', title: none || help })] : []),
    ...(costs.length ? [note('billed', { tone: 'neutral', title: 'Billed per use', children: costs.map((line) => <CostLine key={line}>{line}</CostLine>) })] : []),
  ]
}
