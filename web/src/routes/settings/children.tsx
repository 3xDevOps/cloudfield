import { Fragment, type ReactNode, useEffect, useState } from 'react'
import { AgentsError, offersAgents, SubsessionAgents } from '@/components/launch/subsession-agents'
import { Callout } from '@/components/ui/callout'
import { Switch } from '@/components/ui/switch'
import type { Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { ChildLimits, ChildSettingsParams } from '@/lib/types'
import { HowItWorks } from '@/components/ui/collapsible'
import { SettingRow, SettingsSection, TryAgain } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { saveChildSettings, useChildSettings, useChildSettingsRead } from '@/store/children'
import { useCapability } from '@/store/hooks'
import { useKept } from '@/store/kept'

export const childRunsLabel = 'Let my sessions start subsessions'

const scope: [string, string][] = [
  ['Allows', "Your agent can start another agent on your account or a shared one, message it and receive its result."],
  ['Limits', "Workspace budget and subsession limits apply."],
  ['One session', "Options > Subsessions in New session, or More > Allow subsessions on a session, overrides this for that session."],
]

export function limitsText(limits: ChildLimits): string {
  return `${limits.max_live} subsessions busy at once per parent session (more queue).`
}

/** The workspace's child-run limits as a sentence: read, reading, or the refusal. */
function useChildLimitsText(client: Api, workspaceID: string, seq = 0): string {
  const [read, setRead] = useKept<string | null>(`child-limits:${workspaceID}`, null)
  useEffect(() => {
    let live = true
    client.workspaceChildLimits(workspaceID).then(
      (limits) => live && setRead(limitsText(limits)),
      (err: unknown) => live && setRead(errorSentence(err)),
    )
    return () => {
      live = false
    }
  }, [client, workspaceID, seq, setRead])
  return read ?? 'Reading the limits…'
}

export function ChildLimitsRow({ client, workspaceID, seq, control }: { client: Api; workspaceID: string; seq: number; control: ReactNode }) {
  return <SettingRow label="Subsessions" help={useChildLimitsText(client, workspaceID, seq)} control={control} />
}

function WorkspaceLimits({ client }: { client: Api }) {
  const workspaceID = useStore((s) => s.activeWorkspace)
  const name = useStore((s) => s.workspaces[s.activeWorkspace]?.name)
  const text = useChildLimitsText(client, workspaceID)
  return <SettingRow id="child-limits" label={`Limits in ${name ?? workspaceID}`} help={`${text} Admins set this in workspace settings.`} />
}

export function ChildRunsSection({ client }: { client: Api }) {
  const cap = useCapability()
  const workspace = useStore((s) => s.activeWorkspace !== '')
  const [attempt, setAttempt] = useState(0)
  const settings = useChildSettingsRead(client, attempt)
  const readError = useChildSettings((s) => s.error)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  if (!cap.hasMethod('child.settings')) return null

  // A refused change may still have been stored, so the rows show what the server holds.
  const change = (params: ChildSettingsParams) => {
    setBusy(true)
    setError(null)
    saveChildSettings(params, client).catch(async (err: unknown) => {
      await saveChildSettings({}, client).catch(() => {})
      throw err
    }).catch((err: unknown) => setError(errorSentence(err))).finally(() => setBusy(false))
  }
  const disabled = settings === null || busy
  const help = settings === null
    ? readError ? null : 'Reading the setting…'
    : settings.enabled
      ? 'On by default. You own each subsession.'
      : 'New subsessions are blocked.'

  return (
    <SettingsSection title="Subsessions" id="child-runs">
      <SettingRow
        label={childRunsLabel}
        labelFor="settings-child-runs"
        help={help}
        control={(
          <Switch
            id="settings-child-runs"
            checked={settings?.enabled === true}
            disabled={disabled}
            onCheckedChange={(checked) => change({ enabled: checked })}
          />
        )}
      >
        <HowItWorks>
          <dl aria-label="What subsessions cover" className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 [&_dd]:text-text">
            {scope.map(([term, text]) => (
              <Fragment key={term}>
                <dt>{term}</dt>
                <dd className="min-w-0">{text}</dd>
              </Fragment>
            ))}
          </dl>
        </HowItWorks>
        {(error ?? readError) && <Callout tone="failed" role="alert">{error ?? readError}</Callout>}
        {readError && settings === null && (
          <TryAgain onClick={() => { useChildSettings.setState({ error: null }); setAttempt((n) => n + 1) }} />
        )}
      </SettingRow>
      {settings && offersAgents(settings) && (
        <SettingRow
          label="Subsession agents"
        >
          <SubsessionAgents inline settings={settings} disabled={busy} client={client} onSignIn={() => useStore.getState().navigate('agents')} />
          <AgentsError settings={settings} />
        </SettingRow>
      )}
      {workspace && cap.hasMethod('workspace.child_limits') && <WorkspaceLimits client={client} />}
    </SettingsSection>
  )
}
