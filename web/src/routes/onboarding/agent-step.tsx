import { type ReactNode, useEffect, useRef, useState } from 'react'
import { AgentPrompt } from '@/components/agent-prompt'
import { AddAgent } from '@/components/agents/add-agent'
import { loginAgent } from '@/components/agents/agent-logins'
import { defaultMode } from '@/components/agents/agent-copy'
import { AgentExtras, canImportAgentConfig } from '@/components/agents/agent-extras'
import { AgentList } from '@/components/agents/agent-list'
import { AgentSetup } from '@/components/agents/agent-setup'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { ChevronRight, Plus } from '@/components/icons'
import { Skeleton } from '@/components/ui/skeleton'
import { agentGuidesEnabled, settingsPrompt } from '@/lib/agent-guides'
import type { Api } from '@/lib/api'
import { useDelayed } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import type { GitHubConnectResult } from '@/lib/types'
import { useAgentList } from '@/routes/agents/use-agents'
import { actionRow, Step, SubStepCrumb } from '@/routes/onboarding/layout'
import { GitHubConnect, githubSubStep } from '@/routes/onboarding/github-connect'
import { useStore } from '@/store'
import { rememberChoice } from '@/store/launch-defaults'
import type { Capability } from '@/lib/capability'
import { useCommandName } from '@/store/hooks'
import { openSignIn, useCanSignIn, useSignInDialog } from '@/store/sign-in-dialog'

const addAgentSubStep = '@custom'

export function AgentStep({
  client,
  caps,
  back,
  setup,
  onSetup,
  onNext,
}: {
  client: Api
  caps: Capability
  back?: ReactNode
  /** An agent name, `addAgentSubStep`, `githubSubStep`, or empty. The wizard
   * owns it so Back closes the sub-screen before it leaves the step. */
  setup: string
  onSetup: (subStep: string) => void
  onNext: (skipped: boolean) => void
}) {
  const { agents, error, reload } = useAgentList(client, true)
  const guided = agentGuidesEnabled()
  const navigate = useStore((s) => s.navigate)
  const [github, setGithub] = useState<GitHubConnectResult | null>(null)
  const loading = useDelayed(agents === null && error === null)
  const canInstall = caps.hasMethod('agent.install') || caps.hasWS('terminal')
  const cli = useCommandName()
  const settingUp = agents?.find((agent) => agent.name === setup)
  const [returnFocusTo, setReturnFocusTo] = useState('')
  const openSetup = (name: string) => {
    setReturnFocusTo(name)
    onSetup(name)
  }
  const canSignIn = useCanSignIn()
  const dialogOpen = useSignInDialog((s) => s.target !== null)
  const signingIn = useRef(false)
  useEffect(() => {
    if (dialogOpen) signingIn.current = true
    else if (signingIn.current) {
      signingIn.current = false
      reload()
    }
  }, [dialogOpen, reload])

  // Back leaves setup without Done, and what was installed there shows on the row.
  const wasSettingUp = useRef(false)
  useEffect(() => {
    if (wasSettingUp.current && !setup) reload()
    wasSettingUp.current = setup !== ''
  }, [setup, reload])

  if (setup) {
    const name = setup === githubSubStep ? 'Connect GitHub' : setup === addAgentSubStep ? 'Add agent' : settingUp?.display_name || settingUp?.name
    return (
      <section aria-label="Agent" className="flex min-w-0 flex-col gap-6">
        <SubStepCrumb step="Agent" name={name} onBack={() => onSetup('')} />
        {setup === githubSubStep ? (
          <GitHubConnect client={client} caps={caps} onConnected={setGithub} onClose={() => onSetup('')} />
        ) : setup === addAgentSubStep ? (
          <AddAgent client={client} onAdded={(agent) => { reload(); openSetup(agent.name) }} onCancel={() => onSetup('')} />
        ) : settingUp ? (
          <AgentSetup showStepJump key={settingUp.name} agent={settingUp} client={client} onDone={() => onSetup('')} />
        ) : (
          <div className="h-20"><Skeleton className="size-full" /></div>
        )}
        <div className={cn(actionRow, 'justify-start max-sm:static')}>{back}</div>
      </section>
    )
  }

  const installed = agents?.some((agent) => agent.installed === true) ?? false
  return (
    <Step
      label="Agent"
      title="Set up an agent"
      lead="An agent is the coding CLI a session runs. Set one up once for every workspace."
      actions={
        <>
          {back}
          {/* One button that turns into Continue once an agent is ready, so a click landing as the list loads still moves on. */}
          {installed ? <Button onClick={() => onNext(false)}>Continue<ChevronRight aria-hidden /></Button> : <Button variant="secondary" onClick={() => onNext(true)}>Skip for now</Button>}
        </>
      }
    >
      {loading && (
        <div aria-hidden className="flex flex-col gap-2">
          {[0, 1].map((n) => <Skeleton key={n} className="h-14 rounded-card" />)}
        </div>
      )}
      {error && (
        <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={reload}>Retry agents</Button>}>
          {error}
        </Callout>
      )}
      {agents && (
        <div className="flex min-w-0 flex-col items-start gap-3">
          {agents.length > 0 && (
            <div className="self-stretch">
              <AgentList
                agents={agents}
                canInstall={canInstall}
                onSetUp={(agent) => openSetup(agent.name)}
                onSignIn={canSignIn ? (agent) => openSignIn({ agent: agent.name, mode: agent.login_problem ? 'again' : 'first' }) : undefined}
                signInOnly={loginAgent}
                returnFocusTo={returnFocusTo}
                primary={installed ? undefined : (agents.find((agent) => agent.name === 'claude') ?? agents.find((agent) => agent.name === 'codex') ?? agents[0]).name}
                onRun={(agent) => {
                  rememberChoice(agent.name, defaultMode(agent, useStore.getState().launchDefaults[agent.name]?.mode))
                  onNext(false)
                }}
              />
            </div>
          )}
          {caps.hasMethod('agent.register') && (
            <Button size="sm" variant="secondary" onClick={() => onSetup(addAgentSubStep)}>
              <Plus aria-hidden />
              Add agent…
            </Button>
          )}
          {!canInstall && (
            <Callout tone="neutral" title="This gateway cannot install agents.">
              Run <Code>{cli} agent add</Code> from a terminal instead.
            </Callout>
          )}
        </div>
      )}
      {guided && canImportAgentConfig(caps) && (
        <div className="flex min-w-0 flex-col gap-2">
          <AgentPrompt
            title="Agent config files"
            description="Optional. Paste this into the coding agent on your computer to copy approved settings to Cloudfield."
            prompt={settingsPrompt}
            copyLabel="Copy settings prompt"
          />
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="secondary" aria-describedby="remote-files-help" onClick={() => navigate('files', { home: 'open' })}>
              Open remote files
            </Button>
            <p id="remote-files-help" className="text-ui-sm text-muted">Review the files your agent copied to your Cloudfield home.</p>
          </div>
        </div>
      )}
      <AgentExtras client={client} caps={caps} config={!guided} github={github} onConnectGitHub={() => onSetup(githubSubStep)} />
    </Step>
  )
}
