import { useCallback, useEffect, useState } from 'react'
import { Confirm } from '@/components/confirm'
import { useCheckForUpdates, useUpdateNotice, useUpdateTargets } from '@/components/update-banner'
import { checkedTime, packagedLine, verbatim } from '@/components/update-banner-shared'
import { draftOf, limitsText, parseLimits, RunLimitsFields, useServerRunLimits } from '@/components/launch/run-limits'
import { CopyableCommand } from '@/components/copyable-command'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Input } from '@/components/ui/input'
import { CodeBlock } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger, HowItWorks } from '@/components/ui/collapsible'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import { api, type Api } from '@/lib/api'
import type { ServerLiveSessionLimit } from '@/lib/types'
import { errorSentence } from '@/lib/format'
import { cn } from '@/lib/utils'
import { buildLabel } from '@/lib/version'
import { rootCommand, useSysbox } from '@/lib/use-sysbox'
import { SettingRow, SettingsSection, TryAgain } from '@/routes/settings/layout'
import { AwakeSessionsRow } from '@/routes/settings/awake-sessions'
import { ReleaseChannelSection } from '@/routes/settings/release-channel'
import { useStore } from '@/store'
import { changeAllowForNow, refreshAllowForNow, useAllowForNow, useAllowForNowPolicy } from '@/store/allow-for-now'
import { useAwakeSettings, useCapability, useIsSuperAdmin, useStale } from '@/store/hooks'

/** The server retries a tailnet dashboard that cannot start, so its error can clear or appear while Settings is open. */
const tailnetDashboardRecheckMs = 30_000

export function ServerSection({ client = api }: { client?: Api } = {}) {
  const info = useStore((s) => s.info)
  const superAdmin = useIsSuperAdmin()
  const caps = useCapability()
  const awakeSettings = useAwakeSettings()
  const timerPolicy = useAllowForNowPolicy()
  const identity = useStore((s) => s.identityKey)
  const update = useUpdateNotice(true)
  const { server, client: cli } = useUpdateTargets()
  const packaged = useStore((s) => s.update?.cli.packaged)
  const openUpdates = useStore((s) => s.setUpdatesOpen)
  const navigate = useStore((s) => s.navigate)
  const clearDismissed = useStore((s) => s.clearDismissedUpdates)
  const checkForUpdates = useCheckForUpdates(client)
  const channel = useStore((s) => s.serverUpdate?.channel)
  useEffect(() => {
    const read = () =>
      client.serverInfo().then(
        (fresh) => {
          const s = useStore.getState()
          if (s.info && s.info.tailnet_dashboard_error !== fresh.tailnet_dashboard_error) {
            s.setInfo({ ...s.info, tailnet_dashboard_error: fresh.tailnet_dashboard_error })
          }
        },
        () => {},
      )
    void read()
    const timer = setInterval(read, tailnetDashboardRecheckMs)
    return () => clearInterval(timer)
  }, [client])
  if (!info) return null
  const failed = [server, cli].find((t) => t.state === 'check_failed')
  // Only the server's own check can say it is current: not a current client.
  const current = server.state === 'up_to_date' ? server : null
  const checking = server.state === 'checking' || cli.state === 'checking'
  const waiting = server.state === 'channel_wait' ? server : null
  const checkedLine = waiting
    ? `Stays on ${buildLabel(waiting.build, waiting.hotfix) || waiting.version} until ${waiting.channel} reaches it.`
    : current && !update && checkedTime(current.checkedAt)
      ? `Up to date${channel ? ` on ${channel}` : ''}. Checked ${checkedTime(current.checkedAt)}.`
      : ''
  return (
    <>
      <SettingsSection title="Status">
        <SettingRow
          id="version"
          label="Version"
          help={[
            `Cloudfield ${info.server_version}, protocol ${info.protocol_version}.`,
            update && `${update.text}.`,
            checking ? 'Checking for updates…' : checkedLine,
            packaged && packagedLine(packaged),
          ].filter(Boolean).join(' ')}
          control={
            <div className="flex flex-wrap gap-1">
              {update?.action && (
                <Button
                  size="sm"
                  variant={update.label ? 'secondary' : 'primary'}
                  onClick={() => {
                    clearDismissed()
                    openUpdates(true)
                  }}
                >
                  {update.label ?? 'Update'}…
                </Button>
              )}
              <Button size="sm" variant="secondary" disabled={checking} onClick={checkForUpdates}>
                {failed ? 'Check now' : 'Check for updates…'}
              </Button>
            </div>
          }
        >
          {failed?.state === 'check_failed' && (
            <div className="space-y-1">
              <p className="text-ui-sm text-muted">
                {failed !== server
                  ? 'This computer could not check for a new release:'
                  : failed.unread
                    ? "Could not read the server's update status:"
                    : 'The server could not check for a new release:'}
              </p>
              <p className={verbatim}>{failed.error}</p>
            </div>
          )}
        </SettingRow>
        {info.tailnet_dashboard_error && (
          <SettingRow label="Tailnet dashboard" help="Not serving. The server keeps retrying; restart it after a config change.">
            <p className={verbatim}>{info.tailnet_dashboard_error}</p>
            <CopyableCommand command="sudo systemctl restart cloudfield-server" />
          </SettingRow>
        )}
        {info.staging_git_unconfined && (
          <SettingRow
            label="Staging git"
            help="Not confined: the git that stages session checkouts runs without a view, a filesystem that holds only that checkout."
          >
            <p className={cn(verbatim, 'text-state-warning')}>staging git is not confined: git-view is false</p>
            <p className="text-ui-sm text-muted">With git-view on, the server starts only as root, outside a container that forbids mounts, on Linux 5.14 or newer. If it does not start after the restart, <code className="font-code">sudo journalctl -u cloudfield-server</code> shows why and the command that turns git-view back off.</p>
            <CopyableCommand command="sudo cloudfield-server config set git-view true" wrap />
            <CopyableCommand command="sudo systemctl restart cloudfield-server" wrap />
          </SettingRow>
        )}
        <SettingRow
          id="disk"
          label="Disk and performance"
          help="CPU, memory, disk and Docker storage, and which sessions use them."
          control={<Button size="sm" variant="secondary" onClick={() => navigate('insights', { tab: 'system' })}>Open in Insights</Button>}
        />
      </SettingsSection>
      <ReleaseChannelSection client={client} />
      {superAdmin && (caps.hasMethod('server.sysbox.status') || caps.hasMethod('server.run_limits') || caps.hasMethod('server.live_session_limit') || awakeSettings || timerPolicy) && (
        <SettingsSection title="Admin" scope="Admins only">
          <RunLimitsRow client={client} />
          <LiveSessionLimitRow client={client} />
          {awakeSettings && <AwakeSessionsRow client={client} />}
          {timerPolicy && <AllowForNowPolicy key={identity} client={client} />}
          <DockerInRunsRow client={client} />
        </SettingsSection>
      )}
    </>
  )
}

export function AllowForNowPolicy({ client }: { client: Api }) {
  const stale = useStale()
  const { result, busy, error } = useAllowForNow()
  const [change, setChange] = useState<{ was: string; denied: boolean }>()
  useEffect(() => {
    if (!stale) void refreshAllowForNow(client)
  }, [client, stale])
  return (
    <SettingRow
      id="allow-for-now"
      label="Always allow for now"
      labelFor="allow-for-now-policy"
      help={!result ? error ? null : 'Checking server policy…' : result.denied
        ? 'Blocked for everyone. Permitting it lets each member decide for their own sessions.'
        : 'Members can turn it on for their own sessions. Blocking it ends all active timers immediately.'}
      control={(
        <Switch
          id="allow-for-now-policy"
          checked={!!result && !result.denied}
          disabled={!result || stale || busy}
          onCheckedChange={(permit) => result && setChange({ was: result.revision, denied: !permit })}
        />
      )}
    >
      {error && <Callout tone="failed" role="alert" actions={<TryAgain onClick={() => void refreshAllowForNow(client)} />}>{error}</Callout>}
      {change && (
        <Confirm
          title={change.denied ? 'Block Always allow for now?' : 'Permit Always allow for now?'}
          description={change.denied
            ? 'This ends every active timer and blocks new ones. Each session keeps its own permission settings.'
            : 'Members can turn on automatic tool approvals in their own sessions. Previous timers stay off.'}
          action={stale ? undefined : change.denied ? 'Block and end timers' : 'Permit timers'}
          onConfirm={() => changeAllowForNow(client, () => client.serverAllowForNow(change.denied, change.was))}
          onClose={() => setChange(undefined)}
        />
      )}
    </SettingRow>
  )
}

function RunLimitsRow({ client }: { client: Api }) {
  const caps = useCapability()
  const offered = caps.hasMethod('server.run_limits')
  const { limits, error, set, reload } = useServerRunLimits(client, offered)
  const [draft, setDraft] = useState<ReturnType<typeof draftOf> | null>(null)
  const [memoryTyped, setMemoryTyped] = useState(false)
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)
  const identityKey = useStore((s) => s.identityKey)
  useEffect(() => {
    setDraft(null)
    setMemoryTyped(false)
  }, [identityKey])
  if (!offered) return null
  if (!limits) {
    return (
      <SettingRow id="run-limits" label="Session limits" help={error ? null : 'Reading session limits…'}>
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        {error && <TryAgain onClick={reload} />}
      </SettingRow>
    )
  }
  const shown = draft ?? draftOf(limits.limits)
  const parsed = parseLimits(shown)
  const save = () => {
    if (!parsed.limits) return
    setSaving(true)
    setSaveError(null)
    const current = () => useStore.getState().identityKey === identityKey
    client.serverRunLimits({ cpus: parsed.limits.cpus ?? 0, memory_bytes: (memoryTyped ? parsed.limits.memory_bytes : limits.limits.memory_bytes) ?? 0, pids: parsed.limits.pids ?? 0 }).then(
      (next) => {
        if (!current()) return
        set(next)
        setDraft(null)
        setMemoryTyped(false)
      },
      (err: unknown) => current() && setSaveError(errorSentence(err)),
    ).finally(() => setSaving(false))
  }
  return (
    <SettingRow
      id="run-limits"
      label="Session limits"
      help={`For each session's sandbox, from the next session started after you save. Now: ${limitsText(limits.effective)}.`}
      control={(
        <Button size="sm" disabled={draft === null || saving || !parsed.limits} onClick={save}>
          {saving ? 'Saving…' : 'Save'}
        </Button>
      )}
    >
      <RunLimitsFields idPrefix="run-limit" value={shown} onChange={(next) => {
        if (next.memory !== shown.memory) setMemoryTyped(true)
        setDraft(next)
      }} placeholders={limits.default} disabled={saving} />
      {(parsed.error ?? saveError) && <p role="alert" className="text-ui-sm text-state-failed">{parsed.error ?? saveError}</p>}
      <HowItWorks><p>A session&apos;s launch options can lower these; only a super admin&apos;s can raise them.</p></HowItWorks>
    </SettingRow>
  )
}

function LiveSessionLimitRow({ client }: { client: Api }) {
  const offered = useCapability().hasMethod('server.live_session_limit')
  const identityKey = useStore((s) => s.identityKey)
  const [read, setRead] = useState<ServerLiveSessionLimit | null>(null)
  const [readError, setReadError] = useState<string | null>(null)
  const [draft, setDraft] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)
  const load = useCallback(() => {
    setReadError(null)
    const current = () => useStore.getState().identityKey === identityKey
    client.serverLiveSessionLimit().then(
      (next) => current() && setRead(next),
      (err: unknown) => current() && setReadError(errorSentence(err)),
    )
  }, [client, identityKey])
  useEffect(() => {
    setRead(null)
    setDraft(null)
    if (offered) load()
  }, [offered, load])
  if (!offered) return null
  if (!read) {
    return (
      <SettingRow id="live-session-limit" label="Live sessions per member" help={readError ? null : 'Reading the limit…'}>
        {readError && <Callout tone="failed" role="alert">{readError}</Callout>}
        {readError && <TryAgain onClick={load} />}
      </SettingRow>
    )
  }
  const saved = read.max_live_sessions_per_member
  const shown = draft ?? (saved ? String(saved) : '')
  const text = shown.trim()
  const typed = text === '' ? 0 : /^\d+$/.test(text) ? Number(text) : NaN
  const invalid = Number.isSafeInteger(typed) ? null : 'The limit must be a whole number, 0 or more.'
  const suggested = read.most_live
  const save = () => {
    setSaving(true)
    setSaveError(null)
    const current = () => useStore.getState().identityKey === identityKey
    client.serverLiveSessionLimit({ max_live_sessions_per_member: typed }).then(
      (next) => {
        if (!current()) return
        setRead(next)
        setDraft(null)
      },
      (err: unknown) => current() && setSaveError(errorSentence(err)),
    ).finally(() => setSaving(false))
  }
  return (
    <SettingRow
      id="live-session-limit"
      label="Live sessions per member"
      labelFor="live-session-limit-input"
      help={[
        'Subsessions included. Empty or 0 is no limit.',
        saved ? `Now: ${saved}.` : 'Now: no limit.',
        suggested > 0 && `${suggested} is the most any member has live now.`,
      ].filter(Boolean).join(' ')}
      control={(
        <div className="flex items-center gap-2">
          <Input
            id="live-session-limit-input"
            className="w-24"
            type="text"
            inputMode="numeric"
            placeholder="No limit"
            value={shown}
            disabled={saving}
            onChange={(event) => setDraft(event.target.value)}
          />
          {suggested > 0 && (
            <Button size="sm" variant="secondary" disabled={saving || String(suggested) === shown} onClick={() => setDraft(String(suggested))}>
              Use {suggested}
            </Button>
          )}
          <Button size="sm" disabled={draft === null || saving || invalid !== null || typed === saved} onClick={save}>
            {saving ? 'Saving…' : 'Save'}
          </Button>
        </div>
      )}
    >
      {(invalid ?? saveError) && <p role="alert" className="text-ui-sm text-state-failed">{invalid ?? saveError}</p>}
      <HowItWorks>
        <p>A member may have this many open sessions when they start or reopen one. Past it a launch or relaunch is refused and a subsession waits until one closes; a handoff can still take a member over it.</p>
        {suggested > 0 && <p>At {suggested}, the member with the most live sessions can start no more until one closes.</p>}
      </HowItWorks>
    </SettingRow>
  )
}

function DockerInRunsRow({ client }: { client: Api }) {
  const caps = useCapability()
  const { status, error, justInstalled, install, read } = useSysbox(client)
  if (!caps.hasMethod('server.sysbox.status')) return null
  if (!status) {
    return (
      <SettingRow id="docker" label="Docker inside sessions" help={error ? null : 'Reading Docker support…'}>
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        {error && <TryAgain onClick={read} />}
      </SettingRow>
    )
  }
  const { state, reason, log } = status
  const installing = state === 'installing'
  const command = rootCommand(status)
  const states = {
    on: ['On', 'Agents can run docker, compose and buildx in their sessions.'],
    off: ['Off', reason || 'Lets agents build and run containers inside their own sessions, isolated from this server. Installs the Sysbox runtime.'],
    unsupported: ['Unavailable on this host', reason],
    installing: ['Installing', undefined],
    failed: ['Install failed', reason],
  } as const
  const [title, detail] = states[state]
  return (
    <SettingRow
      id="docker"
      label="Docker inside sessions"
      help={(
        <>
          <p className="text-text">{title}</p>
          {detail && <p className="whitespace-pre-wrap break-words">{detail}</p>}
        </>
      )}
      control={((state === 'off' && !command) || state === 'failed') && (
        <Button size="sm" variant="secondary" onClick={install}>
          {state === 'failed' ? 'Try again' : 'Install'}
        </Button>
      )}
    >
      <p role="status" className="flex items-center gap-2 text-ui-sm text-muted empty:hidden">
        {installing && <><Spinner />Installing… this takes a minute or two</>}
        {justInstalled && state === 'on' && 'New sessions get it now. Reopen your Environment to use it there.'}
      </p>
      {command && <CopyableCommand command={command} />}
      {error && <p role="alert" className="whitespace-pre-wrap break-words text-ui-sm text-state-failed">{error}</p>}
      {state === 'failed' && log && (
        <Collapsible className="flex min-w-0 flex-col text-ui-sm text-muted">
          <CollapsibleTrigger className="-ml-1 min-h-6 w-auto self-start pr-1.5 text-ui-sm hover:text-text">Show output</CollapsibleTrigger>
          <CollapsibleContent className="overflow-hidden pt-1.5">
            <CodeBlock className="max-h-48 overflow-auto whitespace-pre-wrap break-words">{log}</CodeBlock>
          </CollapsibleContent>
        </Collapsible>
      )}
    </SettingRow>
  )
}
