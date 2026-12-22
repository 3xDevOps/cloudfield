import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { creditsRefused, firstAutomaticLogin, kindWords, loginAgent, usageLimited } from '@/components/agents/agent-logins'
import { Coins, KeyRound, Plus } from '@/components/icons'
import { Label } from '@/components/ui/label'
import { Checkbox } from '@/components/ui/checkbox'
import { Select, SelectContent, SelectItem, SelectSeparator, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Tooltip } from '@/components/ui/tooltip'
import { note, type Note } from '@/components/launch/launch-note'
import { stationFold } from '@/components/launch/station-fold'
import type { Api } from '@/lib/api'
import { clockTime, message } from '@/lib/format'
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

/** The window of `model`'s own limit a login's current read shows used to `percent` or more. */
function modelWindowAt(provider: UsageProvider | undefined, now: number, model: string, percent = exhaustedPercent) {
  return provider?.status === 'ok' ? modelWindows(currentWindows(provider, now), model).find((window) => window.used_percent >= percent) : undefined
}

function modelRefusal(login: AgentLogin, now: number, model: string) {
  if (!model || !login.model_refusals) return
  const live = Object.entries(login.model_refusals).flatMap(([key, value]) =>
    Date.parse(value.until) > now ? [{ model: key, ...value }] : [])
  return live.find((r) => r.model === model) ?? modelWindows(live, model).sort((a, b) => Date.parse(b.until) - Date.parse(a.until))[0]
}

function refusalNote(login: AgentLogin, provider: UsageProvider | undefined, now: number, model: string) {
  const refusal = modelRefusal(login, now, model)
  if (!refusal) return
  const name = modelWindows(currentWindows(provider, now), model)[0]?.model ??
    (refusal.model.replace(/^claude-/i, '').replace(/^(?:\d+-)+/, '').replace(/[-\s]?\d.*$|\[.*$/, '').replace(/^./, (letter) => letter.toUpperCase()) || model)
  const duration = refusal.known_reset ? `until ${clockTime(refusal.until, now)}` : 'for 30 minutes'
  return { name, words: `At its ${name} limit: Claude refused a launch here. Skipped for ${name} ${duration}.` }
}

/** Whether usage passes one of `logins` over for `model` alone, which nothing is said of until usePayer answers that the logins pay. */
export function modelLimited(logins: AgentLogin[], usage: Record<string, UsageProvider | undefined>, now: number, model: string): boolean {
  return logins.some((login) => modelRefusal(login, now, model) || modelWindowAt(usage[login.id], now, model, Math.min(login.usage_limit ?? 100, exhaustedPercent)))
}

/**
 * What usage calls `model` where no subscription login a launch that asks for it could start on can serve it: every one is read, out of plan
 * usage and off usage credits, and one is out of the model's own limit. The server then falls to a login billed per use, where `perUse` says
 * one it can run on is automatic, and otherwise refuses a launch whose own start is out of the model.
 */
function modelOut({ logins, value, usage = {}, now, model = '', moves, otherAccounts = false, isolated = false }: LoginNotesProps): { model: string; perUse: boolean } | undefined {
  if (!moves || otherAccounts) return undefined
  const picked = logins.find((login) => login.id === value)
  if (value !== '' && (!picked || picked.per_use)) return undefined
  // As the server has it: an added Console login cannot run an Isolated session, the default one can.
  const able = logins.filter((login) => login.automatic && !login.problem && !(isolated && login.id !== 'default' && login.kind === 'console'))
  const perUse = able.some((login) => login.per_use)
  const plans = logins.filter((login) => (login.automatic || login === picked) && !login.per_use)
  const read = plans.map((login) => loginLimit(usage[login.id], now, login.usage_limit, model))
  if (read.some((limit, i) => !modelRefusal(plans[i]!, now, model) && (!limit || limit.own !== undefined || onCredits(plans[i]!, now)))) return undefined
  const start = picked ?? firstAutomaticLogin(able)
  for (const login of plans) {
    if (!perUse && login !== start) continue
    const name = modelWindowAt(usage[login.id], now, model)?.model ?? refusalNote(login, usage[login.id], now, model)?.name
    if (name) return { model: name, perUse }
  }
}

/** What pays in `workspaceID` instead of the member's logins, asked while `enabled`: empty when they pay, undefined until the server says. */
export function usePayer(client: Pick<Api, 'agentLoginState'>, enabled: boolean, workspaceID: string): string | undefined {
  const [read, setRead] = useState<{ workspaceID: string; paidBy?: string }>()
  useEffect(() => {
    if (!enabled || !workspaceID) return
    let live = true
    // Unanswered or refused, nothing is said of the model.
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
 * `otherAccounts`, then whether it can be billed per use, and to whom. */
export function loginNotes(props: LoginNotesProps): Note[] {
  const { logins, value, usage = {}, now, model = '', moves, otherAccounts = false } = props
  const first = logins.find((login) => login.automatic)
  const picked = logins.find((login) => login.id === value)
  if (value !== '' && !picked) return []
  const out = modelOut(props)
  const others = logins.some((login) => login.automatic && login !== picked)
  const start = picked ?? firstAutomaticLogin(logins)
  const refusal = moves && start ? refusalNote(start, usage[start.id], now, model) : undefined
  const pickedLimit = picked && loginLimit(usage[picked.id], now, picked.usage_limit, model)
  const limitModel = refusal?.name ?? pickedLimit?.model
  const limitName = limitModel ? `${limitModel} limit` : 'limit'
  const passedOver = others
    ? ', so the session may start on your first other automatic login with usage left.'
    : otherAccounts
      ? ', and you have no other automatic login, so the session may start on another account with usage left.'
      : ', but you have no other automatic login, so the session starts here.'
  const reach = perUseReach(logins, picked ?? first)
  const never = reach.length ? `: it never moves to ${orList(reach.map((login) => login.name))}` : ''
  // The consequence first: the closed notes line cuts the end off.
  const warning = out && (out.perUse
    ? `Can only start on a login billed per use: no subscription login has ${out.model} usage left.`
    : `Launch may be refused: ${others ? `no login has ${out.model} usage left.` : `at its ${limitName}, and you have no other automatic login.`}`)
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
    ...(refusal ? [note('model-refusal', { tone: 'neutral', title: refusal.words })] : []),
    ...(warning || (help && !refusal) ? [note('login-help', { tone: warning ? 'warning' : 'neutral', title: warning || help })] : []),
    ...(costs.length ? [note('billed', { tone: out?.perUse ? 'warning' : 'neutral', title: 'Billed per use', children: costs.map((line) => <CostLine key={line}>{line}</CostLine>) })] : []),
  ]
}
