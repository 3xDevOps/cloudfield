import { Fragment, useEffect, useRef, useState } from 'react'
import { AssistantAccountCheck } from '@/components/assistant/account-check'
import { useAssistantAllowed } from '@/components/assistant/button'
import { HeldResume } from '@/components/assistant/held'
import { AssistantSignIn } from '@/components/assistant/sign-in'
import { Confirm } from '@/components/confirm'
import { ModelPicker } from '@/components/launch/model-picker'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Switch } from '@/components/ui/switch'
import type { Api } from '@/lib/api'
import type { AssistantSettings } from '@/lib/assistant-types'
import { errorSentence } from '@/lib/format'
import { shortcutLabel } from '@/lib/keybindings'
import { ApprovalRulesSection } from '@/routes/settings/approval-rules'
import { HowItWorks } from '@/components/ui/collapsible'
import { SettingRow, SettingsSection, TryAgain } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { refreshAssistant } from '@/store/assistant-stream'
import { useCapability } from '@/store/hooks'
import { useKept } from '@/store/kept'

export const autoApproveLabel = 'Let the assistant act without asking'

export const autoApproveWarning =
  'The assistant will launch sessions, message and stop your sessions and save your environment on its own, with no approval card. Text it reads from sessions, files or web pages could steer it into doing so.'

const heldHelp = 'Held. The Assistant asks on a card until you resume.'

const scope: [string, string][] = [
  ['Without a card', 'Launching sessions, messaging and stopping your own sessions, saving your environment. Each is noted in the Assistant’s conversation before it runs.'],
  ['Always asks', 'Messaging or stopping another member’s session.'],
  ['Not affected', 'The Assistant’s own shell and file tools, which run without asking either way.'],
]

export function AssistantSection({ client, onSettings }: { client: Api; onSettings?: (settings: AssistantSettings) => void }) {
  const available = useAssistantAllowed()
  const cap = useCapability()
  const [loaded, setLoaded] = useKept<AssistantSettings | null>('assistant:settings', null)
  const stored = useStore((s) => s.assistantStatus?.auto_approve)
  const held = useStore((s) => Boolean(s.assistantStatus?.resume))
  const on = loaded === null ? null : (stored ?? loaded.auto_approve)
  const [busy, setBusy] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [attempt, setAttempt] = useState(0)

  // The kept answer may be older than what the page has learned since: only this visit's reads report.
  const kept = useRef(loaded)
  useEffect(() => {
    if (loaded && loaded !== kept.current) onSettings?.(loaded)
  }, [loaded, onSettings])

  useEffect(() => {
    if (!available) return
    let live = true
    client.assistantSettings().then(
      (s) => live && setLoaded(s),
      (err: unknown) => live && setError(errorSentence(err)),
    )
    return () => {
      live = false
    }
  }, [client, available, attempt, setLoaded])

  // The switch may change on another device: read the settings again when the page comes back, as the panel reads the status.
  useEffect(() => {
    if (!available) return
    const reread = () => {
      if (document.visibilityState !== 'visible') return
      client.assistantSettings().then(setLoaded, (err: unknown) => setError(errorSentence(err)))
    }
    window.addEventListener('focus', reread)
    document.addEventListener('visibilitychange', reread)
    return () => {
      window.removeEventListener('focus', reread)
      document.removeEventListener('visibilitychange', reread)
    }
  }, [client, available, setLoaded])

  if (!available) return null

  const show = (s: AssistantSettings, reread = false) => {
    setLoaded(s)
    const status = useStore.getState().assistantStatus
    if (status) useStore.getState().setAssistantStatus({ ...status, ...s, resume: s.use_assistant === false ? undefined : status.resume })
    if (!status || reread) void refreshAssistant(useStore, client)
  }
  // The switch and auto-approval change what the hold keeps, which the settings reply does not carry.
  const showAndRead = (s: AssistantSettings) => show(s, true)
  const used = loaded === null ? null : loaded.use_assistant !== false
  // A refused change may still have been stored, so the row shows what the server holds.
  const save = (next: boolean) => client.assistantSettings({ auto_approve: next }).then(showAndRead, async (err: unknown) => {
    await client.assistantSettings().then(showAndRead, () => {})
    throw err
  })
  const turnOff = () => {
    setBusy(true)
    setError(null)
    save(false).catch((err: unknown) => setError(errorSentence(err))).finally(() => setBusy(false))
  }

  const help = on === null
    ? error ? null : 'Reading the setting…'
    : on
      ? held ? heldHelp : 'Launches, messages and stops your sessions and saves your environment without a card. Another member’s session always asks.'
      : 'Asks on a card before it launches, messages or stops a session, or saves your environment.'

  return (
    <>
    <UseSection client={client} used={used} onSaved={showAndRead} />
    {used && <SignInSection client={client} />}
    <ModelSection client={client} settings={loaded} used={used} onSaved={show} />
    <SettingsSection title="Approvals" id="auto-approve">
      <SettingRow
        label={autoApproveLabel}
        labelFor="settings-assistant-auto-approve"
        help={help}
        control={(
          <Switch
            id="settings-assistant-auto-approve"
            checked={on === true}
            disabled={on === null || busy}
            onCheckedChange={(checked) => {
              setError(null)
              if (checked) setConfirming(true)
              else turnOff()
            }}
          />
        )}
      >
        <HowItWorks>
          <dl aria-label="What auto-approval covers" className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 [&_dd]:text-text">
            {scope.map(([term, text]) => (
              <Fragment key={term}>
                <dt>{term}</dt>
                <dd className="min-w-0">{text}</dd>
              </Fragment>
            ))}
          </dl>
        </HowItWorks>
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        {error && on === null && (
          <TryAgain onClick={() => { setError(null); setAttempt((n) => n + 1) }} />
        )}
      </SettingRow>
      {confirming && (
        <Confirm
          title="Let the assistant act without asking?"
          description={autoApproveWarning}
          action="Turn on"
          pending="Turning on…"
          onConfirm={() => save(true)}
          onDone={() => {}}
          onClose={() => setConfirming(false)}
        />
      )}
    </SettingsSection>
    {cap.hasMethod('assistant.rules') && <ApprovalRulesSection client={client} />}
    </>
  )
}

/** The Use the Assistant switch. Off, every other assistant surface hides and the server starts nothing for it. */
function UseSection({ client, used, onSaved }: { client: Api; used: boolean | null; onSaved: (s: AssistantSettings) => void }) {
  const [saving, setSaving] = useState<boolean | null>(null)
  const [error, setError] = useState<string | null>(null)
  const set = (on: boolean) => {
    setSaving(on)
    setError(null)
    client.assistantSettings({ use_assistant: on }).then(onSaved, async (err: unknown) => {
      setError(errorSentence(err))
      // Turning off stores the choice before it stops the assistant, so a failure may still have turned it off.
      await client.assistantSettings().then(onSaved, () => {})
    }).finally(() => setSaving(null))
  }
  const on = saving ?? used
  // The other assistant surfaces stay hidden until a status read succeeds; this is where a failed one shows.
  const statusError = useStore((s) => (s.assistantStatus ? null : s.assistantStatusError))
  const surfaces = `The Assistant button and phone tab, its panel, ${shortcutLabel('assistant')}, and the Ask Cloudfield and Fix this buttons`
  const help = on === null
    ? 'Reading the setting…'
    : on
      ? 'Turning it off hides it everywhere but this page and ends a running turn. Your conversation is kept.'
      : 'Hidden everywhere but this page, and nothing runs for it. Your conversation is kept.'
  return (
    <SettingsSection title="On or off" id="assistant-use">
      <SettingRow
        label="Use the Assistant"
        labelFor="settings-assistant-use"
        help={help}
        control={(
          <Switch
            id="settings-assistant-use"
            checked={on === true}
            disabled={on === null || saving !== null}
            onCheckedChange={set}
          />
        )}
      >
        <HowItWorks><p>{surfaces} show only while it is on. Nothing starts for it until you send it a message.</p></HowItWorks>
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        {on && <HeldResume client={client} where="settings" />}
        {statusError && (
          <>
            <Callout tone="failed" role="alert">{`Could not read the Assistant’s status, so its other surfaces stay hidden: ${statusError}`}</Callout>
            <TryAgain onClick={() => void refreshAssistant(useStore, client)} />
          </>
        )}
      </SettingRow>
    </SettingsSection>
  )
}

/** The model the assistant uses, from the list the launch dialog's model picker shows for its agent. */
function ModelSection({ client, settings, used, onSaved }: { client: Api; settings: AssistantSettings | null; used: boolean | null; onSaved: (s: AssistantSettings) => void }) {
  const agent = useStore((s) => s.assistantStatus?.agent)
  const name = useStore((s) => s.assistantStatus?.agents.find((a) => a.name === agent)?.display_name) ?? agent
  // The pick shows at once while it saves; a refusal goes back to the stored value.
  const [saving, setSaving] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const value = agent && settings?.model_agent === agent ? (settings.model ?? '') : ''
  const listed = useStore((s) => (agent ? s.agentModels[`/${agent}`]?.result?.models : undefined))
  const unlisted = Boolean(value) && saving === null && Boolean(listed?.length) && !listed?.some((model) => model.id === value)
  const pick = (model: string) => {
    if (!agent) return
    setSaving(model)
    setError(null)
    client.assistantSettings({ model, model_agent: agent }).then(onSaved, (err: unknown) => setError(errorSentence(err))).finally(() => setSaving(null))
  }
  const help = !agent
    ? used === false ? 'Turn on Use the Assistant above to choose its agent and sign in.' : 'Choose the Assistant’s agent first: open the Assistant and sign in.'
    : settings === null
      ? 'Reading the setting…'
      : used === false
        ? 'Turn on Use the Assistant above to change the model.'
        : `Applies from its next turn on ${name}. If ${name} refuses the model, the Assistant keeps its current one and says why.`
  return (
    <SettingsSection title="Model" id="assistant-model">
      <SettingRow
        label="Model the assistant uses"
        labelFor="settings-assistant-model"
        help={help}
        stackControl
        control={agent && settings && (used === false ? (
          // Listing the models can start the member's environment, which nothing does for the assistant while it is off.
          <span id="settings-assistant-model" className="text-ui-sm text-muted">{`Model: ${value ? (listed?.find((model) => model.id === value)?.name ?? value) : 'Agent default'}`}</span>
        ) : (
          <ModelPicker
            id="settings-assistant-model"
            harness={agent}
            value={saving ?? value}
            onChange={pick}
            disabled={saving !== null}
            align="end"
            plainDefault
            className="w-full sm:w-64"
          />
        ))}
      >
        {unlisted && <p className="text-ui-sm text-muted">{`Not in ${name}’s list now. The Assistant still asks for it; pick another model or Agent default to change it.`}</p>}
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
      </SettingRow>
    </SettingsSection>
  )
}

/** Signs an agent in again for the assistant, as when its sign-in expired: a sign-in that is still there counts as ready. */
function SignInSection({ client }: { client: Api }) {
  const agents = useStore((s) => s.assistantStatus?.agents)
  const [signing, setSigning] = useState('')
  if (!agents?.length) return null
  return (
    <SettingsSection title="Sign-in" id="assistant-sign-in">
      {agents.map((agent) => (
        <SettingRow
          key={agent.name}
          label={<span className="inline-flex items-center gap-2"><AgentGlyph agent={agent.name} colored />{agent.display_name}</span>}
          help={agent.ready ? 'Signed in for the Assistant.' : agent.reason}
          control={signing !== agent.name && (
            <Button size="sm" variant="secondary" onClick={() => setSigning(agent.name)}>{agent.ready ? 'Sign in again' : 'Sign in'}</Button>
          )}
        >
          {agent.ready && signing !== agent.name && <AssistantAccountCheck agent={agent.name} client={client} />}
          {signing === agent.name && (
            <AssistantSignIn
              agent={agent}
              client={client}
              onDone={() => {
                setSigning('')
                void refreshAssistant(useStore, client)
              }}
            />
          )}
        </SettingRow>
      ))}
    </SettingsSection>
  )
}
