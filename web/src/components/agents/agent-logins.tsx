import { type ReactNode, type Ref, useCallback, useEffect, useId, useRef, useState } from 'react'
import { ArrowDown, ArrowRightLeft, ArrowUp, ArrowUpRight, Ellipsis, LogIn, Pencil, Trash2, TriangleAlert } from '@/components/icons'
import { PerUseBadge } from '@/components/per-use-badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { Slider } from '@/components/ui/slider'
import { StateBadge } from '@/components/ui/status-dot'
import { Switch } from '@/components/ui/switch'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import type { Api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { clockTime, message } from '@/lib/format'
import { handOverFocus, useReturnFocus } from '@/lib/hooks'
import { typedLoginName } from '@/lib/login-name'
import type { AgentLogin, AgentLoginListResult, Member } from '@/lib/types'
import { currentWindows, loginLimit } from '@/routes/settings/usage'
import { cn, focusRing } from '@/lib/utils'
import { useStore } from '@/store'
import { codexBusy } from './codex-login'
import { useCommandName, useUsageCreditsServer, useUsageLimitServer } from '@/store/hooks'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'
import type { Usage } from './agent-usage'
import { LimitLine, LoginMeters } from './login-meters'

/** Agent with automatic login order and sharing. */
export const loginAgent = 'claude'

const loginsGuide = 'https://github.com/3xDevOps/cloudfield/blob/main/docs/agents.md#several-logins'

export type LoginsClient = Pick<Api, 'agentLoginRename' | 'agentLoginRemove' | 'agentLoginOrder' | 'agentLoginAutomatic' | 'agentLoginShare' | 'agentLoginUsageCredits' | 'agentLoginUsageLimit'>

/** The signed-in member's logins, running sign-in and remembered share choice: a read made for another identity never shows. */
export function useAgentLogins(client: Pick<Api, 'agentLoginState'>, enabled: boolean, agent = loginAgent) {
  const identity = useStore((s) => s.identityKey)
  const [read, setRead] = useState<{ identity: string | null; state: AgentLoginListResult | null; error: string | null }>({ identity: null, state: null, error: null })
  // Only the newest read lands, so an older answer arriving last never replaces it.
  const reads = useRef(0)
  // Each caller waits for the newest read, which says whether a list read since the call is now shown.
  const waiting = useRef<((shown: boolean) => void)[]>([])
  const reload = useCallback((): Promise<boolean> => {
    if (!enabled) return Promise.resolve(false)
    const read = ++reads.current
    const at = useStore.getState().identityKey
    const done = new Promise<boolean>((resolve) => waiting.current.push(resolve))
    const settle = (landed: boolean) => {
      for (const resolve of waiting.current.splice(0)) resolve(landed)
    }
    client.agentLoginState(agent).then(
      (state) => {
        if (read !== reads.current) return
        if (state.agent !== agent || (agent === 'codex' && state.sign_in && !state.sign_in.login_id.startsWith('lgn-'))) {
          setRead({ identity: at, state: null, error: 'The server returned an unexpected login list.' })
          settle(false)
          return
        }
        setRead({ identity: at, state, error: null })
        settle(true)
      },
      (err: unknown) => {
        if (read !== reads.current) return
        setRead((current) => ({ identity: at, state: current.identity === at ? current.state : null, error: message(err) }))
        settle(false)
      },
    )
    return done
  }, [client, enabled, agent])
  useEffect(() => { void reload() }, [reload, identity])
  const shown = enabled && read.identity === identity
  const state = shown ? read.state : null
  return { logins: state?.logins ?? null, signIn: state?.sign_in ?? null, shareNew: state?.share_new ?? true, addedRefused: state?.added_refused || null, error: shown ? read.error : null, reload }
}

export function kindWords(login: AgentLogin): string {
  if (login.kind === 'subscription') return login.plan ? `Subscription / ${login.plan}` : 'Subscription'
  if (login.kind === 'console') return 'Console'
  if (login.kind === 'api_key') return 'API key'
  return 'No login found'
}

export function firstAutomaticLogin(logins: AgentLogin[], defaultBlocked?: boolean, addedRefused?: string | null) {
  return logins.find((login) => login.automatic && login.kind && !(login.id === 'default' ? defaultBlocked : addedRefused || login.problem))
}

export function names(members: Member[]): string {
  const list = members.map((member) => member.display_name)
  return list.length < 2 ? list.join('') : `${list.slice(0, -1).join(', ')} and ${list[list.length - 1]}`
}

/** Whom a login billed per use charges: its organisation where the sign-in named one, else the login. */
export function perUsePayer(login: AgentLogin): string {
  return login.organization_name || `login ${login.name}`
}

/** Whose sessions Use for shares lets run on a login, and for one billed per use who is charged. */
/** Who a login on for shares serves, naming them once account.list has: without the closing period. */
export function shareReach(sharedWith: Member[] | null): string {
  return `Sessions of the teammates you share your account with${sharedWith?.length ? ` (${names(sharedWith)})` : ''} can run on this login too`
}

export function shareWords(login: AgentLogin, sharedWith: Member[] | null): string {
  return `${shareReach(sharedWith)}${login.per_use ? `, charged per use to ${perUsePayer(login)}` : ''}.`
}

const unshareableWords = 'A share cannot use this kind of login.'

/** A default login kept as an API key or a Console profile has no file a share mounts. */
function unshareable(login: AgentLogin): boolean {
  return login.id === 'default' && (login.kind === 'api_key' || login.kind === 'console')
}

/**
 * What Use for shares does for a login beyond the switch's own state, or null: teammates never name a login, so only an automatic
 * one reaches them, and a default login kept as an API key or a Console profile has no file a share mounts. `sharedWith` is null until read.
 */
export function reach(login: AgentLogin, sharedWith: Member[] | null): string | null {
  if (!login.shared) return null
  if (unshareable(login)) return unshareableWords
  if (!login.automatic) return 'No new teammate session starts or moves onto it while Automatic is off; one already on it keeps running.'
  return sharedWith?.length ? shareWords(login, sharedWith) : null
}

const creditsLabel = 'Use usage credits'
const creditsDetail = "When this plan's limit is reached, sessions stay on this login and spend its usage credits. Turn usage credits on for this account at claude.ai first."
const creditsNoSubscription = 'Does nothing here: only a Claude subscription login spends usage credits.'

const limitLabel = 'Use only up to'

/** Whether the login's owner set a usage limit below 100%. */
export function usageLimited(login: AgentLogin): boolean {
  return (login.usage_limit ?? 100) < 100
}

const limitHow = `${limitLabel} counts 5 hour and 7 day usage, and a model's own usage for a session that asks for that model. A running session keeps going past it. When no other login has usage left, a session still starts here, unless the plan's own limit of the model it asks for is used up.`

/** Whether a login's row offers its usage limit: one that is no longer a subscription only to set it back. */
function offersLimit(login: AgentLogin): boolean {
  return login.kind === 'subscription' || usageLimited(login)
}

/** What a login's usage limit of `percent` does. */
function limitDetail(login: AgentLogin, percent: number): string {
  if (login.kind !== 'subscription') return 'Does nothing here: only a Claude subscription login has plan usage to limit. Set it back to 100%.'
  if (percent < 100) return `From ${percent}% used, new sessions start on another login with usage left.`
  return login.usage_credits ? 'Sessions start on this login up to its plan limit, then spend usage credits.' : 'Sessions start on this login until its plan limit.'
}

/** What Use usage credits does for a login; while on, also that sessions of teammates it serves spend them. */
function creditsWords(login: AgentLogin, sharedWith: Member[] | null): string {
  if (login.kind !== 'subscription') return creditsNoSubscription
  if (usageLimited(login)) return `No effect while ${limitLabel} is below 100%.`
  if (!login.usage_credits || !login.shared || !login.automatic || !sharedWith?.length) return creditsDetail
  return `${creditsDetail} Sessions of ${names(sharedWith)} here spend them too.`
}

/** Whether a switch or the usage limit is not as it starts, which keeps a lone default login's row on the server. */
export function switchesChanged(login: AgentLogin): boolean {
  return !login.automatic || !login.shared || !!login.usage_credits || usageLimited(login)
}

/** Until when the server passes over a login on usage credits, after Claude refused it at its limit. */
export function creditsRefused(login: AgentLogin, now: number): string | undefined {
  const until = login.credits_refused_until
  return until && Date.parse(until) > now ? until : undefined
}

/** What Automatic does for a login, where it adds a fact: a login billed per use charges for the sessions that move to it. */
export function automaticWords(login: AgentLogin): string | null {
  return login.per_use ? `Sessions can move here when the automatic logins above it run out, charged per use to ${perUsePayer(login)}.` : null
}

/** A login's badge when it is billed per use, naming whom it charges. */
export function LoginPerUseBadge({ login }: { login: AgentLogin }) {
  return login.per_use ? <PerUseBadge title={`Billed per use to ${perUsePayer(login)}`} /> : null
}

function Pending({ label }: { label: string }) {
  const late = usePastDeadline(true)
  return <span role="status" className="text-ui-sm text-muted">{late ? stillWaiting : label}</span>
}

function RenameForm({ login, client, onDone, onFailed, onCancel }: { login: AgentLogin; client: LoginsClient; onDone: () => void; onFailed: () => void; onCancel: () => void }) {
  const [name, setName] = useState(login.name)
  const [busy, setBusy] = useState(false)
  const late = usePastDeadline(busy)
  const [error, setError] = useState<string | null>(null)
  const id = useId()
  return (
    <form
      className="mb-2 flex flex-col gap-1"
      onSubmit={(event) => {
        event.preventDefault()
        setBusy(true)
        setError(null)
        client.agentLoginRename(loginAgent, login.id, name).then(onDone, (err: unknown) => {
          setBusy(false)
          setError(message(err))
          onFailed()
        })
      }}
    >
      <label htmlFor={id} className="sr-only">New name for {login.name}</label>
      <span className="flex flex-wrap items-center gap-2">
        <Input id={id} value={name} autoFocus autoComplete="off" spellCheck={false} className="min-w-28 flex-1" onChange={(event) => setName(typedLoginName(event.target))} />
        <Button size="sm" type="submit" variant="secondary" disabled={busy || !name}>{late ? stillWaiting : busy ? 'Saving…' : 'Save'}</Button>
        <Button size="sm" type="button" variant="ghost" disabled={busy} onClick={onCancel}>Cancel</Button>
      </span>
      {error && <p role="alert" className="font-code text-ui-sm break-words text-state-failed">{error}</p>}
    </form>
  )
}

// The server names the caller's own sessions that hold a login after "your sessions", and points at the CLI to revoke a teammate's share.
const ownSessions = /your sessions (.*?) \(/
const runIDs = /\brun-[0-9a-z]{10}\b/g
const revokeCommand = 'cloudfield account revoke'
const teammateSessions = "of your teammates' sessions"

export function RemoveLogin({ login, client, onChanged, onClose, agent = loginAgent }: { agent?: string; login: AgentLogin; client: LoginsClient; onChanged: () => void; onClose: () => void }) {
  const navigate = useStore((s) => s.navigate)
  const returnFocus = useReturnFocus()
  const [busy, setBusy] = useState(false)
  const late = usePastDeadline(busy)
  const [error, setError] = useState<string | null>(null)
  const go = (...route: Parameters<typeof navigate>) => {
    onClose()
    navigate(...route)
  }
  const runs = [...new Set(ownSessions.exec(error ?? '')?.[1].match(runIDs))]
  const who = [login.email, login.organization_name].filter(Boolean).join(' / ')
  return (
    <AlertDialog open onOpenChange={() => !busy && onClose()}>
      <AlertDialogContent {...returnFocus}>
        <AlertDialogHeader>
          <AlertDialogTitle className="break-words">Remove the login “{login.name}”?</AlertDialogTitle>
          <AlertDialogDescription className="break-words">
            {agent === 'codex'
              ? 'Deletes this private login and its Codex files from Cloudfield. This does not revoke access at OpenAI.'
              : <>{who && <>Signed in as {who}. </>}Deletes this login&apos;s files from the server, so no session starts or moves onto it again. It does not sign the login out at Anthropic: its sign-in stays valid there until Anthropic expires it or you revoke it.</>}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {error !== null && (
          <Callout tone="failed" role="alert" title="Not removed">
            {agent === 'codex' && error.includes('in use') && <p>{codexBusy}</p>}
            {agent === loginAgent && !login.shared && error.includes(teammateSessions) && (
              <p className="mb-1">Use for shares is off, so no teammate&apos;s session starts or moves onto this login now; one already on it holds it until it ends.</p>
            )}
            <span className="font-code">{error}</span>
            {(runs.length > 0 || error.includes(revokeCommand)) && (
              <span className="mt-1 flex flex-wrap gap-x-3">
                {runs.map((id) => <Button key={id} variant="link" size="sm" onClick={() => go('run', { runId: id })}>Open {id}</Button>)}
                {error.includes(revokeCommand) && <Button variant="link" size="sm" onClick={() => go('members')}>Revoke a share on Members</Button>}
              </span>
            )}
          </Callout>
        )}
        <AlertDialogFooter escapeHint={!busy}>
          <AlertDialogCancel disabled={busy}>Cancel</AlertDialogCancel>
          {error === null && <AlertDialogAction
            variant="danger"
            disabled={busy}
            onClick={(event) => {
              event.preventDefault()
              setBusy(true)
              setError(null)
              client.agentLoginRemove(agent, login.id).then(
                () => {
                  onChanged()
                  onClose()
                },
                (err: unknown) => {
                  setBusy(false)
                  setError(message(err))
                  onChanged()
                },
              )
            }}
          >
            {late ? stillWaiting : busy ? 'Removing…' : 'Remove'}
          </AlertDialogAction>}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

/** A login's switch; `detail` says what it does for this login, and `disabled` why it cannot be changed, in its place. */
export function SwitchRow({ label, loginName, detail, disabled, checked, pending = false, onChange }: { label: string; loginName?: string; detail?: string; disabled?: string; checked: boolean; pending?: boolean; onChange: (on: boolean) => void }) {
  const id = useId()
  const said = disabled ?? detail
  return (
    <span className={loginName ? 'grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2' : 'flex min-h-7 items-center justify-between gap-3 coarse:min-h-11'}>
      <span className={loginName ? 'contents' : 'flex min-w-0 flex-col'}>
        <label htmlFor={id} className={cn('text-ui-sm', disabled ? 'text-muted' : 'text-text', loginName && 'flex min-h-7 items-center coarse:min-h-11')}>{label}</label>
        {said && <span id={`${id}-detail`} className={cn('text-ui-sm text-muted', loginName && 'col-span-2 row-start-3')}>{said}</span>}
      </span>
      <span className={loginName ? 'contents' : 'flex shrink-0 items-center gap-2'}>
        {pending && <span className={loginName ? 'col-span-2 row-start-2' : undefined}><Pending label="Saving…" /></span>}
        <Switch
          size="compact"
          id={id}
          checked={checked}
          disabled={disabled !== undefined}
          aria-label={loginName ? `${label}, ${loginName}` : undefined}
          aria-disabled={pending || undefined}
          aria-describedby={said ? `${id}-detail` : undefined}
          className="aria-disabled:cursor-not-allowed aria-disabled:opacity-muted"
          onCheckedChange={(on) => { if (!pending) onChange(on) }}
        />
      </span>
    </span>
  )
}

/** The usage a login's owner lets sessions choose it up to, saved when the slider is let go. */
function UsageLimitRow({ login, pending, onChange }: { login: AgentLogin; pending: boolean; onChange: (percent: number) => void }) {
  const id = useId()
  const stored = login.usage_limit ?? 100
  const [draft, setDraft] = useState<number | null>(null)
  const [saving, setSaving] = useState(pending)
  // A save ends with the list read again, which says what the server keeps.
  if (saving !== pending) {
    setSaving(pending)
    if (!pending) setDraft(null)
  }
  const percent = draft ?? stored
  return (
    <div className="flex flex-col">
      <label htmlFor={id} className="pt-1.5 text-ui-sm text-text">{limitLabel}</label>
      <span className="flex items-center gap-5 text-ui-sm">
        <Slider
          id={id}
          value={percent}
          min={5}
          max={100}
          step={5}
          aria-label={`${limitLabel}, ${login.name}`}
          aria-valuetext={`${percent}%`}
          aria-describedby={`${id}-detail`}
          aria-disabled={pending || undefined}
          onChange={(value) => { if (!pending) setDraft(value) }}
          onRelease={() => {
            if (pending || draft === null) return
            if (draft === stored) setDraft(null)
            else onChange(draft)
          }}
          onCancel={() => { if (!pending) setDraft(null) }}
        />
        <span className="min-w-9 text-right text-text tabular-nums">{percent}%</span>
      </span>
      <span className="grid text-ui-sm">
        <span id={`${id}-detail`} className={cn('col-start-1 row-start-1 text-muted', pending && 'invisible')}>{limitDetail(login, percent)}</span>
        {pending && <span className="col-start-1 row-start-1"><Pending label="Saving…" /></span>}
      </span>
    </div>
  )
}

/**
 * Pending login controls by `<control>:<login id>` (and `order` with the login it moves), and the last refusal.
 * A failure without an answer may hide a committed change, so every outcome reads the list again through `onChanged`.
 */
export function useLoginControls(onChanged: () => Promise<unknown>) {
  const [pending, setPending] = useState<Record<string, string>>({})
  const [error, setError] = useState<string | null>(null)
  const act = (key: string, value: string, call: Promise<unknown>, reread = onChanged) => {
    setPending((current) => ({ ...current, [key]: value }))
    setError(null)
    call.then(reread, (err: unknown) => {
      setError(message(err))
      return reread()
    }).finally(() => setPending(({ [key]: _, ...rest }) => rest))
  }
  return { pending, error, act }
}

/** An added or signed-in-again login's two switches, each saying what it does for this login, live as on its row. */
export function AddedSwitches({ login, sharedWith, client, onChanged }: {
  login: AgentLogin
  sharedWith: Member[] | null
  client: Pick<Api, 'agentLoginAutomatic' | 'agentLoginShare'>
  onChanged: () => Promise<unknown>
}) {
  const { pending, error, act } = useLoginControls(onChanged)
  return (
    <div className="flex flex-col gap-2 pt-1">
      <SwitchRow
        label="Automatic"
        detail={automaticWords(login) ?? 'Sessions can move here when the automatic logins above it run out.'}
        checked={login.automatic}
        pending={`automatic:${login.id}` in pending}
        onChange={(on) => act(`automatic:${login.id}`, '', client.agentLoginAutomatic(loginAgent, login.id, on))}
      />
      <SwitchRow
        label="Use for shares"
        detail={
          unshareable(login) ? unshareableWords
            : !login.automatic ? 'No new teammate session starts or moves onto it while Automatic is off; one already on it keeps running.'
            : login.per_use && !login.shared ? (sharedWith?.length
              ? `Off, because sessions of ${names(sharedWith)} here would be charged per use to ${perUsePayer(login)}. Turn it on to let them run here.`
              : `Off, because a teammate's session here would be charged per use to ${perUsePayer(login)}. Turn it on to let sessions of teammates you share your account with run here.`)
              : shareWords(login, sharedWith)
        }
        checked={login.shared}
        pending={`shared:${login.id}` in pending}
        onChange={(on) => act(`shared:${login.id}`, '', client.agentLoginShare(loginAgent, login.id, on))}
      />
      {error && <p role="alert" className="font-code text-ui-sm break-words text-state-failed">{error}</p>}
    </div>
  )
}

type Control = 'automatic' | 'shared' | 'credits' | 'limit'

function LoginRow({ login, problem, index, count, firstAutomatic, usage, sharedWith, ordering, moving, pending, onMove, onAutomatic, onShare, onCredits, onLimit, unset, onRename, onRemove, onSignIn, signInRefusedBy, renaming }: {
  login: AgentLogin
  /** Why the login cannot sign its agent in, verbatim. */
  problem?: string
  index: number
  count: number
  /** First automatic candidate before the server weighs usage. */
  firstAutomatic: boolean
  usage: Usage | undefined
  sharedWith: Member[] | null
  /** An order call or the read after it is pending, or that read failed: every arrow waits, since the next order is built from the list. */
  ordering: boolean
  /** That call moved this login. */
  moving: boolean
  pending: Partial<Record<Control, true>>
  onMove: (by: number) => void
  onAutomatic: (on: boolean) => void
  onShare: (on: boolean) => void
  /** Absent where the server has no usage-credits switch. */
  onCredits?: (on: boolean) => void
  /** Absent where the server has no usage limit. */
  onLimit?: (percent: number) => void
  /** The only login, with every setting as it starts: the server keeps no row for it and refuses to change one. */
  unset: boolean
  onRename: () => void
  onRemove: () => void
  /** Opens its sign-in, which for a signed-in default login switches its account; absent where no sign-in can run. */
  onSignIn?: () => void
  /** The id of the line saying why the server refuses added logins: an added login's Sign in again shows disabled, described by it. */
  signInRefusedBy?: string
  renaming?: ReactNode
}) {
  const now = Date.now()
  const windows = currentWindows(usage?.provider, now)
  const limit = loginLimit(usage?.provider, now, login.usage_limit)
  // A Console login has no usage windows by design; the server says so with `unsupported`.
  const perUseWindows = login.per_use && !usage?.error && usage?.provider?.status === 'unsupported'
  const usageError = perUseWindows ? undefined : usage?.error ?? (windows.length === 0 ? usage?.provider?.error : undefined)
  // A failed refresh keeps the last windows read, which are not current.
  const staleError = windows.length > 0 && usage?.provider?.status === 'stale' ? usage.provider.error : undefined
  const added = login.id !== 'default'
  const who = [login.email, login.organization_name].filter(Boolean).join(' / ')
  const shares = reach(login, sharedWith)
  const automatic = login.automatic && !firstAutomatic ? automaticWords(login) : null
  const refusedUntil = creditsRefused(login, now)
  const more = useRef<HTMLButtonElement>(null)
  const editing = !!renaming
  useEffect(() => {
    if (editing) return () => {
      if (document.activeElement === document.body) more.current?.focus()
    }
  }, [editing])
  const signInWords = added || problem ? 'Sign in again' : !login.kind ? 'Sign in' : null
  return (
    <li aria-label={`Login ${login.name}`} className="flex min-w-0 flex-col gap-1.5 py-3 wrap-anywhere">
      <div className="flex min-w-0 items-center gap-2">
        <span className="w-4 shrink-0 text-ui-sm text-icon-faint tabular-nums">{index + 1}</span>
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1">
          <span className="text-ui font-medium text-text">{login.name}</span>
          {firstAutomatic && <StateBadge tone="done">Tried first</StateBadge>}
          {login.using_credits_at && <StateBadge tone="working" still>Using usage credits</StateBadge>}
        </div>
        <Button variant="ghost" size="icon" label={`Move ${login.name} up`} disabled={ordering || index === 0} onClick={() => onMove(-1)}>
          <ArrowUp />
        </Button>
        <Button variant="ghost" size="icon" label={`Move ${login.name} down`} disabled={ordering || index === count - 1} onClick={() => onMove(1)}>
          <ArrowDown />
        </Button>
        {added && !editing && (
          <Menu>
            <MenuTrigger asChild>
              <Button ref={more} variant="ghost" size="icon" label={`More for ${login.name}`}><Ellipsis /></Button>
            </MenuTrigger>
            <MenuContent align="end">
              <MenuItem icon={<Pencil />} aria-label={`Rename ${login.name}`} onSelect={onRename}>Rename</MenuItem>
              <MenuItem icon={<Trash2 />} aria-label={`Remove ${login.name}`} tone="danger" onSelect={() => { handOverFocus(more.current); onRemove() }}>Remove</MenuItem>
            </MenuContent>
          </Menu>
        )}
      </div>
      <div className="flex min-w-0 flex-col gap-1.5 pl-6">
        {renaming}
        {moving && <Pending label="Moving…" />}
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-ui-sm text-muted">
          {[kindWords(login), who].filter(Boolean).join(' / ')}
          <LoginPerUseBadge login={login} />
        </div>
        {!added && <span className="text-ui-sm text-muted">Your default login, kept in your home. It cannot be renamed or removed.</span>}
        {problem && <span className="font-code text-ui-sm text-state-warning">{problem}</span>}
        {limit && <LimitLine name={login.name} limit={limit} />}
        {refusedUntil && <span className="inline-flex items-center gap-1.5 text-ui-sm text-text"><TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" />Claude refused at the limit. Passed over until {clockTime(refusedUntil, now)}.</span>}
        {login.using_credits_at && <span className="text-ui-sm text-muted">A session on this login reported using usage credits at {clockTime(login.using_credits_at, now)}.</span>}
        {usage?.provider?.credit_notes?.map((line) => <span key={line} className="text-ui-sm text-muted">{line}</span>)}
        {(perUseWindows || usageError || windows.length > 0) && (
          <div className="mt-1 flex min-w-0 flex-col gap-1 text-ui-sm text-muted">
            {perUseWindows && <span>No usage windows</span>}
            {usageError && <span>Usage not read: <span className="font-code">{usageError}</span></span>}
            {staleError && <span>Last read, not current: <span className="font-code">{staleError}</span></span>}
            {windows.length > 0 && <LoginMeters label={`Login ${login.name}`} windows={windows} now={now} compact />}
          </div>
        )}
        {!(unset && login.using_credits_at) && (
          <div className="mt-1 grid items-start gap-x-6 @min-[19rem]:grid-cols-2 [&_[data-slot=switch]]:after:absolute [&_[data-slot=switch]]:after:-inset-x-2.25 [&_[data-slot=switch]]:after:-inset-y-1.5">
            <SwitchRow label="Automatic" loginName={login.name} detail={automatic ?? undefined} checked={login.automatic} pending={!!pending.automatic} onChange={onAutomatic} />
            <SwitchRow label="Use for shares" loginName={login.name} detail={shares ?? undefined} checked={login.shared} pending={!!pending.shared} onChange={onShare} />
            {onLimit && !unset && offersLimit(login) && (
              <div className="col-span-full">
                <UsageLimitRow login={login} pending={!!pending.limit} onChange={onLimit} />
              </div>
            )}
            {onCredits && !unset && (login.kind === 'subscription' || login.usage_credits) && (
              <div className="col-span-full">
                <SwitchRow label={creditsLabel} loginName={login.name} detail={creditsWords(login, sharedWith)} checked={!!login.usage_credits} pending={!!pending.credits} onChange={onCredits} />
              </div>
            )}
          </div>
        )}
        {onSignIn && (
          <Button
            variant="quiet"
            size="sm"
            className="mt-1 self-start"
            disabled={added && !!signInRefusedBy}
            aria-describedby={added ? signInRefusedBy : undefined}
            aria-label={signInWords ? `${signInWords} to ${login.name}` : `Switch the account of ${login.name}`}
            onClick={onSignIn}
          >
            {signInWords ? <LogIn /> : <ArrowRightLeft />}{signInWords ?? 'Switch account'}
          </Button>
        )}
      </div>
    </li>
  )
}

// An order can commit even when its refresh fails. Closing the panel must not unlock a stale order.
export function useLoginEdits(logins: AgentLogin[] | null, onChanged: () => Promise<boolean>) {
  const controls = useLoginControls(onChanged)
  const [unread, setUnread] = useState(false)
  const [shown, setShown] = useState(logins)
  if (shown !== logins) {
    setShown(logins)
    setUnread(false)
  }
  return { ...controls, unread, setUnread }
}

/** The member's logins of Claude Code in priority order, each with its controls beside it. */
export function LoginList({ headingRef, readError, back, launch, mode, addLogin, logins, usage, edits, firstAutomatic, defaultProblem, sharedWith, sharedError, client, onChanged, onSignIn, addedRefusedBy }: {
  headingRef?: Ref<HTMLHeadingElement>
  readError?: ReactNode
  back?: ReactNode
  launch?: ReactNode
  mode?: ReactNode
  addLogin?: ReactNode
  logins: AgentLogin[]
  usage: Record<string, Usage>
  edits: ReturnType<typeof useLoginEdits>
  firstAutomatic?: string
  /** Why the default login cannot sign Claude Code in: agent.list's login_problem. */
  defaultProblem?: string
  /** Whom the account is shared with; null until `account.list` answers. */
  sharedWith: Member[] | null
  sharedError?: string | null
  client: LoginsClient
  /** Reads the list again, resolving true once a list read since is shown; a pending control waits for it, so it shows what the server keeps. */
  onChanged: () => Promise<boolean>
  /** The sign-in a login's row offers; undefined where it offers none. */
  onSignIn?: (login: AgentLogin) => (() => void) | undefined
  /** The id of the line saying why the server refuses added logins, when it does. */
  addedRefusedBy?: string
}) {
  const cli = useCommandName()
  useClock()
  const creditsServer = useUsageCreditsServer()
  const limitServer = useUsageLimitServer()
  const { pending, error, act, unread, setUnread } = edits
  const [renaming, setRenaming] = useState<string | null>(null)
  const [removing, setRemoving] = useState<AgentLogin | null>(null)
  const move = (index: number, by: number) => {
    const ids = logins.map((login) => login.id)
    ;[ids[index], ids[index + by]] = [ids[index + by], ids[index]]
    act('order', logins[index]!.id, client.agentLoginOrder(loginAgent, ids), () => onChanged().then((landed) => setUnread(!landed)))
  }
  // A session that names no login, as the launch dialog's Automatic does, starts nothing on a lone login with Automatic off.
  const lone = logins.length === 1 ? logins[0] : undefined
  const unset = !!lone && !switchesChanged(lone)
  const limitOffered = limitServer && !unset && logins.some(offersLimit)
  return (
    <LoginPanel title="Claude Code logins" headingRef={headingRef} back={back} launch={launch} mode={mode} addLogin={addLogin}>
      <div className="mt-3 mb-1.5 flex flex-col gap-1.5 text-ui-sm text-muted">
        <p>
          {lone && !lone.automatic
            ? <>Your only login has Automatic off, so a session that names no login is refused until you turn Automatic on, here or with <span className="font-code">{cli} agent logins auto {lone.name} on</span>.</>
            : 'At launch, Cloudfield considers automatic logins in order and checks usage.'}{' '}
          <a href={loginsGuide} target="_blank" rel="noreferrer" className={cn(focusRing, 'inline-flex items-center gap-1 rounded-chip text-accent underline-offset-3 hover:underline')}>How logins work <ArrowUpRight aria-hidden className="size-3.25" /></a>
        </p>
        <p>
          {sharedWith && (sharedWith.length > 0
            ? `Your account is shared with ${names(sharedWith)}: logins on for shares serve their sessions too.`
            : 'Your account is not shared with anyone.')}
          {!sharedWith && sharedError && <>Whom your account is shared with was not read: <span className="font-code">{sharedError}</span></>}
        </p>
        {(!lone || limitOffered) && (
          <Collapsible>
            <CollapsibleTrigger className="-ml-1 w-auto text-ui-sm text-muted">How it works</CollapsibleTrigger>
            <CollapsibleContent className="flex flex-col gap-1.5 pt-1 pl-4">
              {!lone && <p>A running session can switch automatically only with fallback enabled and a recognized usage-limit response.</p>}
              {limitOffered && <p>{limitHow}</p>}
            </CollapsibleContent>
          </Collapsible>
        )}
        {readError}
        {error && <Callout tone="failed" role="alert"><span className="font-code">{error}</span></Callout>}
      </div>
      <ol aria-label="Claude Code logins in priority order" className="flex flex-col divide-y divide-seam border-t border-seam">
        {logins.map((login, index) => (
          <LoginRow
            key={login.id}
            login={login}
            problem={login.id === 'default' ? defaultProblem : login.problem}
            index={index}
            count={logins.length}
            firstAutomatic={login.id === firstAutomatic}
            usage={usage[login.id]}
            sharedWith={sharedWith}
            ordering={'order' in pending || unread}
            moving={pending.order === login.id}
            pending={{ ...(`automatic:${login.id}` in pending && { automatic: true }), ...(`shared:${login.id}` in pending && { shared: true }), ...(`credits:${login.id}` in pending && { credits: true }), ...(`limit:${login.id}` in pending && { limit: true }) }}
            onMove={(by) => move(index, by)}
            onAutomatic={(on) => act(`automatic:${login.id}`, '', client.agentLoginAutomatic(loginAgent, login.id, on))}
            onShare={(on) => act(`shared:${login.id}`, '', client.agentLoginShare(loginAgent, login.id, on))}
            onCredits={creditsServer ? (on) => act(`credits:${login.id}`, '', client.agentLoginUsageCredits(loginAgent, login.id, on)) : undefined}
            onLimit={limitServer ? (percent) => act(`limit:${login.id}`, '', client.agentLoginUsageLimit(loginAgent, login.id, percent)) : undefined}
            unset={unset}
            onRename={() => setRenaming(login.id)}
            onRemove={() => setRemoving(login)}
            onSignIn={onSignIn?.(login)}
            signInRefusedBy={login.id === 'default' ? undefined : addedRefusedBy}
            renaming={renaming === login.id
              ? <RenameForm login={login} client={client} onCancel={() => setRenaming(null)} onFailed={() => void onChanged()} onDone={() => { setRenaming(null); void onChanged() }} />
              : undefined}
          />
        ))}
      </ol>
      {removing && (
        <RemoveLogin
          login={removing}
          client={client}
          onChanged={() => void onChanged()}
          onClose={() => setRemoving(null)}
        />
      )}
    </LoginPanel>
  )
}

export function LoginPanel({ title, headingRef, back, launch, mode, addLogin, children }: {
  title: string
  headingRef?: Ref<HTMLHeadingElement>
  back?: ReactNode
  launch?: ReactNode
  mode?: ReactNode
  addLogin?: ReactNode
  children: ReactNode
}) {
  return (
    <section aria-label={title} className="@container flex min-w-0 flex-col wrap-anywhere [&_:is(button,a,input)]:scroll-mt-28">
      <div className="sticky top-0 z-10 -mx-4 border-b border-seam bg-canvas px-4 py-2 sm:-mx-6 sm:px-6">
        <div className="flex min-h-7 items-center gap-1.5">
          {back && <div className="flex shrink-0 @min-[900px]/agents:order-last">{back}</div>}
          <h2 ref={headingRef} tabIndex={-1} className={cn(focusRing, 'min-w-0 flex-1 rounded-chip text-ui font-medium text-text')}>{title}</h2>
          {back && launch && <div className="flex shrink-0 @min-[900px]/agents:hidden">{launch}</div>}
        </div>
        {back && (mode || addLogin) && (
          <div className="mt-1.5 flex flex-wrap items-center justify-between gap-x-2 @min-[900px]/agents:hidden">
            {mode}
            {addLogin}
          </div>
        )}
      </div>
      {children}
    </section>
  )
}
