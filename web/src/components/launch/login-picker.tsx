import { type ReactNode, useEffect, useRef, useState } from 'react'
import { firstAutomaticLogin, kindWords, loginAgent } from '@/components/agents/agent-logins'
import { Coins, KeyRound, Plus } from '@/components/icons'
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

function CostLine({ children }: { children: ReactNode }) {
  return (
    <p className="flex items-start gap-1.5 text-ui-sm text-text">
      <span className="flex h-lh shrink-0 items-center"><Coins aria-hidden className="size-3.5 shrink-0 text-muted" /></span>
      <span className="min-w-0 break-words">{children}</span>
    </p>
  )
}

/**
 * Which of the member's own logins a launch starts on, as a pill in New session's options row; '' lets the server choose.
 * A `value` the list no longer holds shows no choice. `usage` is any login's usage already read, by login id, for its
 * limit state, `model` the one the session asks for. `onAdd` makes the last entry Add a login…, disabled with `addRefused` when the server refuses added logins.
 */
export function LoginPicker({ logins, value, onChange, onAdd, addRefused, defaultBlocked, usage = {}, now, model, disabled }: {
  logins: AgentLogin[]
  value: string
  onChange: (login: string) => void
  onAdd?: () => void
  addRefused?: string
  defaultBlocked?: boolean
  usage?: Record<string, UsageProvider | undefined>
  now: number
  model?: string
  disabled?: boolean
}) {
  const first = firstAutomaticLogin(logins, defaultBlocked, addRefused)
  const known = value === '' || logins.some((login) => login.id === value)
  const detail = (login: AgentLogin) => [kindWords(login), login.per_use && 'billed per use', !login.automatic && 'Automatic off', loginLimit(usage[login.id], now, model)?.words].filter(Boolean).join(' / ')
  // Radix's typeahead on the closed field picks items too, and Add a login… is an action, not a value.
  const listOpen = useRef(false)
  return (
    <Select value={known ? value || automatic : ''} onOpenChange={(open) => { listOpen.current = open }} onValueChange={(next) => next === addLogin ? listOpen.current && onAdd?.() : onChange(next === automatic ? '' : next)} disabled={disabled}>
      <LoginTrigger value={!known ? 'Pick a login' : logins.find((login) => login.id === value)?.name ?? 'Automatic'} />
      <SelectContent className="w-72 max-w-[calc(100vw-16px)]">
        <SelectItem value={automatic} description={first ? `Uses ${first.name}` : undefined}>Automatic</SelectItem>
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
  return `At its ${name} limit: Claude refused a launch here. Limit reported ${duration}.`
}

export function modelLimited(logins: AgentLogin[], usage: Record<string, UsageProvider | undefined>, now: number, model: string): boolean {
  return !!model && logins.some((login) => {
    const provider = usage[login.id]
    return modelRefusal(login, now, model) || (provider?.status === 'ok' && modelWindows(currentWindows(provider, now), model).some((window) => window.used_percent >= exhaustedPercent))
  })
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
  defaultBlocked?: boolean
  addedRefused?: string
}

export function loginNotes({ logins, value, usage = {}, now, model = '', defaultBlocked, addedRefused }: LoginNotesProps): Note[] {
  const login = value ? logins.find((item) => item.id === value) : firstAutomaticLogin(logins, defaultBlocked, addedRefused)
  if (!login) return []
  const provider = usage[login.id]
  const limit = refusalNote(login, provider, now, model) ?? loginLimit(provider, now, model)?.words
  const notes: Note[] = []
  if (limit) notes.push(note('login-limit', { tone: 'warning', title: `${login.name}: ${limit}` }))
  if (login.per_use) notes.push(note('billed', {
    tone: 'neutral', title: 'Billed per use',
    children: <CostLine>{login.name} is billed per use to {login.organization_name || 'your account'}.</CostLine>,
  }))
  return notes
}
