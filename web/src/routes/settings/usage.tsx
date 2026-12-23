import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { RefreshCw } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { ProgressBar } from '@/components/ui/progress-bar'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { api, ApiError, type Api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import type { AccountAccess, Member, UsageProvider, UsageProviderName, UsageProviderStatus, UsageWindow } from '@/lib/types'
import { SettingRow, SettingsSection } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { openSignIn, useCanSignIn, useSignInDialog } from '@/store/sign-in-dialog'
import { useKept } from '@/store/kept'

const METHOD_NOT_FOUND = -32601

type UsageClient = Pick<Api, 'accountList' | 'accountUsage'>
type Failure = { kind: 'unauthenticated' | 'unsupported' | 'error'; message: string }

const providerLabels: Record<UsageProviderName, string> = { claude: 'Claude', codex: 'Codex' }
const providerOrder: UsageProviderName[] = ['claude', 'codex']

const statusText: Record<UsageProviderStatus, string> = {
  ok: 'Current',
  stale: 'Stale',
  unauthenticated: 'Not signed in to this provider',
  unsupported: 'Not available on this server',
  unavailable: 'The provider could not report usage right now',
  error: 'The provider returned an error',
}

function failureOf(error: unknown): Failure {
  if (error instanceof ApiError && (error.status === 401 || error.status === 403)) {
    return { kind: 'unauthenticated', message: 'Your dashboard sign-in is no longer authorized.' }
  }
  if (error instanceof ApiError && (error.status === 404 || error.code === METHOD_NOT_FOUND)) {
    return { kind: 'unsupported', message: 'This server does not report account usage. Update the server to see it.' }
  }
  if (error instanceof Error && error.message) return { kind: 'error', message: error.message }
  return { kind: 'error', message: 'The usage service did not respond.' }
}

export function currentWindows(provider: UsageProvider | undefined, now: number): UsageWindow[] {
  if (!provider || (provider.status !== 'ok' && provider.status !== 'stale')) return []
  return provider.windows.filter((window) => {
    if (!Number.isFinite(window.used_percent) || window.used_percent < 0 || window.used_percent > 100) return false
    if (!window.resets_at) return true
    const reset = Date.parse(window.resets_at)
    return Number.isFinite(reset) && reset > now
  })
}

/** `days` reads a reset past 24 hours in days and hours, as the logins do; Settings → Usage reads hours. */
function resetsIn(resetsAt: string | undefined, now: number, days = false): string | null {
  const reset = resetsAt ? Date.parse(resetsAt) : NaN
  if (!Number.isFinite(reset) || reset <= now) return null
  const minutes = Math.max(1, Math.ceil((reset - now) / 60_000))
  if (minutes < 60) return `resets in ${minutes}m`
  const hours = Math.floor(minutes / 60)
  if (days && hours >= 24) return hours % 24 === 0 ? `resets in ${hours / 24}d` : `resets in ${Math.floor(hours / 24)}d ${hours % 24}h`
  return minutes % 60 === 0 ? `resets in ${hours}h` : `resets in ${hours}h ${minutes % 60}m`
}

/** The server's ExhaustedPercent (internal/fallback): a window used this far counts as run out. */
export const exhaustedPercent = 95

/** The windows internal/fallback judges a Claude Code login on, and only from a current read; a model's own window counts for a session that asks for it. */
const startWindows = ['five_hour', 'seven_day']

/** A model's words, less "claude", and its version; none for one with a bracket other than a context suffix such as [1m]. */
function modelName(name: string): { words: string; version: string[] } {
  const plain = name.toLowerCase().replace(/\[\d+m\]$/, '')
  const parts = /[[\]]/.test(plain) ? [] : plain.split(/[^a-z0-9]+/).filter((part) => part && part !== 'claude')
  return { words: parts.filter((part) => !/^\d+$/.test(part)).join(' '), version: parts.filter((part) => /^\d+$/.test(part)) }
}

/** Those of a login's current windows that limit `model` alone, matched as internal/quota's ModelWindows does. */
export function modelWindows<T extends UsageWindow | { model: string }>(windows: T[], model: string): T[] {
  const asked = modelName(model)
  if (!asked.words) return []
  const own = windows.flatMap((window) => {
    const { words, version } = modelName(window.model ?? '')
    return words === asked.words && (asked.version.length === 0 || version.every((part, i) => part === asked.version[i])) ? [{ window, version: version.join('.') }] : []
  })
  const ambiguous = asked.version.length === 0 && new Set(own.map(({ version }) => version).filter(Boolean)).size > 1
  return own.filter(({ version }) => !ambiguous || !version).map(({ window }) => window)
}

/** A login's run-out: `own` where only its usage limit, set by its owner below the plan's, passes it over, which is no fault; `model` where only that model's own windows are run out. */
export type LoginLimit = { words: string; own?: number; model?: string }

/**
 * "At its limit (7 days), resets in 1d 16h" while a window the server judges is run out, or "At its 60% limit (…)" where only the login's
 * usage_limit, `own`, is reached; the window that resets last says when the login serves again. With `model`, that model's own windows count too.
 */
export function loginLimit(provider: UsageProvider | undefined, now: number, own = 100, model = ''): LoginLimit | null {
  if (provider?.status !== 'ok') return null
  const windows = currentWindows(provider, now)
  const counted = [...windows.filter((window) => startWindows.includes(window.id)), ...modelWindows(windows, model)]
  const from = (percent: number) => counted.filter((window) => window.used_percent >= percent)
  const plan = from(exhaustedPercent)
  const spent = plan.length ? plan : from(own)
  if (spent.length === 0) return null
  const resets = (window: UsageWindow) => (window.resets_at ? Date.parse(window.resets_at) : Infinity)
  const last = spent.reduce((latest, window) => (resets(window) > resets(latest) ? window : latest))
  const reset = resetsIn(last.resets_at, now, true)
  const rest = `limit (${last.label})${reset ? `, ${reset}` : ''}`
  const ofModel = spent.every((window) => window.model) ? { model: last.model } : {}
  return plan.length ? { words: `At its ${rest}`, ...ofModel } : { words: `At its ${own}% ${rest}`, own, ...ofModel }
}

type MeterTone = 'warning' | 'normal'

/** A limit used to 80% or more is a warning, at the limit included. */
export function tone(percent: number): MeterTone {
  return percent >= 80 ? 'warning' : 'normal'
}

const fill: Record<MeterTone, string> = {
  warning: 'bg-state-warning',
  normal: 'bg-accent',
}

/** One meter per usage window; `label` names the login or provider in each meter's accessible name. */
export function UsageMeters({ label, windows, now, days }: { label: string; windows: UsageWindow[]; now: number; days?: boolean }) {
  return (
    <ul className="flex min-w-0 flex-col gap-3">
      {windows.map((window) => {
        const reset = resetsIn(window.resets_at, now, days)
        return (
          <li key={window.id} className="flex min-w-0 flex-col gap-1">
            <div className="flex min-w-0 items-baseline justify-between gap-2 text-ui-sm">
              <span className="min-w-0 truncate text-text">{window.label}</span>
              <span className="shrink-0 tabular-nums text-muted">
                {Math.round(window.used_percent)}% used{reset && ` / ${reset}`}
              </span>
            </div>
            <ProgressBar
              role="progressbar"
              aria-label={`${label} ${window.label} usage`}
              value={window.used_percent}
              fillClassName={fill[tone(window.used_percent)]}
            />
          </li>
        )
      })}
    </ul>
  )
}

function ProviderRow({ name, provider, now, own }: { name: UsageProviderName; provider: UsageProvider | undefined; now: number; own: boolean }) {
  const canSignIn = useCanSignIn()
  const label = providerLabels[name]
  const status = provider?.status ?? 'unavailable'
  const windows = currentWindows(provider, now)
  const help = status === 'ok' || status === 'stale'
    ? [provider?.plan && `Plan: ${provider.plan}`, status === 'stale' && `Stale: last values from the last successful check${provider?.error ? `: ${provider.error}` : ''}`]
        .filter(Boolean).join('. ') || undefined
    : provider?.error ?? statusText[status]
  return (
    <SettingRow
      label={label}
      help={help}
      control={status === 'unauthenticated' && own && canSignIn && <Button variant="secondary" size="sm" onClick={() => openSignIn({ agent: name, mode: 'again' })}>Sign in again</Button>}
    >
      {windows.length > 0 ? (
        <UsageMeters label={label} windows={windows} now={now} />
      ) : (status === 'ok' || status === 'stale') && <p className="text-ui-sm text-muted">No current measured windows.</p>}
    </SettingRow>
  )
}

function accountsFor(access: AccountAccess, self: Member): Member[] {
  const byID = new Map<string, Member>()
  for (const account of [self, ...access.accounts]) byID.set(account.id, account)
  return [...byID.values()]
}

export function UsageSection({ client = api }: { client?: UsageClient }) {
  const selfID = useStore((s) => s.info?.member?.id ?? null)
  const selfMember = useStore((s) => s.info?.member)
  const connection = useStore((s) => s.connection)
  const [selectedID, setSelectedID] = useState<string | null>(selfID)
  const [accounts, setAccounts] = useKept<Member[]>('usage:accounts', selfMember ? [selfMember] : [])
  // The last answer stays on screen while the same account's usage is read again.
  const [providers, setProviders] = useKept<{ accountID: string; list: UsageProvider[] } | null>('usage:providers', null)
  const [failure, setFailure] = useState<Failure | null>(null)
  const [loading, setLoading] = useState(false)
  const requestID = useRef(0)
  const selected = useRef(selectedID)
  selected.current = selectedID
  useClock()
  const now = Date.now()

  useEffect(() => {
    setSelectedID(selfID)
    setProviders((previous) => (previous?.accountID === selfID ? previous : null))
    setFailure(null)
  }, [selfID, setProviders])

  useEffect(() => {
    const self = useStore.getState().info?.member
    if (!self || connection !== 'live') return
    let live = true
    client.accountList().then(
      (access) => live && setAccounts(accountsFor(access, self)),
      () => live && setAccounts([self]),
    )
    return () => {
      live = false
    }
  }, [client, connection, selfID, setAccounts])

  const request = useCallback(async (refresh: boolean) => {
    const account = selected.current
    if (!selfID || !account) return
    const id = ++requestID.current
    setLoading(true)
    try {
      const result = await client.accountUsage({
        ...(account === selfID ? {} : { account_member_id: account }),
        ...(refresh ? { refresh: true } : {}),
      })
      if (id !== requestID.current) return
      if (result.account_member_id !== account) {
        setFailure({ kind: 'error', message: 'The usage response belonged to a different account.' })
        setProviders(null)
        return
      }
      setProviders({ accountID: account, list: result.providers })
      setFailure(null)
    } catch (error) {
      if (id !== requestID.current) return
      const next = failureOf(error)
      setFailure(next)
      setProviders((previous) => next.kind !== 'error' || previous?.accountID !== account ? null : {
        accountID: account,
        list: previous.list.map((provider) => provider.status === 'ok' ? { ...provider, status: 'stale' as const, error: next.message } : provider),
      })
    } finally {
      if (id === requestID.current) setLoading(false)
    }
  }, [client, selfID, setProviders])

  useEffect(() => {
    if (connection !== 'live' || !selectedID) return
    setProviders((previous) => (previous?.accountID === selectedID ? previous : null))
    setFailure(null)
    void request(false)
  }, [connection, request, selectedID, setProviders])

  const signingIn = useSignInDialog((s) => s.target !== null)
  const wasSigningIn = useRef(signingIn)
  useEffect(() => {
    if (wasSigningIn.current && !signingIn) void request(true)
    wasSigningIn.current = signingIn
  }, [signingIn, request])

  const byName = useMemo(() => new Map((providers?.list ?? []).map((provider) => [provider.provider, provider])), [providers])
  if (!selfID) return null

  return (
    <SettingsSection title="Subscription usage" id="subscription-usage">
      <SettingRow
        label="Account"
        labelFor="usage-account"
        help="Subscription usage the server reads for Claude and Codex logins. Other agents and API keys are not measured."
        control={(
          <>
            <Select value={selectedID ?? undefined} onValueChange={setSelectedID}>
              <SelectTrigger id="usage-account" className="w-full min-w-0 sm:w-44">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {accounts.map((account) => (
                  <SelectItem key={account.id} value={account.id}>
                    {account.id === selfID ? `${account.display_name} (you)` : account.display_name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Button size="icon" variant="ghost" label="Refresh usage" disabled={loading} onClick={() => void request(true)}>
              <RefreshCw />
            </Button>
          </>
        )}
      >
        {failure && (failure.kind !== 'error' || !providers) && (
          <Callout tone={failure.kind === 'unsupported' ? 'neutral' : 'failed'} role={failure.kind === 'error' ? 'alert' : 'status'}>
            {failure.message}
          </Callout>
        )}
        {!providers && !failure && <p role="status" className="text-ui-sm text-muted">{loading ? 'Reading usage…' : 'No usage measured yet.'}</p>}
      </SettingRow>
      {providers && providerOrder.map((name) => <ProviderRow key={name} name={name} provider={byName.get(name)} now={now} own={providers.accountID === selfID} />)}
    </SettingsSection>
  )
}
