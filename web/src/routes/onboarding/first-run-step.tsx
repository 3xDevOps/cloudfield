import { type ReactNode, useEffect, useState } from 'react'
import { useDictating } from '@/components/dictation/state'
import { needsTask, RunFields, useAgentChoice } from '@/components/launch/run-fields'
import { Rocket } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { Spinner } from '@/components/ui/spinner'
import { type Api } from '@/lib/api'
import { canLaunch } from '@/lib/commands'
import { message } from '@/lib/format'
import type { Workspace } from '@/lib/types'
import { Step } from '@/routes/onboarding/layout'
import { CONNECTORS_SECTION_ID } from '@/routes/settings/connectors'
import { sameIdentity, useStore } from '@/store'
import { rememberChoice, useLaunchDefaultsRead } from '@/store/launch-defaults'
import { useCapability, useSelfRole, useWaitingForGrant } from '@/store/hooks'
import { useSourceCheck } from '@/components/use-source-check'

const sessionLead = 'A session is one agent on its own branch, in its own sandbox on the server'

export function FirstRunStep({
  client,
  workspace,
  back,
  onBackToRepository,
  onBackToAgent,
}: {
  client: Api
  workspace: Workspace | null
  back?: ReactNode
  onBackToRepository: () => void
  onBackToAgent: () => void
}) {
  const navigate = useStore((s) => s.navigate)
  const setOnboarded = useStore((s) => s.setOnboarded)
  const upsertRun = useStore((s) => s.upsertRun)
  // The draft outlives this component: the header can jump to another step
  // and back, which unmounts it.
  const draft = useStore((s) => s.onboardingFirstRun)
  const setDraft = useStore((s) => s.setOnboardingFirstRun)
  const caps = useCapability()
  const launchable = canLaunch({ cap: caps, role: useSelfRole() })
  const saved = useLaunchDefaultsRead(client)
  const dictating = useDictating()
  const choice = useAgentChoice({ saved, preferred: draft.harness, preferredModel: draft.model, preferredEffort: draft.effort, client })
  const source = useSourceCheck(client, workspace?.id)
  const waitingForGrant = useWaitingForGrant()
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const { harness, mode, model, effort, agentError, noAgents } = choice

  useEffect(() => {
    const current = useStore.getState().onboardingFirstRun
    if (harness && harness !== current.harness) setDraft({ ...current, harness })
  }, [harness, setDraft])

  useEffect(() => {
    const current = useStore.getState().onboardingFirstRun
    if (harness && model !== (current.model ?? '')) setDraft({ ...current, model })
  }, [harness, model, setDraft])

  useEffect(() => {
    const current = useStore.getState().onboardingFirstRun
    if (harness && effort !== (current.effort ?? '')) setDraft({ ...current, effort })
  }, [harness, effort, setDraft])

  const goToBoard = () => {
    setOnboarded(true)
    navigate('board')
  }

  const skip = (
    <>
      <Button variant="secondary" className="mr-auto" aria-describedby="skip-first-session" onClick={goToBoard}>
        Skip and go to board
      </Button>
      <p id="skip-first-session" className="-order-1 w-full text-ui-sm text-muted sm:order-none sm:w-auto sm:flex-1">
        {draft.task.trim() && 'Skipping clears your draft. '}Return through Settings &gt; Setup guide.
      </p>
    </>
  )

  if (!workspace) {
    return (
      <Step
        label="First session"
        title="Start your first session"
        lead={`${sessionLead}. ${waitingForGrant ? 'Ask the workspace owner or a super admin for access before you start a session.' : "It starts from a workspace's base branch, so choose a workspace first."}`}
        actions={<>{skip}{back}<Button onClick={onBackToRepository}>{waitingForGrant ? 'Check workspace access' : 'Choose a repository'}</Button></>}
      />
    )
  }

  const ready = launchable && source.checked && source.error === null && harness !== '' && !needsTask(mode, draft.task) && !dictating
  const why = !launchable ? 'You cannot launch sessions here'
    : !source.checked ? 'Checking the base branch'
    : source.error !== null ? 'The base branch is not ready'
    : harness === '' ? 'Choose an agent'
    : dictating ? 'Stop dictating first'
    : needsTask(mode, draft.task) ? 'Write a task first'
    : undefined

  const launch = async () => {
    if (!ready) return
    setBusy(true)
    setError(null)
    try {
      const task = draft.task.trim()
      const chosenModel = model.trim()
      const signedIn = sameIdentity()
      const run = await client.runLaunch({
        workspace_id: workspace.id,
        harness,
        ...(task ? { task } : {}),
        mode,
        ...(chosenModel ? { model: chosenModel } : {}),
        ...(effort ? { effort } : {}),
      })
      if (signedIn()) rememberChoice(harness, mode, chosenModel)
      upsertRun(run)
      setOnboarded(true)
      navigate('run', { runId: run.id })
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Step
      label="First session"
      title="Start your first session"
      lead={<>{sessionLead}, starting from <Code>{source.branch ?? workspace.base_branch}</Code> in {workspace.name}.</>}
      actions={
        <>
          {skip}
          {busy && (
            <span role="status" className="flex items-center gap-1.5 text-ui-sm text-muted">
              <Spinner label="Starting" />
              Starting the sandbox…
            </span>
          )}
          {back}
          {noAgents ? (
            <Button onClick={onBackToAgent}>Set up an agent</Button>
          ) : (
            <Button busy={busy} aria-disabled={!ready || undefined} hint={busy ? undefined : why} onClick={() => void launch()}>
              <Rocket aria-hidden />
              Launch
            </Button>
          )}
        </>
      }
    >
      {!launchable && (
        <Callout tone="neutral">Your membership or this gateway cannot launch sessions. Ask an administrator for launch access; you can still prepare your account.</Callout>
      )}
      {source.error && (
        <Callout
          tone="failed"
          role="alert"
          title="The base branch is not ready"
          actions={<><Button size="sm" variant="secondary" onClick={source.retry}>Check again</Button><Button size="sm" variant="secondary" onClick={onBackToRepository}>Review repository</Button></>}
        >
          <span className="whitespace-pre-wrap">{source.error}</span>
        </Callout>
      )}
      {!source.checked && (
        <p role="status" className="flex items-center gap-1.5 text-ui-sm text-muted">
          <Spinner />
          Checking the workspace base branch…
        </p>
      )}
      {agentError && (
        <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={choice.reload}>Retry</Button>}>
          {agentError}
        </Callout>
      )}
      {noAgents ? (
        <Callout tone="neutral" title="No agent is installed yet">
          A session starts an agent. Set one up, then come back here.
        </Callout>
      ) : (
        <div className="flex min-w-0 flex-col gap-4">
          <RunFields choice={choice} task={draft.task} onTask={(task) => setDraft({ ...useStore.getState().onboardingFirstRun, task })} onSetUp={onBackToAgent} disabled={busy} />
        </div>
      )}
      {error && <Callout tone="failed" role="alert" title="Launch failed" className="whitespace-pre-wrap">{error}</Callout>}
      {!noAgents && (
        <p className="text-ui-sm text-muted">
          The first launch on this server pulls the sandbox image, then starts the agent (about 5 s in Enhanced).
        </p>
      )}
      {caps.hasMethod('connector.list') && (
        <p className="text-ui-sm text-muted">
          Optional:{' '}
          <Button variant="link" size="sm" onClick={() => navigate('settings', { section: CONNECTORS_SECTION_ID })}>Open MCP connector settings</Button>
          {' '}to launch sessions and answer agents from a supported client.
        </p>
      )}
    </Step>
  )
}
