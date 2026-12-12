import { type ComponentProps, useEffect, useId, useRef, useState } from 'react'
import { AddAgent } from '@/components/agents/add-agent'
import { LoginList, loginAgent, useAgentLogins } from '@/components/agents/agent-logins'
import { defaultMode, enhancedSupported, label } from '@/components/agents/agent-copy'
import { AgentExtras } from '@/components/agents/agent-extras'
import { AgentList } from '@/components/agents/agent-list'
import { AgentSetup } from '@/components/agents/agent-setup'
import { RemoveAgent } from '@/components/agents/remove-agent'
import { ModeOverview } from '@/components/agents/mode-comparison'
import { RunningSignIn, useSignInResult } from '@/components/agents/sign-in-parts'
import { modes } from '@/components/launch/modes'
import { ArrowLeft, Plus } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CountBadge } from '@/components/ui/count-badge'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { PageBody } from '@/components/ui/page-body'
import { Skeleton } from '@/components/ui/skeleton'
import { ViewHeader } from '@/components/view-header'
import { api, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import type { AgentInfo, GitHubConnectResult, LaunchMode, Member } from '@/lib/types'
import { useAgentList } from '@/routes/agents/use-agents'
import { GitHubConnect } from '@/routes/onboarding/github-connect'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { useStore } from '@/store'
import { rememberChoice, rememberedChoice, useLaunchDefaults, useLaunchDefaultsRead } from '@/store/launch-defaults'
import { useCapability, useHeaderPrimary, useLoginsServer } from '@/store/hooks'
import { openSignIn, useCanSignIn, useSignInDialog } from '@/store/sign-in-dialog'

const addScreen = '@add'
const githubScreen = '@github'

/** A sign-in again of Claude Code's default login while it is signed in, which the dialog checks with agent.login.check first. */
const switchDefault = { agent: loginAgent, mode: 'again', switching: true } as const

function DefaultMode({ agent }: { agent: AgentInfo }) {
  const saved = useLaunchDefaults((s) => s.result)
  const local = useStore((s) => s.launchDefaults[agent.name]?.mode)
  const remembered = saved ? saved.defaults.agents?.[agent.name]?.mode || undefined : local
  const value = defaultMode(agent, remembered)
  return (
    <Select value={value} onValueChange={(mode) => rememberChoice(agent.name, mode as LaunchMode, undefined, false)}>
      <SelectTrigger aria-label={`Default mode for ${label(agent)}`} className="w-auto">
        <SelectValue>Default: {modes.find((mode) => mode.value === value)?.label}</SelectValue>
      </SelectTrigger>
      <SelectContent>
        {modes.map((mode) => (
          <SelectItem key={mode.value} value={mode.value} disabled={mode.value === 'acp' && !enhancedSupported(agent)}>
            {mode.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

function AgentRows({ agents, ...actions }: { agents: AgentInfo[] } & Pick<ComponentProps<typeof AgentList>, 'onSetUp' | 'canInstall' | 'onRun' | 'onRemove' | 'onSignIn' | 'switchAccount' | 'primary' | 'returnFocusTo' | 'below' | 'logins'>) {
  const list = (shown: AgentInfo[], label?: string) => (
    <AgentList
      agents={shown}
      label={label}
      extra={(agent) => agent.installed === true && <DefaultMode agent={agent} />}
      {...actions}
    />
  )
  const installed = agents.filter((agent) => agent.installed === true)
  const more = agents.filter((agent) => agent.installed !== true)
  if (installed.length === 0 || more.length === 0) return list(agents)
  return (
    <>
      {list(installed)}
      <Collapsible>
        <CollapsibleTrigger aria-label={`More agents (${more.length})`}>
          More agents
          <CountBadge>{more.length}</CountBadge>
        </CollapsibleTrigger>
        <CollapsibleContent><div className="pt-2">{list(more, 'More agents')}</div></CollapsibleContent>
      </Collapsible>
    </>
  )
}

function AgentsSkeleton() {
  return (
    <div role="status" aria-label="Loading agents">
      <InsetList>
        {['w-32', 'w-24', 'w-28'].map((width) => (
          <InsetListItem key={width}>
            <Skeleton className="size-8 shrink-0" />
            <span className="flex flex-col gap-1.5">
              <Skeleton className={cn('h-3.5', width)} />
              <Skeleton className="h-3 w-48" />
            </span>
          </InsetListItem>
        ))}
      </InsetList>
    </div>
  )
}

function AgentsRoute({ client = api }: RouteProps & { client?: Api }) {
  const caps = useCapability()
  const { agents, error, reload } = useAgentList(client, true)
  useLaunchDefaultsRead(client)
  const [screen, setScreen] = useState('')
  const [returnFocusTo, setReturnFocusTo] = useState('')
  const [github, setGithub] = useState<GitHubConnectResult | null>(null)
  const [compare, setCompare] = useState(false)
  const [removing, setRemoving] = useState<AgentInfo | null>(null)
  const addButton = useRef<HTMLButtonElement>(null)
  const claudeInstalled = agents?.some((agent) => agent.name === loginAgent && agent.installed === true) ?? false
  const loginsServer = useLoginsServer()
  const identity = useStore((s) => s.identityKey)
  const logins = useAgentLogins(client, claudeInstalled && loginsServer)
  // The server keeps a lone default login's row while a switch is off, and lists it so it can be turned back on.
  const listed = (logins.logins?.length ?? 0) > 1 || (logins.logins?.some((login) => !login.automatic || !login.shared) ?? false)
  // Turning that lone row's switch back on drops it on the server; it stays until the page is left, so the switch is not pulled from under the pointer.
  const [keptLone, setKeptLone] = useState<string | null | undefined>(undefined)
  if (listed && logins.logins?.length === 1 && keptLone !== identity) setKeptLone(identity)
  const shown = listed || keptLone === identity
  const [shared, setShared] = useState<{ identity: string | null; members: Member[] | null; error: string | null }>({ identity: null, members: null, error: null })
  useEffect(() => {
    if (!shown) return
    let live = true
    const at = useStore.getState().identityKey
    client.accountList().then(
      (access) => live && setShared({ identity: at, members: access.shared_with, error: null }),
      (err: unknown) => live && setShared({ identity: at, members: null, error: message(err) }),
    )
    return () => { live = false }
  }, [client, shown, identity])
  const sharedWith = shared.identity === identity ? shared : { members: null, error: null }
  const signIn = logins.signIn
  useSignInResult(client, loginAgent, signIn?.login_id, () => void logins.reload())
  // What a sign-in changed shows once its dialog closes.
  const dialogOpen = useSignInDialog((s) => s.target !== null)
  const reloadLogins = logins.reload
  const opened = useRef(false)
  useEffect(() => {
    if (dialogOpen) opened.current = true
    else if (opened.current) {
      opened.current = false
      reload()
      void reloadLogins()
    }
  }, [dialogOpen, reload, reloadLogins])
  const canSignIn = useCanSignIn()
  const canAddLogin = canSignIn && loginsServer && logins.logins !== null
  const addedRefusedID = useId()
  const firstSignIn = signIn ? undefined : agents?.find((agent) => agent.installed === true && agent.login_command && agent.login_found === false)?.name
  // The phone tab bar's New stays unfilled while this page shows its own filled button.
  useHeaderPrimary(!screen && ((canSignIn && firstSignIn !== undefined) || (!!signIn && loginsServer && claudeInstalled)))
  const loading = useDelayed(agents === null && error === null)
  const settingUp = agents?.find((agent) => agent.name === screen)
  const close = () => setScreen('')
  const openSetup = (name: string) => {
    setReturnFocusTo(name)
    setScreen(name)
  }

  // A shipped agent keeps its row and its Set up button; a member agent's row goes, and Add agent… brings it back.
  const focusAfterRemoval = (agent: AgentInfo) => {
    const target = agent.source === 'member'
      ? addButton.current
      : Array.from(document.querySelectorAll<HTMLElement>('[data-agent-action]')).find((action) => action.dataset.agentAction === agent.name)
    target?.focus()
  }

  const run = (agent: AgentInfo) => {
    const state = useStore.getState()
    rememberChoice(agent.name, defaultMode(agent, rememberedChoice(agent.name, useLaunchDefaults.getState().result).mode))
    state.openPaletteDialog('launch')
  }

  return (
    <div className="flex h-full min-h-0 min-w-0 flex-col">
      <ViewHeader
        title="Agents"
        actions={screen
          ? <Button size="sm" variant="ghost" onClick={close}><ArrowLeft />All agents</Button>
          : caps.hasMethod('agent.register') && <Button ref={addButton} size="sm" variant="secondary" onClick={() => setScreen(addScreen)}>Add agent…</Button>}
      />
      <div className="min-h-0 flex-1 overflow-y-auto">
        <PageBody width="lg" className="gap-6">
          {screen === githubScreen ? (
            <GitHubConnect client={client} caps={caps} onConnected={setGithub} onClose={close} />
          ) : screen === addScreen ? (
            <AddAgent client={client} onAdded={(agent) => { reload(); openSetup(agent.name) }} onCancel={close} />
          ) : screen ? (
            settingUp
              ? <AgentSetup key={settingUp.name} agent={settingUp} client={client} onDone={() => { reload(); close() }} />
              : <AgentsSkeleton />
          ) : (
            <>
              <p className="max-w-2xl text-ui text-muted">
                An agent is the coding CLI a session starts. Each one is installed once in your environment and every workspace uses it.
                {' '}A session shows the agent in Standard or Enhanced mode.{' '}
                <Button variant="link" size="sm" onClick={() => setCompare(true)}>What's the difference?</Button>
              </p>
              {loading && <AgentsSkeleton />}
              {error && (
                <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={reload}>Retry</Button>}>
                  {error}
                </Callout>
              )}
              {agents?.length === 0 && <p className="text-ui text-muted">This server lists no agents.</p>}
              {agents && agents.length > 0 && (
                <AgentRows
                  agents={agents}
                  canInstall={caps.hasMethod('agent.install') || canSignIn}
                  onSetUp={(agent) => openSetup(agent.name)}
                  onRun={caps.hasMethod('run.launch') ? run : undefined}
                  onRemove={caps.hasMethod('agent.remove') ? setRemoving : undefined}
                  onSignIn={canSignIn ? (agent) => openSignIn({ agent: agent.name, mode: agent.login_problem ? 'again' : 'first' }) : undefined}
                  switchAccount={(agent) => {
                    if (!agent.login_found || agent.login_problem) return
                    if (canSignIn && !shown && agent.name === loginAgent && agent.console_login_command) return () => openSignIn(switchDefault)
                    if (agent.name === 'codex' && agent.source === 'shipped' && agent.api_key_login && caps.hasMethod('agent.login.check') && (canSignIn || caps.hasMethod('agent.login.api_key'))) {
                      return () => openSignIn({ agent: 'codex', mode: 'again', switching: true })
                    }
                  }}
                  primary={firstSignIn}
                  logins={(agent) => (agent.name === loginAgent ? logins.logins ?? undefined : undefined)}
                  below={(agent) => agent.name === loginAgent && agent.installed === true && (
                    <>
                      {signIn && loginsServer && (
                        <RunningSignIn
                          className="basis-full sm:ml-11"
                          signIn={signIn}
                          client={client}
                          agent={loginAgent}
                          onReturn={() => openSignIn({ agent: loginAgent, mode: 'add', login: signIn.login_id, name: signIn.name, replaces: signIn.replaces ?? null, console: !!signIn.console })}
                          onCancelled={() => void logins.reload()}
                        />
                      )}
                      {logins.error && (
                        <Callout tone="failed" role="alert" className="basis-full" actions={<Button size="sm" variant="secondary" onClick={logins.reload}>Retry</Button>}>
                          Logins not read: <span className="font-code">{logins.error}</span>
                        </Callout>
                      )}
                      {shown && logins.logins && (
                        <LoginList
                          key={identity}
                          logins={logins.logins}
                          defaultProblem={agent.login_problem}
                          sharedWith={sharedWith.members}
                          sharedError={sharedWith.error}
                          client={client}
                          onChanged={logins.reload}
                          onSignIn={canSignIn ? (login) => {
                            const target = login.id !== 'default'
                              ? { agent: loginAgent, mode: 'again', login: login.id, name: login.name } as const
                              : agent.login_problem ? { agent: loginAgent, mode: 'again' } as const
                                : login.kind === undefined ? { agent: loginAgent, mode: 'first' } as const
                                  : agent.console_login_command ? switchDefault : null
                            return target ? () => openSignIn(target) : undefined
                          } : undefined}
                          addedRefusedBy={logins.addedRefused ? addedRefusedID : undefined}
                        />
                      )}
                      {(canAddLogin || logins.addedRefused) && (
                        <span className="flex flex-col items-start gap-1 sm:pl-11">
                          {canAddLogin && <Button size="sm" variant="secondary" disabled={!!logins.addedRefused} aria-describedby={logins.addedRefused ? addedRefusedID : undefined} onClick={() => openSignIn({ agent: loginAgent, mode: 'add' })}><Plus />Add login</Button>}
                          {logins.addedRefused && (
                            <span id={addedRefusedID} className="text-ui-sm text-muted">Added logins cannot run on this server: <span className="font-code break-words">{logins.addedRefused}</span></span>
                          )}
                        </span>
                      )}
                    </>
                  )}
                  returnFocusTo={returnFocusTo}
                />
              )}
              <AgentExtras client={client} caps={caps} identity github={github} onConnectGitHub={() => setScreen(githubScreen)} />
            </>
          )}
        </PageBody>
      </div>
      {removing && <RemoveAgent agent={removing} client={client} onRemoved={reload} focusAfterRemoval={() => focusAfterRemoval(removing)} onClose={() => setRemoving(null)} />}
      <Dialog open={compare} onOpenChange={setCompare}>
        <DialogContent className="sm:max-w-3xl">
          <DialogHeader>
            <DialogTitle>Standard or Enhanced</DialogTitle>
            <DialogDescription>Two ways a session can show the same agent. You pick one per session; the default is set per agent.</DialogDescription>
          </DialogHeader>
          <ModeOverview />
        </DialogContent>
      </Dialog>
    </div>
  )
}

registerRoute('agents', AgentsRoute)
