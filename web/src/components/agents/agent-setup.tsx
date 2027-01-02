import { type ReactNode, type Ref, useEffect, useRef, useState } from 'react'
import { enhancedSupported, label, loginEndsSignIn, loginFor, provesSignIn, ready, setupMode, signedOutState } from '@/components/agents/agent-copy'
import { useAgentInstall } from '@/components/agents/agent-install'
import { InstallPanel } from '@/components/agents/install-panel'
import { CommandInstall } from '@/components/agents/command-install'
import { TerminalSignIn } from '@/components/agents/terminal-sign-in'
import { ModeComparison, type SetupMode } from '@/components/agents/mode-comparison'
import { loginAgent } from '@/components/agents/agent-logins'
import { codexCheckFailure, serverChanged, useCodexLogin, useNamedCodex } from '@/components/agents/codex-login'
import type { CodexMethod } from '@/components/agents/codex-sign-in'
import { DefaultSignIn } from '@/components/agents/sign-in-default'
import { SignInSheet } from '@/components/agents/sign-in-dialog'
import { LoginAlternative, SignInElsewhere, type SignInKind, SignInKindChoice, signInCommand, signsInElsewhere } from '@/components/agents/sign-in-parts'
import { ArrowDown, KeyRound, MonitorSmartphone, TriangleAlert } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code, CodeBlock } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { StatusMark } from '@/components/ui/status-dot'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import { prefersReducedMotion } from '@/lib/hooks'
import type { AgentInfo, AgentInstallResult } from '@/lib/types'
import { cn, focusRing } from '@/lib/utils'
import { useStore } from '@/store'
import { rememberChoice, rememberedChoice, useLaunchDefaultsRead } from '@/store/launch-defaults'
import { useCapability, useCommandName } from '@/store/hooks'

function SetupStep({ number, title, done = false, headingRef, children }: {
  number: number
  title: string
  done?: boolean
  headingRef?: Ref<HTMLHeadingElement>
  children: ReactNode
}) {
  return (
    <section aria-label={title} className="flex min-w-0 scroll-mt-4 flex-col gap-3">
      <h3
        ref={headingRef}
        tabIndex={headingRef ? -1 : undefined}
        className={cn('flex items-center gap-2 text-ui font-medium text-text', headingRef && ['scroll-mt-4', focusRing])}
      >
        {done
          ? <StatusMark tone="done" />
          : <span aria-hidden className="grid size-3.5 shrink-0 place-items-center text-ui-xs text-icon-faint tabular-nums">{number}</span>}
        {title}
        {done && <span className="sr-only">, done</span>}
      </h3>
      <div className="flex min-w-0 flex-col gap-3 pl-5.5 max-sm:pl-0">{children}</div>
    </section>
  )
}

function Fact({ ok, children }: { ok: boolean; children: ReactNode }) {
  return (
    <li className="flex items-center gap-1.5 text-ui text-text">
      {ok ? <StatusMark tone="done" /> : <TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" />}
      {children}
    </li>
  )
}

function CodexSetup({ agent, client, check }: { agent: AgentInfo; client: Api; check: () => void }) {
  const [method, setMethod] = useState<CodexMethod | null>(null)
  const caps = useCapability()
  const cli = useCommandName()
  const named = useNamedCodex()
  const switching = !!(agent.api_key_login && agent.login_found && !agent.login_problem)
  const canStart = !switching || caps.hasMethod('agent.login.check')
  const device = canStart && caps.hasWS('terminal')
  const key = canStart && agent.api_key_login && caps.hasMethod('agent.login.api_key')
  const close = () => {
    setMethod(null)
    check()
  }
  if (signsInElsewhere(agent)) return <SignInElsewhere agent={agent} />
  return (
    <div className="flex flex-col gap-2">
      <p className="text-ui-sm text-muted">
        Use your ChatGPT plan or pay separately for API usage.
        {agent.login_found && ' Signing in replaces your default Codex login.'}
        {agent.login_found && (!device || !key) && (named ? ' To keep both accounts, choose Add private login on Agents.' : ' To keep both accounts, use a separate home or Cloudfield installation.')}
      </p>
      <div className="flex flex-wrap gap-2 empty:hidden">
        {device && <Button variant="secondary" onClick={() => setMethod('device')}><MonitorSmartphone />ChatGPT device code</Button>}
        {key && <Button variant="secondary" onClick={() => setMethod('key')}><KeyRound />OpenAI API key</Button>}
      </div>
      {!device && (
        <p className="text-ui-sm text-muted">For a ChatGPT device code, run <Code>{cli} agent login codex</Code> on your computer.</p>
      )}
      {!agent.api_key_login ? (
        <p className="text-ui-sm text-muted">For OpenAI API key sign-in, ask an administrator to update Cloudfield.</p>
      ) : !key && (
        <p className="text-ui-sm text-muted">For an OpenAI API key, run <Code>{cli} agent login codex --with-api-key{agent.login_found && ' --replace'}</Code> on your computer.</p>
      )}
      {method && (
        <SignInSheet codex onClose={close}>
          <DefaultSignIn
            client={client}
            setup={method}
            target={{ agent: 'codex', mode: agent.login_problem || switching ? 'again' : 'first', switching }}
            onClose={close}
          />
        </SignInSheet>
      )}
    </div>
  )
}

export function AgentSetup({
  agent: initial,
  client,
  onDone,
  requireEnhanced = false,
  showStepJump = false,
}: {
  agent: AgentInfo
  client: Api
  onDone: (agent: AgentInfo) => void
  /** Pins Enhanced for a caller that cannot work without its adapter, so the mode choice is skipped. */
  requireEnhanced?: boolean
  showStepJump?: boolean
}) {
  const nextStep = useRef<HTMLHeadingElement>(null)
  const root = useRef<HTMLElement>(null)
  const caps = useCapability()
  const cli = useCommandName()
  const [agent, setAgent] = useState(initial)
  // The parent's refreshed row must not move the selection after an install.
  const [opened] = useState(initial)
  const saved = useLaunchDefaultsRead(client)
  const [picked, setPicked] = useState<SetupMode | null>(null)
  const remembered = rememberedChoice(opened.name, saved.result).mode
  const mode = requireEnhanced ? 'acp' : picked ?? setupMode(opened, remembered)
  const [result, setResult] = useState<AgentInstallResult | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [installError, setInstallError] = useState<string | null>(null)
  const [checking, setChecking] = useState(false)
  const [signingIn, setSigningIn] = useState<{ wasReady: boolean } | null>(null)
  // Of an agent with no login file to look for, only the person knows that it is signed in.
  const [saidSignedIn, setSaidSignedIn] = useState(false)
  // Each move to the next step; opened on an installed agent, setup starts at its sign-in.
  const [landed, setLanded] = useState(initial.installed === true && !ready(initial) ? 1 : 0)
  useEffect(() => {
    if (!landed) return
    nextStep.current?.focus({ preventScroll: true })
    nextStep.current?.scrollIntoView({ block: 'center', behavior: landed === 1 || prefersReducedMotion() ? 'auto' : 'smooth' })
  }, [landed])
  const moveOn = () => setLanded((n) => n + 1)
  const name = label(agent)
  const enhanced = mode === 'acp'
  const shipped = agent.source === 'shipped'
  const canInstall = shipped && !!agent.install_script && caps.hasMethod('agent.install')
  const installed = agent.installed === true
  const needs = (read: AgentInfo) => read.installed !== true || (enhanced && read.enhanced_installed !== true)
  const needsInstall = needs(agent)
  const hasTerminal = caps.hasWS('terminal')
  const identity = useStore((s) => s.identityKey)
  const [kind, setKind] = useState<SignInKind>('subscription')
  const login = loginFor(agent)
  const loginCommand = signInCommand(agent, kind) ?? login?.command
  const isCodex = shipped && agent.name === 'codex'
  const { read: readCodex, changed } = useCodexLogin(client, isCodex)
  const typedInstall = enhanced ? agent.enhanced_install_script ?? agent.install_script : agent.install_script

  const peek = async (): Promise<AgentInfo | null> => {
    const at = useStore.getState().identityKey
    const list = isCodex ? await readCodex() : await client.agentList()
    if (!list) return null
    // The sign-in dialog reads the agent from the store list, not from setup.
    if (!isCodex && useStore.getState().identityKey === at) useStore.getState().setAgentList(at, list)
    const listed = list.find((item) => item.name === agent.name)
    if (!listed) throw new Error(`agent.list no longer lists ${agent.name}`)
    return listed
  }
  const reread = async () => {
    const listed = await peek()
    if (listed) setAgent(listed)
    return listed
  }
  const check = async () => {
    setChecking(true)
    setError(null)
    try {
      return await reread()
    } catch (err) {
      setError(isCodex ? codexCheckFailure(err) : message(err))
      return null
    } finally {
      setChecking(false)
    }
  }
  const readAgent = async () => (await reread()) ?? agent

  const landInstall = async () => {
    await check()
    // Someone can be signing in on a terminal meanwhile.
    if (!root.current?.querySelector('[data-sign-in-terminal]')) moveOn()
  }
  // A success found on arrival is old news, which the agent's own state already tells.
  const [followed, setFollowed] = useState(false)
  const { install: request, shown, running: installing, live } = useAgentInstall(client, agent.name, (failure) => {
    setFollowed(true)
    if (failure) setInstallError(failure)
    else void landInstall()
  })
  const ownInstall = shown?.name === agent.name
  const showInstall = !!shown && (shown.running || (ownInstall && (followed || (!!shown.error && needsInstall))))
  const installFailed = showInstall && ownInstall && !!shown.error
  const installingLabel = useStore((s) => {
    const other = s.agentList?.agents.find((item) => item.name === shown?.name)
    return ownInstall ? name : other ? label(other) : shown?.name ?? name
  })
  // The row setup opened with can be older than an install that ended since.
  useEffect(() => {
    if (shown && !shown.running && !shown.error && ownInstall && !followed && needsInstall) void check()
    // Once for each install read back, not for what the check changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [shown])
  const install = async () => {
    setFollowed(true)
    setInstallError(null)
    setResult(null)
    try {
      const answer = await request(enhanced)
      if (!answer) return
      setResult(answer)
      setAgent((current) => ({ ...current, installed: answer.installed, enhanced_installed: answer.enhanced_installed }))
      if (answer.error) setInstallError(answer.error)
      else await landInstall()
    } catch (err) {
      setInstallError(message(err))
    }
  }

  const finish = (done = agent) => {
    if (!requireEnhanced) {
      const chosen = enhanced && done.enhanced_installed ? 'acp' : 'tui'
      // One left without a login does not become the agent New session starts with.
      const preferred = ready(done) || saidSignedIn
      const known = !caps.hasMethod('launch.defaults.get') || (saved.fresh && !saved.error && saved.result !== null)
      // A mode nobody picked never replaces a saved one: neither one just read, Background included, nor one that could not be read.
      if (picked) rememberChoice(done.name, chosen, undefined, preferred)
      else if (known) rememberChoice(done.name, remembered ?? chosen, undefined, preferred)
    }
    onDone(done)
  }

  const runnable = (read: AgentInfo) => !needs(read) && ready(read)
  const loginUnknown = agent.login_found === undefined && !agent.login_problem
  const proves = provesSignIn(agent, live)
  const signInDone = installed && (shipped ? ready(agent) && (proves || saidSignedIn || ready(opened)) : saidSignedIn || (ready(agent) && !loginUnknown))
  const done = runnable(agent) || (!needsInstall && signInDone)
  // The one filled button belongs to the first step that still needs something.
  const next = needsInstall ? 'install' : !signInDone ? 'sign-in' : 'done'
  const guided = !!loginCommand && hasTerminal && shipped && agent.name === loginAgent && !!agent.login_command
  // A guided sign-in that makes the agent ready finishes setup without a second Done.
  const signedIn = async () => {
    const wasReady = signingIn?.wasReady
    setSigningIn(null)
    const read = await check()
    if (read && !wasReady && runnable(read)) finish(read)
  }

  if (changed) return <Callout tone="warning" role="alert">{serverChanged}</Callout>

  const choosesMode = !requireEnhanced && enhancedSupported(agent)
  const first = choosesMode ? 2 : 1
  // A custom agent's sign-in is the person's to answer, here or with No sign-in needed.
  const finishWaits = !installed || (!shipped && hasTerminal && !signInDone)
  const headingRef = (step: typeof next) => (step === next ? nextStep : undefined)

  const terminalSignIn = (command: string) => (
    <TerminalSignIn
      key={command}
      agent={agent}
      name={name}
      command={command}
      hint={agent.console_login_command ? undefined : login?.hint}
      alternative={login?.alternative}
      client={client}
      read={readAgent}
      primary={next === 'sign-in'}
      proves={loginEndsSignIn(agent, live)}
      settled={signInDone}
      onDone={() => {
        setSaidSignedIn(true)
        void check().then(moveOn)
      }}
    />
  )
  const signIn = !installed ? (
    <p className="text-ui-sm text-muted">Opens once {name} is installed.</p>
  ) : isCodex ? (
    !installing && <CodexSetup key={identity} agent={agent} client={client} check={() => void check()} />
  ) : signsInElsewhere(agent) ? (
    <SignInElsewhere agent={agent} />
  ) : !hasTerminal ? (
    <>
      {agent.console_login_command && <SignInKindChoice value={kind} onChange={setKind} use="default" />}
      {login?.alternative && <LoginAlternative text={login.alternative} />}
      <p className="text-ui text-text">On a computer with the CLI, open your Environment terminal and sign in there. {agent.console_login_command ? '' : login?.hint}</p>
      <CodeBlock>{[`${cli} terminal`, loginCommand ?? agent.executable ?? agent.name].join('\n')}</CodeBlock>
    </>
  ) : guided ? (
    <>
      <p className="text-ui text-text">Opens a dialog that runs the sign-in and gives you its link. The login stays in your home on the server, for all your workspaces.</p>
      <Button className="self-start" variant={next === 'sign-in' ? 'primary' : 'secondary'} onClick={() => setSigningIn({ wasReady: runnable(agent) })}>Sign in to {name}</Button>
      <Collapsible>
        <CollapsibleTrigger>Use the terminal instead</CollapsibleTrigger>
        <CollapsibleContent className="flex min-w-0 flex-col gap-3 pt-3">
          {agent.console_login_command && <SignInKindChoice value={kind} onChange={setKind} use="default" />}
          {terminalSignIn(loginCommand)}
        </CollapsibleContent>
      </Collapsible>
    </>
  ) : terminalSignIn(loginCommand ?? agent.executable ?? agent.name)

  const title = (
    <h2 className="flex items-center gap-2 text-title text-text">
      <AgentGlyph agent={agent.glyph ?? agent.name} colored className="size-5" />
      Set up {name}
    </h2>
  )
  return (
    <section ref={root} aria-label={`Set up ${name}`} className="flex min-w-0 flex-col gap-6">
      {showStepJump ? (
        <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-4 gap-y-2">
          {title}
          {next !== 'done' && <Button variant="link" onClick={() => {
            nextStep.current?.focus({ preventScroll: true })
            nextStep.current?.scrollIntoView({ block: 'start' })
          }}>
            {next === 'sign-in' ? 'Go to sign-in' : 'Go to installation'}<ArrowDown />
          </Button>}
        </div>
      ) : title}

      {requireEnhanced && <p className="text-ui text-text">The assistant uses {name} in Enhanced mode, so its Enhanced adapter is installed too.</p>}
      {!requireEnhanced && !choosesMode && <p className="text-ui text-text">Sessions of {name} use Standard: you work in the agent&apos;s own terminal.</p>}
      {choosesMode && (
        <SetupStep number={1} title="Choose how sessions show it" done={!needsInstall}>
          <ModeComparison agent={agent} value={mode} onChange={setPicked} />
        </SetupStep>
      )}

      <SetupStep number={first} title="Install" done={!needsInstall} headingRef={headingRef('install')}>
        {canInstall ? (
          <>
            <p className="text-ui text-text">
              {needsInstall
                ? `Installs ${name}${enhanced && agent.enhanced === 'adapter' ? ' and its Enhanced adapter' : ''} in your Environment, your own sandbox on the server. Every workspace can use it.`
                : `${name} is installed in your Environment${enhanced ? ' with Enhanced' : ''}.`}
            </p>
            {!installFailed && (
              <div className="flex flex-wrap items-center gap-2">
                <Button variant={needsInstall ? 'primary' : 'secondary'} busy={installing} hint={installing && !ownInstall ? 'One install runs at a time' : undefined} onClick={() => void install()}>
                  {needsInstall ? `Install ${name}` : 'Install again'}
                </Button>
                {installing && !live && <span role="status" className="text-ui-sm text-muted">Installing, this can take a few minutes…</span>}
              </div>
            )}
          </>
        ) : !needsInstall ? (
          <p className="text-ui text-text"><Code>{agent.executable ?? agent.name}</Code> is in ~/.local/bin in your Environment, where every workspace&apos;s sessions find it.</p>
        ) : hasTerminal ? (
          <CommandInstall
            key={typedInstall}
            agent={agent}
            name={name}
            suggested={typedInstall}
            client={client}
            read={async () => (await peek()) ?? agent}
            needs={needs}
            canSearch={caps.hasMethod('terminal.exec')}
            onInstalled={() => void check().then(moveOn)}
          />
        ) : (
          <>
            <p className="text-ui text-text">On a computer with the CLI, open your Environment terminal and {typedInstall ? 'install it there:' : <>install the <Code>{agent.executable ?? agent.name}</Code> executable into ~/.local/bin:</>}</p>
            <CodeBlock>{[`${cli} terminal`, typedInstall].filter(Boolean).join('\n')}</CodeBlock>
          </>
        )}
        {showInstall && (
          <InstallPanel install={shown} name={installingLabel} retry={<Button size="sm" variant={needsInstall ? 'primary' : 'secondary'} onClick={() => void install()}>Try again</Button>} />
        )}
        {installError && !installFailed && (
          <Callout tone="failed" role="alert" title="Install failed">
            {installError}
          </Callout>
        )}
        {result && !live && (
          <Collapsible defaultOpen={!!result.error}>
            <CollapsibleTrigger>Install output</CollapsibleTrigger>
            <CollapsibleContent className="pt-2">
              <div className="max-h-64 overflow-y-auto">
                <CodeBlock className="whitespace-pre-wrap break-words">{result.log_tail.trim() || 'The command printed nothing.'}</CodeBlock>
              </div>
            </CollapsibleContent>
          </Collapsible>
        )}
      </SetupStep>

      <SetupStep number={first + 1} title="Sign in" done={signInDone} headingRef={headingRef('sign-in')}>
        {signIn}
        {signingIn && (
          <SignInSheet onClose={() => void signedIn()}>
            <DefaultSignIn
              client={client}
              target={agent.login_found === true && !agent.login_problem
                ? { agent: loginAgent, mode: 'again', switching: true }
                : { agent: loginAgent, mode: agent.login_problem ? 'again' : 'first' }}
              onClose={() => void signedIn()}
            />
          </SignInSheet>
        )}
      </SetupStep>

      <SetupStep number={first + 2} title="Finish" done={next === 'done'} headingRef={headingRef('done')}>
        {finishWaits ? <p className="text-ui-sm text-muted">{installed ? 'Opens once you sign in or say that none is needed.' : `Opens once ${name} is installed and signed in.`}</p> : <ul aria-label={`${name} status`} className="flex flex-col gap-1">
          <Fact ok>Installed</Fact>
          {enhanced && <Fact ok={agent.enhanced_installed === true}>{agent.enhanced_installed ? 'Enhanced installed' : 'Enhanced not installed'}</Fact>}
          {agent.login_problem
            ? <Fact ok={false}>{signedOutState(agent)}: <span className="min-w-0 font-code text-ui-sm break-words">{agent.login_problem}</span></Fact>
            : agent.login_found !== undefined && <Fact ok={agent.login_found}>{agent.login_found ? 'Login found' : 'No login found'}</Fact>}
        </ul>}
        {!finishWaits && loginUnknown && !shipped && <p className="text-ui-sm text-muted">Cloudfield cannot check the sign-in of {name}: no login file is set.</p>}
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        <div className="flex flex-wrap items-center gap-2">
          {done && !finishWaits && <Button variant={next === 'done' ? 'primary' : 'secondary'} onClick={() => finish()}>Done</Button>}
          {!needsInstall && !done && !finishWaits && <Button variant="secondary" onClick={() => finish()}>Finish without signing in</Button>}
          {/* Where setup installs nothing itself, only a check shows what the person installed. */}
          {(!finishWaits || !(canInstall || hasTerminal)) && <Button variant="secondary" busy={checking} onClick={() => void check()}>Check again</Button>}
        </div>
      </SetupStep>
    </section>
  )
}
