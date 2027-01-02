import { useEffect, useRef, useState } from 'react'
import { guidedSignIn, label, loginFor, ready } from '@/components/agents/agent-copy'
import { AgentList } from '@/components/agents/agent-list'
import { AgentSetup } from '@/components/agents/agent-setup'
import { ChevronLeft } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import type { Api } from '@/lib/api'
import type { AgentInfo } from '@/lib/types'
import { useAgentList } from '@/routes/agents/use-agents'
import { SettingRow, SettingsSection } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { useCapability, useCommandName } from '@/store/hooks'
import { openSignIn, useCanSignIn, useSignInDialog } from '@/store/sign-in-dialog'

export function AgentsSection({ client }: { client: Api }) {
  const identity = useStore((s) => s.identityKey)
  return <AgentSettings key={identity} client={client} />
}

function AgentSettings({ client }: { client: Api }) {
  const navigate = useStore((s) => s.navigate)
  const caps = useCapability()
  const cli = useCommandName()
  const terminal = useCanSignIn()
  const { agents, error, reload } = useAgentList(client, true)
  const [setup, setSetup] = useState<AgentInfo>()
  const dialogOpen = useSignInDialog((s) => s.target !== null)
  const signingIn = useRef<string | null>(null)
  // The refreshed row may have a different action or no button left.
  const list = useStore((s) => s.agentList)
  const [refresh, setRefresh] = useState({ before: list, focus: '' })
  const refreshing = refresh.before === list

  useEffect(() => {
    if (!dialogOpen && signingIn.current) {
      setRefresh({ before: list, focus: signingIn.current })
      signingIn.current = null
      reload()
    }
  }, [dialogOpen, list, reload])

  if (setup) {
    const close = () => {
      setRefresh({ before: list, focus: setup.name })
      setSetup(undefined)
      reload()
    }
    return (
      <div id="agents-list" className="flex min-w-0 flex-col gap-4">
        <Button autoFocus size="sm" variant="ghost" className="-ml-2 self-start" onClick={close}><ChevronLeft />All agents</Button>
        <AgentSetup showStepJump agent={setup} client={client} onDone={close} />
      </div>
    )
  }

  const action = (agent: AgentInfo) => {
    if (agent.installed === undefined || ready(agent)) return null
    const name = label(agent)
    const shipped = agent.source === 'shipped'
    const canSaveKey = shipped && agent.name === 'codex' && agent.api_key_login && caps.hasMethod('agent.login.api_key')
    if (agent.installed && ((terminal && agent.login_command) || canSaveKey)) {
      const words = agent.login_problem ? 'Sign in again' : 'Sign in'
      return (
        <Button size="sm" variant="secondary" className="ml-auto" aria-label={`${words} to ${name}`} onClick={() => {
          if (!guidedSignIn(agent)) return setSetup(agent)
          signingIn.current = agent.name
          openSignIn({ agent: agent.name, mode: agent.login_problem ? 'again' : 'first' })
        }}>{words}</Button>
      )
    }
    const canInstall = terminal || (shipped && agent.install_script && caps.hasMethod('agent.install'))
    if (agent.installed ? loginFor(agent) : canInstall) {
      return (
        <Button size="sm" variant="secondary" className="ml-auto"
          aria-label={agent.installed ? `Sign-in options for ${name}` : `Set up ${name}`} onClick={() => setSetup(agent)}>
          {agent.installed ? 'Sign-in options' : 'Set up'}
        </Button>
      )
    }
    const instructions = shipped && (!agent.installed || agent.login_command)
      ? <>On your computer, run <Code className="select-all">{cli} agent {agent.installed ? 'login' : 'add'} {agent.name}</Code></>
      : <>Run <Code>{cli} terminal</Code> on your computer and {agent.installed
          ? 'use the agent’s sign-in command'
          : <>install <Code>{agent.executable ?? agent.name}</Code> in <Code>~/.local/bin</Code></>}.</>
    return <span className="min-w-0 text-ui-sm wrap-anywhere text-muted">{instructions}</span>
  }

  return (
    <>
      <SettingsSection title="Default logins" id="agents-list">
        <SettingRow
          label="Manage agents and logins"
          help="Add a login, change the default mode or remove an agent."
          control={<Button size="sm" variant="secondary" onClick={() => navigate('agents')}>Open Agents</Button>}
        />
      </SettingsSection>
      {refreshing && !error && !agents && <p role="status" className="text-ui text-muted">Loading agents…</p>}
      {error && <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={reload}>Retry</Button>}>{error}</Callout>}
      {!refreshing && agents?.length === 0 && <p className="text-ui text-muted">This server lists no agents.</p>}
      {/* The list read last time shows at once; its actions wait for the fresh read, since a stale one may offer the wrong sign-in. */}
      {agents && agents.length > 0 && <AgentList agents={agents} compactAction={refreshing ? () => null : action} returnFocusTo={refreshing ? undefined : refresh.focus} />}
    </>
  )
}
