import { type ReactNode, type Ref, useEffect, useRef, useState } from 'react'
import { enhancedSupported, label, loginFor, ready, setupMode, signedOutState } from '@/components/agents/agent-copy'
import { useAgentInstall } from '@/components/agents/agent-install'
import { InstallPanel } from '@/components/agents/install-panel'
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
import { CopyButton } from '@/components/ui/copy-button'
import { Callout } from '@/components/ui/callout'
import { Code, CodeBlock } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { StatusMark } from '@/components/ui/status-dot'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { AgentInfo, AgentInstallResult } from '@/lib/types'
import { cn, focusRing } from '@/lib/utils'
import { TerminalDock } from '@/routes/environment/terminal-dock'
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
    <section aria-label={title} className="flex min-w-0 flex-col gap-3">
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
  const commandSource = useRef<HTMLElement>(null)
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
  const [checked, setChecked] = useState(false)
  const [signingIn, setSigningIn] = useState<{ wasReady: boolean } | null>(null)
  const signInButton = useRef<HTMLButtonElement>(null)
  const [landed, setLanded] = useState(0)
  // The install output pushes the next action below the sticky action row.
  useEffect(() => { if (landed) signInButton.current?.scrollIntoView({ block: 'center' }) }, [landed])
  const name = label(agent)
  const first = requireEnhanced ? 1 : 2
  const enhanced = mode === 'acp'
  const shipped = agent.source === 'shipped'
  const canInstall = shipped && !!agent.install_script && caps.hasMethod('agent.install')
  const needsInstall = agent.installed !== true || (enhanced && agent.enhanced_installed !== true)
  const hasTerminal = caps.hasWS('terminal')
  const identity = useStore((s) => s.identityKey)
  const [kind, setKind] = useState<SignInKind>('subscription')
  const login = loginFor(agent)
  const loginCommand = signInCommand(agent, kind) ?? login?.command
  const showLogin = !!login && agent.installed && (canInstall || !needsInstall)
  const isCodex = shipped && agent.name === 'codex'
  const codex = isCodex && agent.installed
  const { read, changed } = useCodexLogin(client, isCodex)
  const typedInstall = enhanced ? agent.enhanced_install_script ?? agent.install_script : agent.install_script
  const setupCommand = showLogin ? loginCommand : typedInstall

  const check = async () => {
    setChecking(true)
    setError(null)
    const at = useStore.getState().identityKey
    try {
      const list = isCodex ? await read() : await client.agentList()
      if (!list) return
      // The sign-in dialog reads the agent from the store list, not from setup.
      if (!isCodex && useStore.getState().identityKey === at) useStore.getState().setAgentList(at, list)
      const listed = list.find((item) => item.name === agent.name)
      if (!listed) throw new Error(`agent.list no longer lists ${agent.name}`)
      setAgent(listed)
      setChecked(true)
      return listed
    } catch (err) {
      setError(isCodex ? codexCheckFailure(err) : message(err))
    } finally {
      setChecking(false)
    }
  }

  const landInstall = async () => {
    await check()
    setLanded((n) => n + 1)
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
      const known = !caps.hasMethod('launch.defaults.get') || (saved.fresh && !saved.error && saved.result !== null)
      // A mode nobody picked never replaces a saved one: neither one just read, Background included, nor one that could not be read.
      if (picked) rememberChoice(done.name, chosen)
      else if (known) rememberChoice(done.name, remembered ?? chosen)
    }
    onDone(done)
  }

  const runnable = (read: AgentInfo) => read.installed === true && (!enhanced || read.enhanced_installed === true) && ready(read)
  const done = checked && runnable(agent)
  const guided = showLogin && hasTerminal && shipped && agent.name === loginAgent && !!agent.login_command
  // A guided sign-in that makes the agent ready finishes setup without a second Done.
  const signedIn = async () => {
    const wasReady = signingIn?.wasReady
    setSigningIn(null)
    const read = await check()
    if (read && !wasReady && runnable(read)) finish(read)
  }

  if (changed) return <Callout tone="warning" role="alert">{serverChanged}</Callout>

  const manual = (
    <>
      {showLogin && agent.console_login_command && <SignInKindChoice value={kind} onChange={setKind} use="default" />}
      {showLogin && login?.alternative && <LoginAlternative text={login.alternative} />}
      {(!codex || !showLogin) && (agent.installed === true || !canInstall) && (
        hasTerminal ? (
          <>
            {showLogin && login && (
              <p className="text-ui text-text">
                Log in once by running <Code ref={commandSource}>{loginCommand}</Code> in your environment terminal. {!agent.console_login_command && login.hint}
              </p>
            )}
            {setupCommand && (
              <>
                <p className="text-ui text-text">Paste the command at a shell prompt, review it, then press Enter.</p>
                <CopyButton text={setupCommand} source={commandSource}>{showLogin ? 'Copy login command' : 'Copy install command'}</CopyButton>
              </>
            )}
            <TerminalDock client={client} openOnMount />
          </>
        ) : (
          <>
            <p className="text-ui text-text">Open your environment terminal from a computer with the CLI, then {showLogin ? `log in. ${agent.console_login_command ? '' : login?.hint ?? ''}` : 'install the agent:'}</p>
            <CodeBlock>{[`${cli} terminal`, setupCommand].filter(Boolean).join('\n')}</CodeBlock>
          </>
        )
      )}
    </>
  )

  const title = (
    <h2 className="flex items-center gap-2 text-title text-text">
      <AgentGlyph agent={agent.glyph ?? agent.name} colored className="size-5" />
      Set up {name}
    </h2>
  )
  return (
    <section aria-label={`Set up ${name}`} className="flex min-w-0 flex-col gap-6">
      {showStepJump ? (
        <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-4 gap-y-2">
          {title}
          <Button variant="link" onClick={() => {
            nextStep.current?.focus({ preventScroll: true })
            nextStep.current?.scrollIntoView({ block: 'start' })
          }}>
            {codex || showLogin ? 'Go to sign-in' : 'Go to installation'}<ArrowDown />
          </Button>
        </div>
      ) : title}

      {requireEnhanced ? (
        <p className="text-ui text-text">The assistant uses {name} in Enhanced mode, so its Enhanced adapter is installed too.</p>
      ) : (
        <SetupStep number={1} title="Choose how sessions show it">
          <ModeComparison agent={agent} value={mode} onChange={setPicked} />
          {!enhancedSupported(agent) && <p className="text-ui-sm text-muted">Sessions of {name} use Standard.</p>}
        </SetupStep>
      )}

      <SetupStep
        number={first}
        done={checked && agent.installed === true && ready(agent)}
        title={codex ? 'Codex sign-in' : canInstall ? 'Install and log in' : 'Install and log in in your environment'}
        headingRef={showStepJump ? nextStep : undefined}
      >
        {canInstall ? (
          <>
            <p className="text-ui text-text">
              {needsInstall
                ? `Installs ${name}${enhanced && agent.enhanced === 'adapter' ? ' and its Enhanced adapter' : ''} in your Environment, your sandbox on the server. Every workspace can use it.`
                : `${name} is installed in your environment${enhanced ? ' with Enhanced' : ''}.`}
            </p>
            <div className="flex flex-wrap items-center gap-2">
              {!installFailed && (
                <Button variant={needsInstall ? 'primary' : 'secondary'} busy={installing} hint={installing && !ownInstall ? 'One install runs at a time' : undefined} onClick={() => void install()}>
                  {needsInstall ? `Install ${name}` : 'Install again'}
                </Button>
              )}
              {installing && !live && <span role="status" className="text-ui-sm text-muted">Installing, this can take a few minutes…</span>}
            </div>
          </>
        ) : !showLogin && (
          <p className="text-ui text-text">
            {typedInstall
              ? <>Run <Code ref={commandSource}>{typedInstall}</Code> in your Environment terminal below.</>
              : `Install the ${agent.executable ?? agent.name} executable into ~/.local/bin from your Environment terminal below.`}
          </p>
        )}
        {showInstall && (
          <InstallPanel install={shown} name={installingLabel} retry={<Button size="sm" variant="secondary" onClick={() => void install()}>Try again</Button>} />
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
        {codex && !installing && <CodexSetup key={identity} agent={agent} client={client} check={check} />}
        {showLogin && signsInElsewhere(agent) ? !codex && <SignInElsewhere agent={agent} /> : guided ? (
          <>
            <Button ref={signInButton} className="self-start" variant={(canInstall && needsInstall) || done ? 'secondary' : 'primary'} onClick={() => setSigningIn({ wasReady: runnable(agent) })}>Sign in to {name}</Button>
            <Collapsible>
              <CollapsibleTrigger>Use the terminal instead</CollapsibleTrigger>
              <CollapsibleContent className="flex min-w-0 flex-col gap-3 pt-3">{manual}</CollapsibleContent>
            </Collapsible>
          </>
        ) : manual}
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

      <SetupStep number={first + 1} title="Check" done={done}>
        {checked && (
          <ul aria-label={`${name} status`} className="flex flex-col gap-1">
            <Fact ok={agent.installed === true}>{agent.installed === true ? 'Installed' : 'Not installed'}</Fact>
            {enhanced && <Fact ok={agent.enhanced_installed === true}>{agent.enhanced_installed ? 'Enhanced installed' : 'Enhanced not installed'}</Fact>}
            {agent.login_problem
              ? <Fact ok={false}>{signedOutState(agent)}: <span className="min-w-0 font-code text-ui-sm break-words">{agent.login_problem}</span></Fact>
              : agent.login_found !== undefined && <Fact ok={agent.login_found}>{agent.login_found ? 'Login found' : 'No login found'}</Fact>}
          </ul>
        )}
        {checked && agent.installed === true && (agent.login_found === false || agent.login_problem) && (
          <p className="text-ui-sm text-muted">{agent.login_problem ? 'This login cannot sign the agent in' : "Cloudfield looks for the agent's login in your Environment"}. Sign in, then check again.</p>
        )}
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        <div className="flex flex-wrap items-center gap-2">
          {done ? (
            <Button onClick={() => finish()}>Done</Button>
          ) : (
            <Button variant="secondary" busy={checking} onClick={() => void check()}>
              {checking ? 'Checking…' : checked ? 'Check again' : 'Check'}
            </Button>
          )}
        </div>
      </SetupStep>
    </section>
  )
}
