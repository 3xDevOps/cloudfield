import { type ReactNode, type Ref, useCallback, useEffect, useId, useRef, useState } from 'react'
import { ArrowDown, ArrowRightLeft, ArrowUp, ArrowUpRight, Ellipsis, LogIn, Pencil, Trash2 } from '@/components/icons'
import { PerUseBadge } from '@/components/per-use-badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Input } from '@/components/ui/input'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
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
import type { AgentLogin, AgentLoginListResult, UsageProvider } from '@/lib/types'
import { currentWindows, exhaustedPercent, loginLimit } from '@/routes/settings/usage'
import { cn, focusRing } from '@/lib/utils'
import { useStore } from '@/store'
import { codexBusy } from './codex-login'
import { useCommandName } from '@/store/hooks'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'
import type { Usage } from './agent-usage'
import { LimitLine, LoginMeters } from './login-meters'

/** Agent with a personal login order. */
export const loginAgent = 'claude'

const loginsGuide = 'https://github.com/cloudfield-ai/cloudfield/blob/main/docs/agents.md#several-logins'

export type LoginsClient = Pick<Api, 'agentLoginRename' | 'agentLoginRemove' | 'agentLoginOrder' | 'agentLoginAutomatic' | 'agentLoginUseAtLimit'>

/** The signed-in member's logins and running sign-in: a read made for another identity never shows. */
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
  return { logins: state?.logins ?? null, signIn: state?.sign_in ?? null, addedRefused: state?.added_refused || null, error: shown ? read.error : null, reload }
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

/** Whom a login billed per use charges: its organisation where the sign-in named one, else the login. */
export function perUsePayer(login: AgentLogin): string {
  return login.organization_name || `login ${login.name}`
}

function automaticWords(login: AgentLogin): string {
  return login.per_use ? `When this is your first eligible login, sessions without a named login are billed per use to ${perUsePayer(login)}.` : 'Use this login when it is first in your list of eligible logins and you have not picked one.'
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

const ownSessions = /your sessions (.*?) \(/
const runIDs = /\brun-[0-9a-z]{10}\b/g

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
            <span className="font-code">{error}</span>
            {runs.length > 0 && (
              <span className="mt-1 flex flex-wrap gap-x-3">
                {runs.map((id) => <Button key={id} variant="link" size="sm" onClick={() => go('run', { runId: id })}>Open {id}</Button>)}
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

function SwitchRow({ label, loginName, detail, checked, pending = false, onChange, size = 'compact' }: {
  label: string
  loginName?: string
  detail: ReactNode
  checked: boolean
  pending?: boolean
  onChange?: (on: boolean) => void
  size?: 'compact' | 'default'
}) {
  const id = useId()
  return (
    <span className={loginName ? 'grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2' : 'flex min-h-7 items-center justify-between gap-3 coarse:min-h-11'}>
      <span className={loginName ? 'contents' : 'flex min-w-0 flex-col'}>
        <label htmlFor={id} className={cn('text-text', size === 'compact' ? 'text-ui-sm' : 'text-ui font-medium', loginName && 'flex min-h-7 items-center coarse:min-h-11')}>{label}</label>
        <span id={`${id}-detail`} className={cn('text-ui-sm text-muted', loginName && 'col-span-2 row-start-3')}>{detail}</span>
      </span>
      <span className={loginName ? 'contents' : 'flex shrink-0 items-center gap-2'}>
        {pending && <span className={loginName ? 'col-span-2 row-start-2' : undefined}><Pending label="Saving…" /></span>}
        <Switch
          size={size}
          id={id}
          checked={checked}
          aria-label={loginName ? `${label}, ${loginName}` : undefined}
          aria-disabled={pending || !onChange || undefined}
          aria-describedby={`${id}-detail`}
          className="aria-disabled:cursor-not-allowed aria-disabled:opacity-muted"
          onCheckedChange={(on) => { if (!pending) onChange?.(on) }}
        />
      </span>
    </span>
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

export function AddedAutomatic({ login, client, onChanged }: {
  login: AgentLogin
  client: Pick<Api, 'agentLoginAutomatic'>
  onChanged: () => Promise<unknown>
}) {
  const { pending, error, act } = useLoginControls(onChanged)
  return (
    <div className="flex flex-col gap-2 pt-1">
      <SwitchRow
        label="Automatic"
        detail={automaticWords(login)}
        checked={login.automatic}
        pending={`automatic:${login.id}` in pending}
        onChange={(on) => act(`automatic:${login.id}`, '', client.agentLoginAutomatic(loginAgent, login.id, on))}
      />
      {error && <p role="alert" className="font-code text-ui-sm break-words text-state-failed">{error}</p>}
    </div>
  )
}

function UsageCredits({ login, provider }: { login: AgentLogin; provider?: UsageProvider }) {
  // account.usage returns display strings. Keep the reported units and precision, even for zero.
  const notes = provider?.status === 'ok' ? provider.credit_notes : undefined
  const amount = (prefix: string) => notes?.find((note) => note.startsWith(prefix))?.slice(prefix.length)
  const [spent, limit] = amount('Usage credits spent: ')?.split(' of ') ?? []
  const amounts = [['Spent', spent], ['Spending limit', limit], ['Balance', amount('Usage credits balance: ')]].filter(([, value]) => value)
  return (
    <div className="mt-1.5 flex flex-col gap-2 rounded-control bg-soft p-3 text-ui-sm text-text">
      <h3 className="text-ui font-medium">Usage credits</h3>
      {amounts.length > 0 && (
        <>
          <dl className="grid gap-x-3 gap-y-2 tabular-nums @min-[23rem]:grid-cols-3">
            {amounts.map(([name, amount]) => (
              <div key={name} className="flex min-w-0 items-baseline justify-between gap-x-2 @min-[23rem]:block">
                <dt className="text-muted">{name}</dt>
                <dd className="text-ui font-medium">{amount}</dd>
              </div>
            ))}
          </dl>
          <p className="text-muted">Reported by Anthropic{provider?.updated_at && <> at {clockTime(provider.updated_at)}</>}. Only you see these amounts.</p>
        </>
      )}
      <p>
        {amounts.length > 0 && 'These amounts do not show whether usage credits are on. '}
        Check Settings → Usage at claude.ai{login.email ? `, signed in as ${login.email}` : ', signed in with this account'}{login.organization_name && ` in ${login.organization_name}`}.
      </p>
    </div>
  )
}

function LoginRow({ login, problem, index, count, firstAutomatic, usage, ordering, moving, onMove, automaticSwitch, limitSwitch, onRename, onRemove, onSignIn, signInRefusedBy, renaming }: {
  login: AgentLogin
  /** Why the login cannot sign its agent in, verbatim. */
  problem?: string
  index: number
  count: number
  /** First eligible login for a session without a named login. */
  firstAutomatic: boolean
  usage: Usage | undefined
  /** An order call or the read after it is pending, or that read failed: every arrow waits, since the next order is built from the list. */
  ordering: boolean
  /** That call moved this login. */
  moving: boolean
  onMove: (by: number) => void
  automaticSwitch?: ReactNode
  limitSwitch?: ReactNode
  onRename: () => void
  onRemove: () => void
  /** Opens its sign-in, which for a signed-in default login switches its account; absent where no sign-in can run. */
  onSignIn?: () => void
  /** The id of the line saying why the server refuses added logins: an added login's Sign in again shows disabled, described by it. */
  signInRefusedBy?: string
  renaming?: ReactNode
}) {
  const now = Date.now()
  const cli = useCommandName()
  const windows = currentWindows(usage?.provider, now)
  const limit = loginLimit(usage?.provider, now)
  // A Console login has no usage windows by design; the server says so with `unsupported`.
  const perUseWindows = login.per_use && !usage?.error && usage?.provider?.status === 'unsupported'
  const usageError = perUseWindows ? undefined : usage?.error ?? (windows.length === 0 ? usage?.provider?.error : undefined)
  // A failed refresh keeps the last windows read, which are not current.
  const staleError = windows.length > 0 && usage?.provider?.status === 'stale' ? usage.provider.error : undefined
  const added = login.id !== 'default'
  const who = [login.email, login.organization_name].filter(Boolean).join(' / ')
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
        {count > 1 && <span className="w-4 shrink-0 text-ui-sm text-icon-faint tabular-nums">{index + 1}</span>}
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1">
          <span className="text-ui font-medium text-text">{login.name}</span>
          {firstAutomatic && <StateBadge tone="done">Used by default</StateBadge>}
          {login.using_credits_at && <StateBadge tone="working" still>Using usage credits</StateBadge>}
        </div>
        {count > 1 && (
          <>
            <Button variant="ghost" size="icon" label={`Move ${login.name} up`} disabled={ordering || index === 0} onClick={() => onMove(-1)}>
              <ArrowUp />
            </Button>
            <Button variant="ghost" size="icon" label={`Move ${login.name} down`} disabled={ordering || index === count - 1} onClick={() => onMove(1)}>
              <ArrowDown />
            </Button>
          </>
        )}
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
      <div className={cn('flex min-w-0 flex-col gap-1.5', count > 1 && 'pl-6')}>
        {renaming}
        {moving && <Pending label="Moving…" />}
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-ui-sm text-muted">
          {[kindWords(login), who].filter(Boolean).join(' / ')}
          <LoginPerUseBadge login={login} />
        </div>
        {!added && <span className="text-ui-sm text-muted">Your default login, kept in your home. It cannot be renamed or removed.</span>}
        {problem && <span className="font-code text-ui-sm text-state-warning">{problem}</span>}
        {limit && <LimitLine name={count > 1 ? login.name : undefined} limit={limit} paused={!!limitSwitch && login.use_at_limit === false} />}
        {login.using_credits_at && <span className="text-ui-sm text-muted">A session on this login reported using usage credits at {clockTime(login.using_credits_at, now)}.</span>}
        {(perUseWindows || usageError || windows.length > 0) && (
          <div className="mt-1 flex min-w-0 flex-col gap-1 text-ui-sm text-muted">
            {perUseWindows && <span>No usage windows</span>}
            {usageError && <span>Usage not read: <span className="font-code">{usageError}</span></span>}
            {staleError && <span>Last read, not current: <span className="font-code">{staleError}</span></span>}
            {windows.length > 0 && <LoginMeters label={`Login ${login.name}`} windows={windows} now={now} compact />}
          </div>
        )}
        {login.kind === 'subscription' && (login.use_at_limit !== undefined || !!usage?.provider?.credit_notes?.length) && (
          <UsageCredits login={login} provider={usage?.provider} />
        )}
        {limitSwitch && (
          <div className="mt-1.5 flex flex-col gap-2 border-t border-seam pt-2 text-ui-sm text-text">
            {limitSwitch}
            <p>This does not turn usage credits on or off. Running sessions keep going and may spend credits.</p>
            {(usage?.provider?.status !== 'ok' || !windows.some((window) => window.id === 'five_hour' || window.id === 'seven_day')) ? (
              <p className="text-state-warning">Without current usage, Cloudfield cannot tell whether this login is at its limit. New sessions can still start and may spend credits.</p>
            ) : !login.use_at_limit && (
              <p>After a server restart or a login refresh, automatic starts can spend credits until Cloudfield reads usage again.</p>
            )}
            {!login.use_at_limit && (
              <>
                <p>{limit && 'Wait for the reset or turn on the switch. '}To start one session at the limit, choose <strong className="font-medium">{login.name}</strong> in New session → Login or run this command.</p>
                <code className="rounded-control bg-chrome px-2.5 py-2 font-code select-all">{cli} session "&lt;task&gt;" --agent claude --login {login.name}</code>
                <p>This session may spend credits. The switch stays off.</p>
              </>
            )}
          </div>
        )}
        {automaticSwitch && (
          <div className="mt-1 grid items-start gap-x-6 @min-[19rem]:grid-cols-2 [&_[data-slot=switch]]:after:absolute [&_[data-slot=switch]]:after:-inset-x-2.25 [&_[data-slot=switch]]:after:-inset-y-1.5">
            {automaticSwitch}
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
export function LoginList({ headingRef, readError, back, launch, mode, addLogin, logins, usage, edits, firstAutomatic, keepAutomatic, canSetLimit, defaultProblem, client, onChanged, onSignIn, addedRefusedBy }: {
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
  /** Keep focus on Automatic after restoring it, even though the server now refuses to change it. */
  keepAutomatic?: boolean
  canSetLimit?: boolean
  /** Why the default login cannot sign Claude Code in: agent.list's login_problem. */
  defaultProblem?: string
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
  const { pending, error, act, unread, setUnread } = edits
  const [renaming, setRenaming] = useState<string | null>(null)
  const [removing, setRemoving] = useState<AgentLogin | null>(null)
  const reread = () => onChanged().then((landed) => setUnread(!landed))
  const move = (index: number, by: number) => {
    const ids = logins.map((login) => login.id)
    ;[ids[index], ids[index + by]] = [ids[index + by], ids[index]]
    act('order', logins[index]!.id, client.agentLoginOrder(loginAgent, ids), reread)
  }
  // A session that names no login, as the launch dialog's Automatic does, starts nothing on a lone login with Automatic off.
  const lone = logins.length === 1 ? logins[0] : undefined
  const unset = !!lone?.automatic
  return (
    <LoginPanel title="Claude Code logins" headingRef={headingRef} back={back} launch={launch} mode={mode} addLogin={addLogin}>
      <div className="mt-3 mb-1.5 flex flex-col gap-1.5 text-ui-sm text-muted">
        <p>
          {lone && !lone.automatic
            ? <>Your only login has Automatic off, so a session that names no login is refused until you turn Automatic on, here or with <span className="font-code">{cli} agent logins auto {lone.name} on</span>.</>
            : 'Without a named login, Cloudfield uses your first eligible automatic login. Reaching a usage limit does not switch logins.'}{' '}
          <a href={loginsGuide} target="_blank" rel="noreferrer" className={cn(focusRing, 'inline-flex items-center gap-1 rounded-chip text-accent underline-offset-3 hover:underline')}>How logins work <ArrowUpRight aria-hidden className="size-3.25" /></a>
        </p>
        {readError}
        {unread && logins.some((login) => login.use_at_limit !== undefined) && <p>Retry reading your logins to confirm your plan limit settings.</p>}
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
            ordering={'order' in pending || unread}
            moving={pending.order === login.id}
            onMove={(by) => move(index, by)}
            automaticSwitch={(!unset || keepAutomatic) && (
              <SwitchRow
                label="Automatic"
                loginName={login.name}
                detail={unset ? 'Add another login to change Automatic.' : automaticWords(login)}
                checked={login.automatic}
                pending={`automatic:${login.id}` in pending}
                onChange={unset ? undefined : (on) => act(`automatic:${login.id}`, '', client.agentLoginAutomatic(loginAgent, login.id, on))}
              />
            )}
            limitSwitch={canSetLimit && login.kind === 'subscription' && login.use_at_limit !== undefined && (
              <SwitchRow
                label="Start new sessions at the plan limit"
                loginName={login.name}
                detail={<>
                  <span className="mb-1 block text-text">{login.use_at_limit
                    ? 'New sessions can start at the limit and may spend credits.'
                    : 'Automatic starts pause on this login at the limit.'}</span>
                  Cloudfield treats {exhaustedPercent}% of the 5-hour or weekly allowance as the limit. Only you can change this switch.
                </>}
                size="default"
                checked={login.use_at_limit}
                pending={`limit:${login.id}` in pending}
                onChange={(on) => act(`limit:${login.id}`, '', client.agentLoginUseAtLimit(login.id, on), reread)}
              />
            )}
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
