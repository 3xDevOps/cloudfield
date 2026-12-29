import { useState } from 'react'
import { Confirm } from '@/components/confirm'
import { modeLabel } from '@/components/launch/modes'
import { SavedIssues } from '@/components/launch/saved-defaults'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Switch } from '@/components/ui/switch'
import type { Api } from '@/lib/api'
import { clockTime, errorSentence } from '@/lib/format'
import type { LaunchDefaultsResult, SavedLaunchDefaults } from '@/lib/types'
import { autoAllowFeature, implicitAllow, permissionPromptDefaultsFeature, stillAsked } from '@/routes/run/auto-allow'
import { HowItWorks } from '@/components/ui/collapsible'
import { SettingRow, SettingsSection, TryAgain } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { useAllowForNowUntil } from '@/store/allow-for-now'
import { useCapability } from '@/store/hooks'
import { refreshLaunchDefaults, saveLaunchDefaults, useLaunchDefaults, useLaunchDefaultsRead } from '@/store/launch-defaults'

function AlwaysAllowRow({ client, result }: { client: Api; result: LaunchDefaultsResult | null }) {
  const features = useStore((s) => s.info?.features)
  const defaults = features?.includes(permissionPromptDefaultsFeature)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const prompts = result?.permission_prompts
  const until = useAllowForNowUntil()
  const launch = result?.launch_permission_prompts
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
            ? `${status}. For sessions that follow this setting, Cloudfield allows eligible tool requests once each in ${implicit ? 'new ' : ''}Enhanced sessions and in Background with an adapter.`
            : until ? 'Off.' : 'Off. In sessions that follow this setting, each tool request sent to Cloudfield waits in Needs you.'} Check Details → Permission prompts for a session’s own choice.</p>
          {launch && <p>New sessions use your saved choice, <strong>{launch === 'ask' ? 'Ask me' : 'Always allow'}</strong>. Changing this setting replaces it.</p>}
          {on && !implicit && prompts.sessions > 0 && <p>This covers {sessions}.</p>}
        </>
      ) : on
        ? <>{status}. Cloudfield allows the agent&apos;s tool requests in your {sessions} and in every Enhanced session you launch. {stillAsked}</>
        : `Off: agents ask before each tool use that needs permission. Turning it on allows them in your ${sessions} and in every Enhanced session you launch. ${stillAsked}`}
      control={<Switch id="settings-always-allow" checked={on} disabled={busy} onCheckedChange={set} />}
    >
      {until && <Callout tone="warning">Always allow for now overrides Ask me until {clockTime(until)}. Turn off early in Status.</Callout>}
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
  const [attempt, setAttempt] = useState(0)
  const { result, error: readError } = useLaunchDefaultsRead(client, attempt)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [clearing, setClearing] = useState(false)
  const editable = cap.hasMethod('launch.defaults.set')

  if (!cap.hasMethod('launch.defaults.get')) return null

  const change = (next: (current: SavedLaunchDefaults) => SavedLaunchDefaults) => {
    setBusy(true)
    setError(null)
    saveLaunchDefaults(next, client).catch((err: unknown) => setError(errorSentence(err))).finally(() => setBusy(false))
  }
  const defaults = result?.defaults ?? {}
  const agents = Object.entries(defaults.agents ?? {}).sort(([a], [b]) => a.localeCompare(b))
  const saved = result !== null && result.revision > 0
  const disabled = !editable || result === null || busy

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
