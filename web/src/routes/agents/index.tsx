import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { AddAgent } from '@/components/agents/add-agent'
import { firstAutomaticLogin, LoginList, LoginPanel, loginAgent, useAgentLogins, useLoginEdits } from '@/components/agents/agent-logins'
import { defaultMode, enhancedSupported, label } from '@/components/agents/agent-copy'
import { AgentExtras } from '@/components/agents/agent-extras'
import { agentAction, usable } from '@/components/agents/agent-list'
import { useLoginUsage } from '@/components/agents/agent-usage'
import { RemainingMeters } from '@/components/agents/remaining-meters'
import { CodexLogins } from '@/components/agents/codex-logins'
import { codexDevice, savedCodexKind, useNamedCodex } from '@/components/agents/codex-login'
import { useClock } from '@/lib/clock'
import { currentWindows, limitWords } from '@/routes/settings/usage'
import { agentLabels } from './labels'
import { Directory } from './directory'
import { AgentSetup } from '@/components/agents/agent-setup'
import { RemoveAgent } from '@/components/agents/remove-agent'
import { ModeOverview } from '@/components/agents/mode-comparison'
import { RunningSignIn, useSignInResult } from '@/components/agents/sign-in-parts'
import { modes } from '@/components/launch/modes'
import { ArrowLeft, ArrowRightLeft, Bot, ChevronRight, Columns2, Gauge, MessagesSquare, Play, Plus, SlidersHorizontal, SquareTerminal, X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from '@/components/ui/dialog'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { EmptyState } from '@/components/ui/empty-state'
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
import { useCapability, useCommandName, useHeaderPrimary, useLoginsServer } from '@/store/hooks'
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
      <SelectTrigger aria-label={`Default mode for ${label(agent)}`} className="h-11 w-auto max-w-full border-0 px-0 shadow-none read-only:cursor-pointer read-only:bg-transparent read-only:hover:bg-hover-chrome coarse:min-h-11 @min-[27rem]/list:h-8.5 @min-[27rem]/list:px-2 @min-[27rem]/list:read-only:bg-chrome @min-[27rem]/list:read-only:text-text">
        {value === 'acp' ? <MessagesSquare className="size-4 text-muted" /> : <SquareTerminal className="size-4 text-muted" />}
        <SelectValue>{modes.find((mode) => mode.value === value)?.label}</SelectValue>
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

function AgentsSkeleton() {
  return (
    <div role="status" aria-label="Loading agents">
      <h2 className="mb-4 text-title">Loading agents</h2>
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

function AgentsRoute(props: RouteProps & { client?: Api }) {
  const identity = useStore((s) => s.identityKey)
  return <AgentsPage key={identity} client={props.client ?? api} />
}

function AgentsPage({ client }: { client: Api }) {
  const caps = useCapability()
  const { agents, error, reload } = useAgentList(client, true)
  useLaunchDefaultsRead(client)
  const [screen, setScreen] = useState('')
  const [focus, setFocus] = useState<{ name: string; identity: string | null; waitForInstall: boolean } | null>(null)
  const [github, setGithub] = useState<GitHubConnectResult | null>(null)
  const [removing, setRemoving] = useState<AgentInfo | null>(null)
  const addButton = useRef<HTMLButtonElement>(null)
  const [editing, setEditing] = useState<string>()
  const scroll = useRef<HTMLDivElement>(null)
  const manageCodex = useRef<HTMLButtonElement>(null)
  const manage = useRef<HTMLButtonElement>(null)
  const loginsHeading = useRef<HTMLHeadingElement>(null)
  const claude = agents?.find((agent) => agent.name === loginAgent && agent.installed === true)
  const codex = agents?.find((agent) => agent.name === 'codex' && agent.source === 'shipped' && agent.installed)
  const namedCodex = useNamedCodex() && !!codex
  const privateLogins = useAgentLogins(client, namedCodex, 'codex')
  const named = privateLogins.logins?.filter((item) => item.id.startsWith('lgn-')) ?? []
  const device = codexDevice(caps)
  const pending = device ? privateLogins.signIn : null
  const reloadCodex = privateLogins.reload
  useSignInResult(client, 'codex', pending?.login_id, () => void reloadCodex())
  const loginsServer = useLoginsServer()
  const identity = useStore((s) => s.identityKey)
  const logins = useAgentLogins(client, !!claude && loginsServer)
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
      void reloadCodex()
    }
  }, [dialogOpen, reload, reloadLogins, reloadCodex])
  const canSignIn = useCanSignIn()
  const canAddLogin = canSignIn && loginsServer && logins.logins !== null
  const addedRefusedID = useId()
  const cli = useCommandName()
  const canInstall = caps.hasMethod('agent.install') || canSignIn
  const installed = agents?.filter((agent) => agent.installed === true)
  const primary = !installed?.length && canInstall ? agents?.[0]?.name : undefined
  // The phone tab bar yields to setup and sign-in prompts.
  const prompt = canSignIn && installed?.some((agent) => agent.login_command && (agent.login_found === false || agent.login_problem))
  useHeaderPrimary(!screen && (primary !== undefined || !!prompt || !!pending || (!!signIn && loginsServer && !!claude)))
  const loading = useDelayed(agents === null && error === null)
  const settingUp = agents?.find((agent) => agent.name === screen)
  const close = () => {
    if (settingUp || screen === addScreen) setFocus({ name: screen, identity, waitForInstall: false })
    setScreen('')
  }
  // Done returns before agent.list moves the new installation out of More agents.
  const returnFocusTo = focus && focus.identity === identity && (!focus.waitForInstall || installed?.some((agent) => agent.name === focus.name))
    ? focus.name : undefined
  useEffect(() => {
    if (returnFocusTo === addScreen) addButton.current?.focus()
    if (focus && (returnFocusTo || error || screen || focus.identity !== identity)) setFocus(null)
  }, [focus, returnFocusTo, error, screen, identity])

  const loginList = shown && logins.logins
  const detail = screen ? undefined : editing === 'codex' && named.length ? codex : editing === loginAgent && loginList ? claude : undefined
  const inspecting = detail?.name
  const wasInspecting = useRef<string>(undefined)
  const edits = useLoginEdits(logins.logins, logins.reload)
  useClock()
  const now = Date.now()
  const readUsage = caps.hasMethod('account.usage') && !dialogOpen && (!claude || !loginsServer || !!logins.logins || !!logins.error)
  const readDefault = (claude?.source === 'shipped' && claude.login_found && !claude.login_problem)
    || (codex?.login_found && !codex.login_problem && savedCodexKind(codex) !== 'API key')
  const usage = useLoginUsage(client, readUsage && loginList ? loginList : undefined, readUsage && !!readDefault)
  const first = loginList && firstAutomaticLogin(loginList, claude?.login_blocks_launch, logins.addedRefused)
  const defaultLimit = readDefault && claude?.login_found && !claude.login_problem && limitWords(usage.default?.provider, now)
  const limits = loginList ? loginList.flatMap((login) => {
    const limit = limitWords(usage[login.id]?.provider, now)
    return limit ? [`${login.name} · ${limit}`] : []
  }) : defaultLimit ? [defaultLimit] : []
  const codexProvider = codex?.login_found && !codex.login_problem && savedCodexKind(codex) !== 'API key' ? usage.codex?.provider : undefined
  const codexLimit = codexProvider?.status === 'ok' && currentWindows(codexProvider, now).find((window) => window.used_percent >= 95)
  const automaticOff = loginList && !loginList.some((login) => login.automatic)
  const agentLogins = (agent: AgentInfo) => agent === claude ? logins.logins ?? undefined : agent === codex ? privateLogins.logins ?? undefined : undefined
  const refusal = (agent: AgentInfo) => agent === codex ? privateLogins.addedRefused : logins.addedRefused
  const needsSignIn = (agent: AgentInfo) => !usable(agent, agentLogins(agent), refusal(agent))
  const issues = installed?.filter((agent) => needsSignIn(agent) || agent.login_problem || (agent === codex && (codexLimit || privateLogins.error || named.some((item) => item.problem)))
    || (agent === claude && (limits.length || logins.error || logins.addedRefused || automaticOff || loginList && loginList.some((login) => login.problem)))) ?? []
  const need = issues.every((agent) => needsSignIn(agent) && !agent.sign_in_refused) ? 'sign-in' : 'attention'
  const readyCount = (installed?.length ?? 0) - issues.length
  const readyText = readyCount && caps.hasMethod('run.launch') ? `${readyCount} ready to run` : ''
  const headline = signIn || pending ? 'Sign-in in progress' : issues.length
    ? [readyText, `${issues.length} ${issues.length === 1 ? 'needs' : 'need'} ${need}`].filter(Boolean).join(' · ')
    : readyText || 'Installed'
  const warning = (agent: AgentInfo) => {
    if (agent === claude && signIn || agent === codex && pending) return 'Sign-in in progress'
    if (issues.includes(agent)) return 'Needs attention'
  }
  useEffect(() => {
    if (inspecting) {
      if (scroll.current) scroll.current.scrollTop = 0
      loginsHeading.current?.focus({ preventScroll: true })
    } else if (wasInspecting.current) {
      setEditing(undefined)
      if (!screen) {
        const target = (wasInspecting.current === 'codex' ? manageCodex : manage).current ?? document.querySelector<HTMLElement>(`[data-agent-action="${wasInspecting.current}"]`)
        target?.focus()
      }
    }
    wasInspecting.current = inspecting
  }, [inspecting, screen])
  const codexRefusedID = useId()
  const addLogin = (agent: string, refused: string | null, id: string) => (
    <Button variant="link" className="min-h-11 @min-[27rem]/list:min-h-8.5 @min-[27rem]/list:coarse:min-h-11"
      aria-label={agent === 'codex' ? 'Add private login for Codex' : undefined}
      disabled={!!refused} aria-describedby={refused ? id : undefined}
      onClick={() => openSignIn({ agent, mode: 'add' })}>
      <Plus />{agent === 'codex' ? 'Add private login' : agentLabels.addLogin}
    </Button>
  )
  const addClaude = canAddLogin && addLogin(loginAgent, logins.addedRefused, addedRefusedID)
  const addCodex = privateLogins.logins && (device && codex?.login_command || codex?.api_key_login && caps.hasMethod('agent.login.api_key'))
    && addLogin('codex', privateLogins.addedRefused, codexRefusedID)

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

  const settingsPanel = (
    <Collapsible defaultOpen={!!github} className="@container/extras border-t border-seam pt-3">
      <CollapsibleTrigger aria-label="Agent settings" className="gap-3 py-3 [&>svg:first-child]:order-last [&>svg:first-child]:size-4">
        <span className="grid size-8 place-items-center text-muted"><SlidersHorizontal className="size-4" /></span>
        <span className="flex min-w-0 flex-1 flex-col gap-1">
          <span className="font-medium">Agent settings</span>
          <span className="text-ui-sm text-muted">
            {[caps.hasMethod('member.git') && 'Git identity', 'GitHub', caps.hasMethod('config.roots') && caps.hasMethod('config.import') && 'Agent config files'].filter(Boolean).join(', ')}
          </span>
        </span>
      </CollapsibleTrigger>
      <CollapsibleContent>
        <AgentExtras client={client} caps={caps} identity github={github} onConnectGitHub={() => setScreen(githubScreen)} />
      </CollapsibleContent>
    </Collapsible>
  )
  const notices = (agent: string, state: typeof logins, id: string) => {
    const running = agent === 'codex' ? pending : signIn
    return (
      <>
        {running && (
          <RunningSignIn signIn={running} client={client} agent={agent}
            onReturn={() => openSignIn({ agent, mode: 'add', login: running.login_id, name: running.name, replaces: running.replaces ?? null, console: !!running.console })}
            onCancelled={() => void state.reload()} />
        )}
        {state.error && (
          <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={state.reload}>Retry</Button>}>
            Logins not read: <span className="font-code">{state.error}</span>
          </Callout>
        )}
        {state.addedRefused && (
          <span id={id} className="text-ui-sm wrap-anywhere text-muted">{agent === 'codex' ? 'Private' : 'Added'} logins cannot run on this server: <span className="font-code">{state.addedRefused}</span></span>
        )}
      </>
    )
  }
  const claudeNotices = notices(loginAgent, logins, addedRefusedID)
  const codexNotices = notices('codex', privateLogins, codexRefusedID)
  const panel = detail && {
    headingRef: loginsHeading,
    back: <Button size="icon" label="All agents" variant="ghost" className="-ml-2.5 size-11 coarse:min-h-11 coarse:min-w-11 @min-[900px]/agents:ml-0 @min-[900px]/agents:size-8.5"
      onClick={() => setEditing(undefined)}>
      <ArrowLeft className="@min-[900px]/agents:hidden" /><X className="hidden @min-[900px]/agents:block" />
    </Button>,
    mode: <DefaultMode agent={detail} />,
    launch: caps.hasMethod('run.launch') && !needsSignIn(detail) && (
      <Button variant="ghost" className={cn('h-11 min-w-21 font-semibold', agentAction)} aria-label={detail === codex ? undefined : `Run ${label(detail)}`} onClick={() => run(detail)}>
        <Play />{detail === codex ? 'New session' : 'Run'}
      </Button>
    ),
  }
  const inspector = detail && panel && (detail === codex ? (
    <LoginPanel {...panel} title="Private Codex logins" addLogin={addCodex}>
      {codexNotices}
      <CodexLogins agent={codex} client={client} logins={named} onChanged={reloadCodex}
        refusedBy={privateLogins.addedRefused ? codexRefusedID : undefined} signingIn={dialogOpen} />
    </LoginPanel>
  ) : loginList && (
    <LoginList
      {...panel}
      edits={edits}
      firstAutomatic={first ? first.id : undefined}
      usage={usage}
      logins={loginList}
      readError={claudeNotices}
      addLogin={addClaude}
      defaultProblem={detail.login_problem}
      sharedWith={sharedWith.members}
      sharedError={sharedWith.error}
      client={client}
      onChanged={logins.reload}
      onSignIn={canSignIn ? (login) => {
        const target = login.id !== 'default'
          ? { agent: loginAgent, mode: 'again', login: login.id, name: login.name } as const
          : detail.login_problem ? { agent: loginAgent, mode: 'again' } as const
            : login.kind === undefined ? { agent: loginAgent, mode: 'first' } as const
              : detail.console_login_command ? switchDefault : null
        return target ? () => openSignIn(target) : undefined
      } : undefined}
      addedRefusedBy={logins.addedRefused ? addedRefusedID : undefined}
    />
  ))
  const summary = (agent: AgentInfo, defaultAction?: ReactNode) => {
    if (agent !== claude && agent !== codex) return null
    const kind = savedCodexKind(agent)
    const count = loginList && (loginList.length === 1 ? '1 login' : `${loginList.length} logins`)
    const provider = agent === codex ? codexProvider : usage[first ? first.id : 'default']?.provider
    const windows = currentWindows(provider, now).filter((window) => agent === codex || window.id === 'five_hour' || window.id === 'seven_day')
    const showUsage = provider?.status === 'ok' && windows.length > 0 && kind !== 'API key'
      && (agent === claude && loginList ? !!first : agent.login_found && !agent.login_problem)
    return (
      <>
        {agent === claude && loginList && (
          <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-2 text-ui-sm @min-[27rem]/list:text-ui">
            {automaticOff && <span className="text-state-needs-you">Automatic off</span>}
            {first && <span className="wrap-anywhere"><span className="text-muted">Automatic · </span>Tries {first.name} first</span>}
            <Button ref={manage} variant="link" aria-label={`Manage logins, ${count}`} className="min-h-11 @min-[27rem]/list:min-h-8.5 @min-[27rem]/list:coarse:min-h-11"
              onClick={() => {
                if (detail === claude) loginsHeading.current?.focus()
                else setEditing(loginAgent)
              }}>
              {count}<ChevronRight />
            </Button>
          </div>
        )}
        {agent === codex && (namedCodex ? (
          <div role="group" aria-label="Default Codex login" className="flex flex-wrap items-center justify-between gap-x-3">
            <span className="text-ui font-medium">Default login{kind ? ` · ${kind}` : agent.login_found === false ? ' · Signed out' : ''}</span>
            {defaultAction}
          </div>
        ) : (
          <div className="flex flex-col gap-0.5 empty:hidden">
            {kind && <span className="text-ui font-medium">Default login · {kind}</span>}
            {canSignIn && agent.login_command && <span className="text-ui-sm text-muted">{agentLabels.codexLogin}</span>}
          </div>
        ))}
        {showUsage && <RemainingMeters label={label(agent)} windows={windows} now={now} />}
        {(agent === claude ? limits : codexLimit ? [`At its limit (${codexLimit.label})`] : []).map((limit) => (
          <span key={limit} className="flex items-center gap-2 text-ui-sm wrap-anywhere text-state-needs-you"><Gauge className="size-4 shrink-0" />{limit}</span>
        ))}
        {agent === codex && (named.length > 0 || addCodex) && (
          <div role="group" aria-label="Private Codex logins" className="flex flex-wrap items-center justify-between gap-x-3">
            {named.length > 0 && (
              <Button ref={manageCodex} variant="link" className="min-h-11 @min-[27rem]/list:min-h-8.5 @min-[27rem]/list:coarse:min-h-11"
                aria-label={`Manage private Codex logins, ${named.length}`}
                onClick={() => detail === codex ? loginsHeading.current?.focus() : setEditing('codex')}>
                {named.length} private {named.length === 1 ? 'login' : 'logins'}<ChevronRight />
              </Button>
            )}
            {addCodex}
          </div>
        )}
      </>
    )
  }
  return (
    <div className="flex h-full min-h-0 min-w-0 flex-col">
      <ViewHeader
        title="Agents"
        actions={screen
          ? <Button size="sm" variant="ghost" onClick={close}><ArrowLeft />All agents</Button>
          : <>
              <Dialog>
                <DialogTrigger asChild>
                  <Button size="sm" variant="secondary"><Columns2 />Compare modes</Button>
                </DialogTrigger>
                <DialogContent className="sm:max-w-3xl">
                  <DialogHeader>
                    <DialogTitle>Standard or Enhanced</DialogTitle>
                    <DialogDescription>Two ways a session can show the same agent. You pick one per session; the default is set per agent.</DialogDescription>
                  </DialogHeader>
                  <ModeOverview />
                </DialogContent>
              </Dialog>
              {caps.hasMethod('agent.register') && (
                <Button ref={addButton} size="sm" variant="secondary" onClick={() => setScreen(addScreen)}><Plus />Add agent…</Button>
              )}
            </>}
      />
      <div ref={scroll} className="@container/agents min-h-0 flex-1 overflow-y-auto">
        <PageBody width="lg" className={cn('gap-6', !screen && agents?.length && 'min-h-full max-w-none p-0 sm:px-0 [&>div]:grow', inspecting && '@min-[900px]/agents:h-full')}>
          {screen === githubScreen ? (
            <GitHubConnect client={client} caps={caps} onConnected={setGithub} onClose={close} />
          ) : screen === addScreen ? (
            <AddAgent client={client} onAdded={(agent) => { reload(); setScreen(agent.name) }} onCancel={close} />
          ) : screen ? (
            settingUp
              ? <AgentSetup key={settingUp.name} agent={settingUp} client={client} onDone={(agent) => {
                  setFocus({ name: agent.name, identity, waitForInstall: true })
                  reload()
                  setScreen('')
                }} />
              : <AgentsSkeleton />
          ) : (
            <>
              {loading && <AgentsSkeleton />}
              {error && (
                <Callout tone="failed" role="alert" title="Agents could not be loaded" actions={<Button size="sm" variant="secondary" onClick={reload}>Retry</Button>}>
                  {error}
                </Callout>
              )}
              {agents?.length === 0 && (
                <EmptyState icon={<Bot />} title="This server lists no agents">
                  {caps.hasMethod('agent.register') && 'Use Add agent… to register a custom CLI.'}
                </EmptyState>
              )}
              {(agents?.length === 0 || (!agents && error)) && settingsPanel}
              {agents && agents.length > 0 && (
                <Directory
                  attention={!!signIn || !!pending || !!issues.length}
                  headline={headline}
                  settingsPanel={settingsPanel}
                  summary={(agent) => agent === codex && namedCodex ? null : summary(agent)}
                  warning={warning}
                  selected={inspecting}
                  detail={inspector}
                  mode={(agent) => <DefaultMode agent={agent} />}
                  agents={focus?.waitForInstall && !returnFocusTo ? agents.filter((agent) => agent.name !== focus.name) : agents}
                  canInstall={canInstall}
                  installCli={canInstall ? undefined : cli}
                  onSetUp={(agent) => setScreen(agent.name)}
                  onRun={caps.hasMethod('run.launch') ? run : undefined}
                  onRemove={caps.hasMethod('agent.remove') ? setRemoving : undefined}
                  onSignIn={canSignIn ? (agent) => openSignIn({ agent: agent.name, mode: agent.login_problem ? 'again' : 'first' }) : undefined}
                  settings={(agent, runnable, recovery) => {
                    const canSwitch = runnable && agent.login_found && !agent.login_problem
                    const switchClaude = canSignIn && !shown && agent.name === loginAgent && agent.console_login_command
                    const switchCodex = agent.name === 'codex' && agent.source === 'shipped' && agent.api_key_login
                      && caps.hasMethod('agent.login.check') && (canSignIn || caps.hasMethod('agent.login.api_key'))
                    const swap = canSwitch && (switchClaude || switchCodex) && (
                      <Button variant="link" className="min-h-11 @min-[27rem]/list:min-h-8.5 @min-[27rem]/list:coarse:min-h-11" aria-label={`Switch the account of ${label(agent)}`} onClick={() => openSignIn(switchClaude ? switchDefault : { agent: 'codex', mode: 'again', switching: true })}>
                        <ArrowRightLeft />Switch account
                      </Button>
                    )
                    const unavailable = !enhancedSupported(agent) && <span className="text-ui-sm text-muted">No Enhanced mode</span>
                    if (agent === codex && namedCodex) {
                      const signIn = runnable && canSignIn && agent.login_command && agent.login_found === false && !agent.login_problem && (
                        <Button variant="link" className="min-h-11" onClick={() => openSignIn({ agent: 'codex', mode: 'first' })}>Sign in to default</Button>
                      )
                      return (
                        <>
                          {unavailable}
                          <div className="flex w-full min-w-0 flex-col gap-2">
                            {summary(agent, swap || recovery || signIn)}
                          </div>
                        </>
                      )
                    }
                    return <>{recovery}{unavailable}{swap}{agent.name === loginAgent && addClaude}</>
                  }}
                  primary={primary}
                  logins={agentLogins}
                  addedRefused={refusal}
                  below={(agent) => agent !== detail && (agent === claude ? claudeNotices : agent === codex && codexNotices)}
                  returnFocusTo={returnFocusTo}
                />
              )}
            </>
          )}
        </PageBody>
      </div>
      {removing && <RemoveAgent agent={removing} client={client} onRemoved={reload} focusAfterRemoval={() => focusAfterRemoval(removing)} onClose={() => setRemoving(null)} />}
    </div>
  )
}

registerRoute('agents', AgentsRoute)
