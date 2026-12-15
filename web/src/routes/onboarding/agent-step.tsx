import { type ReactNode, useEffect, useRef, useState } from 'react'
import { AddAgent } from '@/components/agents/add-agent'
import { loginAgent } from '@/components/agents/agent-logins'
import { defaultMode } from '@/components/agents/agent-copy'
import { AgentExtras } from '@/components/agents/agent-extras'
import { AgentList } from '@/components/agents/agent-list'
import { AgentSetup } from '@/components/agents/agent-setup'
import { GitHubConnection } from '@/components/github-connection'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Skeleton } from '@/components/ui/skeleton'
import type { Api } from '@/lib/api'
import { useDelayed } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import type { GitHubConnectResult } from '@/lib/types'
import { useAgentList } from '@/routes/agents/use-agents'
import { actionRow, Step } from '@/routes/onboarding/layout'
import { GitHubConnect, githubSubStep } from '@/routes/onboarding/github-connect'
import { useStore } from '@/store'
import { rememberChoice } from '@/store/launch-defaults'
import type { Capability } from '@/lib/capability'
import { useCommandName, useIsAdmin } from '@/store/hooks'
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
  const isAdmin = useIsAdmin()
  const { agents, error, reload } = useAgentList(client, true)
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

  if (setup) {
    return (
      <section aria-label="Agent" className="flex min-w-0 flex-col gap-5">
        {setup === githubSubStep ? (
          isAdmin ? <GitHubConnection client={client} /> : <GitHubConnect client={client} caps={caps} onConnected={setGithub} onClose={() => onSetup('')} />
        ) : setup === addAgentSubStep ? (
          <AddAgent client={client} onAdded={(agent) => { reload(); openSetup(agent.name) }} onCancel={() => onSetup('')} />
        ) : settingUp ? (
          <AgentSetup key={settingUp.name} agent={settingUp} client={client} onDone={() => { reload(); onSetup('') }} />
        ) : (
          <div className="h-20"><Skeleton className="size-full" /></div>
        )}
        <div className={cn(actionRow, 'max-sm:static')}>{back}</div>
      </section>
    )
  }

  const installed = agents?.some((agent) => agent.installed === true) ?? false
  return (
    <Step
      label="Agent"
      title="Set up an agent"
      lead="An agent is the coding CLI a session starts, such as Claude Code or Codex. Set one up once and every workspace can use it."
      actions={
        <>
          {installed ? <Button onClick={() => onNext(false)}>Continue</Button> : <Button variant="secondary" onClick={() => onNext(true)}>Skip for now</Button>}
          {back}
        </>
      }
    >
      {loading && <div className="h-28"><Skeleton className="size-full" /></div>}
      {error && (
        <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={reload}>Retry agents</Button>}>
          {error}
        </Callout>
      )}
      {agents && (
        <div className="flex min-w-0 flex-col items-start gap-2">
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
            <Button size="sm" variant="ghost" onClick={() => onSetup(addAgentSubStep)}>
              Add agent…
            </Button>
          )}
          {!canInstall && (
            <p className="text-ui-sm text-muted">
              This gateway cannot install agents; run <code className="font-code">{cli} agent add</code> from a terminal instead.
            </p>
          )}
        </div>
      )}
      <AgentExtras client={client} caps={caps} github={github} onConnectGitHub={() => onSetup(githubSubStep)} />
    </Step>
  )
}
