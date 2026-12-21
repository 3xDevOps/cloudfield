import { useEffect, useState } from 'react'
import { Confirm } from '@/components/confirm'
import { modeLabel } from '@/components/launch/modes'
import { SavedIssues, savedOwnLogins } from '@/components/launch/saved-defaults'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Switch } from '@/components/ui/switch'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import type { Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { FallbackPolicy, LaunchDefaultsResult, Member, SavedLaunchDefaults } from '@/lib/types'
import { autoAllowFeature, implicitAllow, permissionPromptDefaultsFeature, stillAsked } from '@/routes/run/auto-allow'
import { HowItWorks } from '@/components/ui/collapsible'
import { SettingRow, SettingsSection, TryAgain } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import { refreshLaunchDefaults, saveLaunchDefaults, useLaunchDefaults, useLaunchDefaultsRead } from '@/store/launch-defaults'

const fallbackWords: Record<FallbackPolicy, string> = {
  automatic: 'Any account you may launch on',
  ordered: 'Only the listed accounts, in order',
  off: 'Off',
}

const ownAccount = 'own'

function AlwaysAllowRow({ client, result }: { client: Api; result: LaunchDefaultsResult | null }) {
  const features = useStore((s) => s.info?.features)
  const defaults = features?.includes(permissionPromptDefaultsFeature)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const prompts = result?.permission_prompts
  if (!(defaults || features?.includes(autoAllowFeature)) || !prompts) return null
  const on = prompts.state === 'allow'
  const implicit = implicitAllow(prompts, defaults)
  const since = prompts.set_at && new Date(prompts.set_at).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
  const sessions = `${prompts.sessions} running session${prompts.sessions === 1 ? '' : 's'}`
  const status = implicit ? 'On by default' : since ? `On since ${since}` : 'On'
  const set = (allow: boolean) => {
    setBusy(true)
    setError(null)
    client.permissionPromptsSet(allow ? 'allow' : 'ask', prompts.state).then(
      // The answer is what the server holds. It is also read through the store, so a read already under way cannot land
      // after this and show the old state.
      (next) => {
        const current = useLaunchDefaults.getState().result
        if (current) useLaunchDefaults.setState({ result: { ...current, permission_prompts: next } })
        return refreshLaunchDefaults(client)
      },
      // A refusal can mean this page is behind: read the setting again, so the switch shows it and the next click replaces it.
      (err: unknown) => { setError(errorSentence(err)); void refreshLaunchDefaults(client) },
    ).finally(() => setBusy(false))
  }
  return (
    <SettingRow
      label={defaults ? 'Always allow tool requests' : 'Always allow in all my sessions'}
      labelFor="settings-always-allow"
      help={defaults ? (
        <>
          <p>{on
            ? `${status}: Cloudfield allows eligible tool requests once each in new Enhanced sessions on your own and shared accounts, and in Background with an adapter.`
            : 'Off: every tool request sent to Cloudfield waits in Needs you.'}</p>
          {on && !implicit && prompts.sessions > 0 && <p>This covers {sessions}.</p>}
        </>
      ) : on
        ? <>{status}. Cloudfield allows the agent&apos;s tool requests in your {sessions} and in every Enhanced session you launch. {stillAsked}</>
        : `Off: agents ask before each tool use that needs permission. Turning it on allows them in your ${sessions} and in every Enhanced session you launch. ${stillAsked}`}
      control={<Switch id="settings-always-allow" checked={on} disabled={busy} onCheckedChange={set} />}
    >
      {defaults && <HowItWorks><p>An agent&apos;s own settings may still skip asking. {stillAsked}</p></HowItWorks>}
      {defaults && (implicit || !on) && (
        <p className="text-ui-sm text-muted">
          {implicit ? 'Allow in all my sessions' : 'Turning this back on'} also covers custom commands{prompts.sessions > 0 && ` and ${sessions}`}.{' '}
          It clears your Ask choices on running top-level sessions. Pending requests stay open.
        </p>
      )}
      {implicit && <Button variant="secondary" size="sm" className="self-start" disabled={busy} onClick={() => set(true)}>Allow in all my sessions</Button>}
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
    </SettingRow>
  )
}

export function LaunchDefaultsSection({ client }: { client: Api }) {
  const identity = useStore((s) => s.identityKey)
  return <SavedLaunchDefaults key={identity ?? ''} client={client} />
}

function SavedLaunchDefaults({ client }: { client: Api }) {
  const cap = useCapability()
  const self = useStore((s) => s.info?.member.id ?? '')
  const [attempt, setAttempt] = useState(0)
  const { result, error: readError } = useLaunchDefaultsRead(client, attempt)
  const [accounts, setAccounts] = useState<Member[]>([])
  const [accountsError, setAccountsError] = useState<string | null>(null)
  const [accountsAttempt, setAccountsAttempt] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [clearing, setClearing] = useState(false)
  const editable = cap.hasMethod('launch.defaults.set')

  useEffect(() => {
    let live = true
    setAccountsError(null)
    client.accountList().then(
      (access) => live && setAccounts(access.accounts),
      (err: unknown) => live && setAccountsError(`Shared accounts could not be read: ${errorSentence(err)}`),
    )
    return () => { live = false }
  }, [client, accountsAttempt])

  if (!cap.hasMethod('launch.defaults.get')) return null

  const name = (id: string) => !id || id === self ? 'Your own account' : accounts.find((member) => member.id === id)?.display_name ?? id
  const change = (next: (current: SavedLaunchDefaults) => SavedLaunchDefaults) => {
    setBusy(true)
    setError(null)
    saveLaunchDefaults(next, client).catch((err: unknown) => setError(errorSentence(err))).finally(() => setBusy(false))
  }
  const defaults = result?.defaults ?? {}
  const agents = Object.entries(defaults.agents ?? {}).sort(([a], [b]) => a.localeCompare(b))
  const saved = result !== null && result.revision > 0
  const disabled = !editable || result === null || busy
  const fallback = defaults.fallback
  const ownLogins = savedOwnLogins(defaults, self)
  const unusable = new Set((result?.invalid ?? []).filter((issue) => issue.field === 'account_member_id' || issue.field === 'fallback.order').map((issue) => issue.value))
  const removeUnusable = () => change((current) => {
    const order = (current.fallback?.order ?? []).filter((id) => !unusable.has(id))
    return {
      ...current,
      account_member_id: unusable.has(current.account_member_id ?? '') ? '' : current.account_member_id,
      ...(current.fallback?.policy === 'ordered' ? { fallback: order.length ? { policy: 'ordered' as const, order } : { policy: 'off' as const } } : {}),
    }
  })
  const accountChoices = accounts.some((member) => member.id === defaults.account_member_id) || !defaults.account_member_id
    ? accounts
    : [...accounts, { id: defaults.account_member_id, display_name: defaults.account_member_id } as Member]

  return (
    <SettingsSection title="Saved defaults" id="saved-launch-defaults">
      <SettingRow
        label="Last saved"
        help={result === null
          ? readError ? null : 'Reading your saved defaults…'
          : saved
            ? `New session starts from these on every device. Saved by ${result.source === 'assistant' ? 'the Assistant' : 'you'}${result.updated_at ? ` on ${new Date(result.updated_at).toLocaleString()}` : ''}.`
            : 'Nothing saved yet. Launching from New session saves its agent, mode and model here.'}
        control={saved && editable && <Button size="sm" variant="secondary" disabled={disabled} onClick={() => setClearing(true)}>Clear</Button>}
      >
        {(error ?? readError) && <Callout tone="failed" role="alert">{error ?? readError}</Callout>}
        {readError && result === null && (
          <TryAgain onClick={() => { useLaunchDefaults.setState({ error: null }); setAttempt((n) => n + 1) }} />
        )}
        {result && <SavedIssues title="Not usable now" issues={result.invalid ?? []} />}
        {editable && unusable.size > 0 && (
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="secondary" disabled={disabled} onClick={removeUnusable}>Remove unusable accounts</Button>
            <span className="text-ui-sm text-muted">Starts on your own account and drops them from the fallback order, or turns fallback off when none are left.</span>
          </div>
        )}
        {result?.unknown?.length ? (
          <ul aria-label="Not checked" className="flex flex-col gap-1 text-ui-sm text-muted">
            {result.unknown.map((issue) => <li key={`${issue.field}:${issue.value}`}>Not checked: {issue.reason}</li>)}
          </ul>
        ) : null}
      </SettingRow>
      <AlwaysAllowRow client={client} result={result} />
      {saved && (
        <SettingRow label="Agent" help={defaults.agent ? `New launches preselect ${defaults.agent}.` : 'No agent saved. New session picks the newest session\'s agent.'}>
          {agents.length > 0 && (
            <ul aria-label="Saved agent choices" className="flex flex-col gap-1">
              {agents.map(([agent, choice]) => (
                <li key={agent} className="flex min-h-7 items-center gap-2 text-ui coarse:min-h-11">
                  <span className="min-w-0 flex-1 truncate">
                    <span className="font-medium">{agent}</span>
                    <span className="text-muted"><span className="text-icon-faint"> / </span>{choice.mode ? modeLabel(choice.mode) : 'Default mode'}<span className="text-icon-faint"> / </span>{choice.model ? choice.model : 'Default model'}</span>
                  </span>
                  {editable && (
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={disabled}
                      aria-label={`Forget ${agent}`}
                      onClick={() => change((current) => {
                        const rest = { ...current.agents }
                        delete rest[agent]
                        return { ...current, agents: rest, ...(current.agent === agent ? { agent: '' } : {}) }
                      })}
                    >
                      Forget
                    </Button>
                  )}
                </li>
              ))}
            </ul>
          )}
        </SettingRow>
      )}
      {accountsError && (
        <div className="flex min-w-0 flex-col gap-2.5 py-3 pr-3 pl-3.5">
          <Callout tone="failed" role="alert">{accountsError}</Callout>
          <TryAgain onClick={() => setAccountsAttempt((n) => n + 1)} />
        </div>
      )}
      <SettingRow
        label="Account"
        labelFor="settings-launch-account"
        help="Whose logins and usage a launch runs on. A teammate's works only while they share it with you."
        control={(
          <Select
            value={defaults.account_member_id || ownAccount}
            disabled={disabled}
            onValueChange={(next) => change((current) => ({ ...current, account_member_id: next === ownAccount ? '' : next }))}
          >
            <SelectTrigger id="settings-launch-account" className="w-56 max-w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={ownAccount}>Your own account</SelectItem>
              {accountChoices.filter((member) => member.id !== self).map((member) => (
                <SelectItem key={member.id} value={member.id}>{name(member.id)}</SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      />
      <SettingRow
        label="Fallback"
        labelFor="settings-launch-fallback"
        help={ownLogins
          ? 'A Claude Code launch moves only between your own logins, never to another account; any other agent\'s launch does not move. Change it in New session, then Save as default.'
          : fallback?.policy === 'ordered'
            ? `When usage runs out, a launch moves to ${(fallback.order ?? []).map(name).join(', then ')}. Reorder the list in New session.`
            : 'Where a launch moves when usage runs out. Set the order in New session, then Save as default.'}
        control={(
          <Select
            value={fallback?.policy ?? 'automatic'}
            disabled={disabled}
            onValueChange={(next) => change((current) => ({ ...current, fallback: next === 'ordered' ? current.fallback : { policy: next as FallbackPolicy } }))}
          >
            <SelectTrigger id="settings-launch-fallback" className="w-56 max-w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {(['automatic', 'off', ...(fallback?.policy === 'ordered' ? ['ordered' as const] : [])] as FallbackPolicy[]).map((policy) => (
                <SelectItem key={policy} value={policy}>{policy === 'ordered' && ownLogins ? 'Your logins only' : fallbackWords[policy]}</SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      />
      {clearing && (
        <Confirm
          title="Clear your saved defaults?"
          description="New session goes back to Cloudfield's defaults on every device until a launch saves new ones."
          tone="danger"
          action="Clear defaults"
          pending="Clearing…"
          onConfirm={() => saveLaunchDefaults(() => null, client)}
          onClose={() => setClearing(false)}
        />
      )}
    </SettingsSection>
  )
}
