import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { codexCheckFailure, codexCheckUnsupported, sameCodexLogin, serverChanged, useCodexLogin } from '@/components/agents/codex-login'
import { CodexSignIn, type CodexMethod, keyLoginFailure } from '@/components/agents/codex-sign-in'
import { label, loginFor } from '@/components/agents/agent-copy'
import { AddedSwitches, loginAgent, useAgentLogins } from '@/components/agents/agent-logins'
import { LoginAlternative, LoginFacts, NothingAdded, signInCommand, SignInElsewhere, type SignInKind, SignInKindChoice, signsInElsewhere, StepBody } from '@/components/agents/sign-in-parts'
import { type SignInInput, SignInTerminal } from '@/components/assistant/sign-in'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { ServerText } from '@/components/ui/server-text'
import { DialogDescription, DialogHeader, DialogTitle, dialogFooterClass } from '@/components/ui/dialog'
import { StepIndicator } from '@/components/ui/step-indicator'
import { type Api, ApiError, codeInvalidState, codeMethodNotFound } from '@/lib/api'
import { message } from '@/lib/format'
import type { AgentInfo, AgentLogin } from '@/lib/types'
import { useAgentList } from '@/routes/agents/use-agents'
import { sameIdentity, useStore } from '@/store'
import { useLoginsServer } from '@/store/hooks'
import { closeSignIn, type SignInTarget } from '@/store/sign-in-dialog'

/** A fresh Environment terminal tab, named as the CLI names its own (terminal tab names are 1 to 32 of a-z, 0-9 and -). */
function loginTab(agent: string): string {
  const suffix = Array.from(crypto.getRandomValues(new Uint8Array(6)), (byte) => 'abcdefghijklmnopqrstuvwxyz0123456789'[byte % 36]).join('')
  return `login-${agent}`.slice(0, 25) + `-${suffix}`
}

// Ctrl-C ends most sign-ins, and the `; exit` after them closes the tab. A shell that stopped the
// whole line on Ctrl-C is still at its prompt, so `exit` follows after a moment.
const exitAfterMs = 2000

type Ended = { agent: AgentInfo } | { error: string }

/**
 * When the kind read back after the default login's sign-in is not the kind chosen: what Cloudfield found in the files, then what
 * Anthropic documents Claude Code uses; null when it is. The file names are internal/memberhome's.
 */
function kindMismatch(chosen: SignInKind, kind: AgentLogin['kind']): string | null {
  if (chosen === 'console' && kind === 'subscription') {
    return 'Claude Code may still use your Claude subscription: ~/.claude/.credentials.json still holds it, though you chose Anthropic Console. Anthropic ranks a claude.ai login that still works above the active Console profile (~/.config/anthropic/credentials/<profile>.json). Cloudfield left that file in place. If this sign-in saved an API key (primaryApiKey in ~/.claude.json, or in ~/.claude/.config.json where that exists), Cloudfield cannot tell which of the two Claude Code uses: Anthropic does not document it.'
  }
  if (chosen === 'subscription' && kind === 'console') {
    return 'You chose Claude subscription, but ~/.claude/.credentials.json holds no subscription sign-in, and the active Console profile (~/.config/anthropic/credentials/<profile>.json) is still signed in, so Claude Code in a session uses that profile unless ANTHROPIC_PROFILE names another or a variable or setting Anthropic ranks above it signs Claude Code in.'
  }
  if (chosen === 'subscription' && kind === 'api_key') {
    return 'You chose Claude subscription, but ~/.claude/.credentials.json holds no subscription sign-in, and an API key (primaryApiKey) is still saved in ~/.claude.json, or in ~/.claude/.config.json where that exists, so Claude Code in a session uses that key unless CI is set or a variable or setting Anthropic ranks above it signs Claude Code in.'
  }
  return null
}

/**
 * Signs an agent's default login in as `cloudfield agent login` does: its login_command runs in a fresh Environment terminal tab
 * as `<login_command>; exit`, so nothing typed after the agent exits reaches a shell. The login it saves is read back from agent.list.
 * An agent with a console_login_command first asks which account to sign in to, and runs that command for the Console.
 */
export function DefaultSignIn({ target, client, setup, onClose = closeSignIn }: {
  target: SignInTarget
  client: Api
  setup?: CodexMethod
  onClose?: () => void
}) {
  const isCodex = target.agent === 'codex'
  const { agents, error, reload } = useAgentList(isCodex ? null : client)
  const { read, stillHere, changed, invalidate, link, local } = useCodexLogin(client, isCodex)
  const [current, setCurrent] = useState<AgentInfo>()
  const [method, setMethod] = useState(setup)
  const [optionsChanged, setOptionsChanged] = useState(false)
  const agent = isCodex ? current : agents?.find((item) => item.name === target.agent)
  const loginInfo = agent && loginFor(agent)
  // Once a read says the server keeps this sign-in out of the dashboard, no later read in this dialog brings the terminal or the key back.
  const [latched, setLatched] = useState<AgentInfo | null>(null)
  const elsewhere = latched ?? (agent && signsInElsewhere(agent) ? agent : null)
  if (elsewhere && !latched) setLatched(elsewhere)
  const codex = agent?.source === 'shipped' && agent.name === 'codex'
  const switching = codex ? !!agent.login_found && !agent.login_problem : target.switching
  const [saving, setSaving] = useState(false)
  const [previousLogin, setPreviousLogin] = useState(false)
  const claude = target.agent === loginAgent
  const loginsServer = useLoginsServer()
  const loginsOn = claude && loginsServer
  const logins = useAgentLogins(client, loginsOn)
  const reloadLogins = useRef(logins.reload)
  reloadLogins.current = logins.reload
  // Done shows the default login only from a list read after the exit, as an older one holds the account before the sign-in.
  const [loginsRead, setLoginsRead] = useState<'reading' | 'read' | 'failed'>('reading')
  const readLogins = useCallback(() => {
    setLoginsRead('reading')
    void reloadLogins.current().then((landed) => setLoginsRead(landed ? 'read' : 'failed'))
  }, [])
  const [attempt, setAttempt] = useState(0)
  const [tab, setTab] = useState(() => loginTab(target.agent))
  const [exited, setExited] = useState(false)
  const [ended, setEnded] = useState<Ended | null>(null)
  const [cancelling, setCancelling] = useState(false)
  // Cancel is offered from the attach on: the command is typed at the attach, so a Ctrl-C before it would be lost.
  const [attached, setAttached] = useState(false)
  const input = useRef<SignInInput | null>(null)
  const name = agent ? label(agent) : isCodex ? 'Codex' : target.agent
  const [chosen, setChosen] = useState<SignInKind | null>(null)
  // The command Start ran, so nothing read afterwards changes what the terminal types or the heading names.
  const [startedCommand, setStartedCommand] = useState<string | null>(null)
  const defaultKind = loginsOn ? logins.logins?.find((item) => item.id === 'default')?.kind : undefined
  // The preselection is the default login's kind; until it is read nothing is checked, so Start waits for a read or a pick.
  const kindRead = !agent?.console_login_command || !loginsOn || logins.logins !== null
  const kind = chosen ?? (!kindRead ? null : defaultKind === 'console' || defaultKind === 'api_key' ? 'console' : 'subscription')
  const choosing = startedCommand === null && (agent?.console_login_command || loginInfo)
  const command = startedCommand ?? (agent && (agent.console_login_command ? kind && signInCommand(agent, kind) : agent.login_command))
  const steps = ['Sign in', 'Done']
  // A switch's default login as listed at Start: a sign-in that failed, or signed in to the same account, reads back the same.
  const [before, setBefore] = useState<AgentLogin | undefined>()
  // Switching waits for agent.login.check: 'checking', null once it answers, else its refusal verbatim. An older server has no check.
  const [check, setCheck] = useState<string | null>(isCodex || target.switching ? 'checking' : null)
  const mounted = useRef(false)
  useLayoutEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])
  const runCheck = useCallback(async (onPass?: () => void, displayed?: AgentInfo) => {
    setCheck('checking')
    const same = sameIdentity()
    const active = () => mounted.current && same() && stillHere()
    try {
      if (isCodex) {
        const list = await read(true)
        if (!active() || !list) return
        const fresh = list.find((item) => item.name === 'codex')
        if (!fresh || (displayed && fresh.source !== 'shipped')) {
          setCheck('Codex is no longer available. Reload Cloudfield to check your agents.')
          return
        }
        setCurrent(fresh)
        setCheck(null)
        const needsReview = !!displayed && !sameCodexLogin(displayed, fresh)
        setOptionsChanged(needsReview)
        if (displayed && !needsReview) onPass?.()
        return
      }
      await client.agentLoginCheck(target.agent)
    } catch (err) {
      if (!active()) return
      const legacy = target.agent === loginAgent && err instanceof ApiError && err.code === codeMethodNotFound
      if (!legacy) {
        setCheck(isCodex ? codexCheckFailure(err) : message(err))
        return
      }
    }
    if (!active()) return
    setCheck(null)
    onPass?.()
  }, [client, target.agent, isCodex, read, stillHere])
  useEffect(() => {
    if (isCodex || target.switching) void runCheck()
  }, [isCodex, target.switching, runCheck])

  useEffect(() => {
    if (!exited) return
    let live = true
    const at = useStore.getState().identityKey
    const unconfirmed = 'Cloudfield could not confirm the saved login. Check Codex before trying again.'
    const result = isCodex ? read() : client.agentList()
    result.then(
      (list) => {
        if (!live || !list || !stillHere() || useStore.getState().identityKey !== at) return
        const found = list.find((item) => item.name === target.agent)
        if (saving && (!found?.login_found || found.login_problem || found.source !== 'shipped' || found.saved_login_kind === 'ChatGPT sign-in')) {
          setEnded({ error: unconfirmed })
          return
        }
        useStore.getState().setAgentList(at, list)
        setEnded(found ? { agent: found } : { error: `agent.list no longer lists ${target.agent}` })
      },
      (err: unknown) => live && setEnded({ error: saving ? unconfirmed : message(err) }),
    )
    if (loginsOn) readLogins()
    return () => { live = false }
  }, [client, exited, target.agent, loginsOn, readLogins, isCodex, read, stillHere, saving])
  useEffect(() => {
    if (!cancelling || exited) return
    const timer = setTimeout(() => input.current?.send('\x15exit\r'), exitAfterMs)
    return () => clearTimeout(timer)
  }, [cancelling, exited])
  useEffect(() => {
    if (cancelling && exited) onClose()
  }, [cancelling, exited, onClose])

  const again = () => {
    setTab(loginTab(target.agent))
    setStartedCommand(null)
    setSaving(false)
    setExited(false)
    setAttached(false)
    setEnded(null)
    setAttempt((n) => n + 1)
    if (isCodex || target.switching) void runCheck()
  }
  const header = (
    <DialogHeader>
      <DialogTitle>{elsewhere?.sign_in_refused ? `${name} sign-in is unavailable` : switching ? `Switch ${name} account` : <>Sign in to {name}{target.mode === 'again' && ' again'}</>}</DialogTitle>
      {command && !ended && agent?.installed !== false && !codex && !elsewhere && (
        <DialogDescription>
          Runs <span className="font-code">{command}</span> in a new tab of your Environment terminal. The login it saves is your default login, in your home.
        </DialogDescription>
      )}
    </DialogHeader>
  )

  if (changed) {
    return (
      <>
        {header}
        <Callout tone="needs-you" role="alert">{serverChanged}</Callout>
        <div className={dialogFooterClass}><Button variant="secondary" onClick={onClose}>Close</Button></div>
      </>
    )
  }

  if (agent?.installed === false) {
    return (
      <>
        {header}
        <Callout tone="needs-you">{name} is not installed. Choose Set up on the Agents page to install it before signing in.</Callout>
        <div className={dialogFooterClass}>
          <Button onClick={() => { onClose(); useStore.getState().navigate('agents') }}>Open Agents</Button>
        </div>
      </>
    )
  }

  if (!agent && error) {
    return (
      <>
        {header}
        <Callout tone="failed" role="alert" actions={<Button variant="secondary" onClick={reload}>Retry</Button>}>{error}</Callout>
      </>
    )
  }

  if (elsewhere) {
    return (
      <>
        {header}
        <SignInElsewhere agent={elsewhere} />
        <div className={dialogFooterClass}><Button variant="secondary" onClick={onClose}>Close</Button></div>
      </>
    )
  }

  if ((isCodex ? current : agents) && !agent?.login_command && !codex) {
    return (
      <>
        {header}
        <Callout tone="failed" role="alert">{agent ? `${name} has no sign-in command Cloudfield can run; sign it in from your Environment terminal.` : `agent.list does not list ${target.agent}`}</Callout>
        <div className={dialogFooterClass}><Button variant="secondary" onClick={onClose}>Close</Button></div>
      </>
    )
  }

  if (ended) {
    const read = 'agent' in ended ? ended.agent : null
    const failure = 'error' in ended ? ended.error
      : read!.login_problem ? `${name} is still signed out: ${read!.login_problem}`
        : read!.login_found === false || (codex && !read!.login_found) ? `${command} ended, but no login was found in your home` : null
    const login = loginsOn && loginsRead === 'read' ? logins.logins?.find((item) => item.id === 'default') : undefined
    const uncertain = codex && previousLogin && !saving
    // Only a recorded account counts as the same: a read that found none (a configuration file too large to read, say) proves nothing.
    const unchanged = !!before && !!login && before.kind === login.kind
      && before.organization_id === login.organization_id && before.email === login.email && !!(before.organization_id || before.email)
    const mismatch = chosen && login ? kindMismatch(chosen, login.kind) : null
    return (
      <>
        {header}
        <StepIndicator steps={failure ? [steps[0]!, saving ? 'Save unconfirmed' : 'Not signed in'] : steps} current={1} failed={!!failure} />
        {failure ? (
          saving ? (
            <>
              <StepBody><Callout tone="failed" role="alert" title="API key save unconfirmed">{failure}</Callout></StepBody>
              <div className={dialogFooterClass}>
                <Button variant="secondary" onClick={onClose}>Close</Button>
                <Button onClick={again}>Start again</Button>
              </div>
            </>
          ) : <NothingAdded text={failure} onClose={onClose} onAgain={again} />
        ) : (
          <>
            <StepBody>
              <Callout tone={mismatch || unchanged || uncertain ? 'needs-you' : 'done'} title={<span role="status">{login
                // The account facts come from Claude Code's configuration, which the new sign-in may have written, not from the file read as the kind.
                ? <LoginFacts login={mismatch ? { ...login, email: undefined, organization_name: undefined } : login} />
                : saving ? 'API key saved' : uncertain ? 'Account change unconfirmed' : 'Login found'}</span>}>
                {saving && <p>Cloudfield checked that Codex saved the key. OpenAI checks it on use.</p>}
                {uncertain && <p role="alert">Cloudfield found a login but cannot tell whether it changed. Check your account in Codex before starting work.</p>}
                {(mismatch || unchanged) && (
                  <div role="alert" className="flex flex-col gap-2 text-ui-sm text-text">
                    {mismatch && <p>{mismatch}</p>}
                    {unchanged && <p>Your default login did not change: it is the same login and account as before this sign-in. The sign-in may have failed in the terminal, or signed in to the same account.</p>}
                  </div>
                )}
                {login && <AddedSwitches login={login} sharedWith={null} client={client} onChanged={logins.reload} />}
                {loginsOn && loginsRead === 'reading' && <p className="text-ui-sm text-muted">Reading your logins…</p>}
                {loginsOn && loginsRead === 'failed' && (
                  <div className="flex flex-col items-start gap-2">
                    <p role="alert" className="font-code text-ui-sm break-words text-state-failed"><ServerText text={logins.error ?? ''} /></p>
                    <Button size="sm" variant="secondary" onClick={readLogins}>Retry</Button>
                  </div>
                )}
              </Callout>
            </StepBody>
            <div className={dialogFooterClass}>
              {(unchanged || uncertain) && <Button variant="secondary" onClick={again}>Start again</Button>}
              <Button onClick={onClose}>Done</Button>
            </div>
          </>
        )}
      </>
    )
  }

  if (check !== null) {
    return (
      <>
        {header}
        <StepIndicator steps={steps} current={0} />
        <StepBody>
          {check === 'checking'
            ? <p role="status" className="text-ui-sm text-muted">{isCodex ? 'Checking your Codex login…' : 'Checking the sessions on your default login…'}</p>
            : isCodex && check === codexCheckUnsupported
              ? <Callout tone="needs-you" role="alert">{check}</Callout>
              : (
                <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={() => runCheck()}>Retry</Button>}>
                  {isCodex ? check : <span className="font-code"><ServerText text={check} /></span>}
                </Callout>
              )}
        </StepBody>
        <div className={dialogFooterClass}>
          <Button variant="secondary" onClick={onClose}>Cancel</Button>
        </div>
      </>
    )
  }

  if (saving) {
    return <>{header}<p role="status" className="text-ui-sm text-muted">Saving and checking the API key…</p></>
  }

  if (choosing && codex) {
    return (
      <>
        {header}
        <StepIndicator steps={steps} current={0} />
        <CodexSignIn agent={agent} missingLink={local && !link} initial={method} optionsChanged={optionsChanged} onClose={onClose} onStart={(key) => {
          setMethod(key ? 'key' : 'device')
          void runCheck(() => {
            if (!key) {
              setPreviousLogin(!!agent.login_found || target.mode === 'again')
              setStartedCommand(agent.login_command ?? loginInfo!.command)
              return
            }
            setSaving(true)
            client.agentLoginApiKey(key, agent.login_found === true, link).then(
              () => { if (mounted.current && stillHere()) setExited(true) },
              (err: unknown) => {
                if (!mounted.current || !stillHere()) return
                if (err instanceof ApiError && err.code === codeInvalidState) invalidate()
                else setEnded({ error: keyLoginFailure(err) })
              },
            )
          }, agent)
        }} />
      </>
    )
  }

  if (choosing) {
    return (
      <>
        {header}
        <StepIndicator steps={steps} current={0} />
        <StepBody>
          {!kindRead && logins.error !== null && (
            <Callout tone="failed" role="alert" title="Your logins were not read" actions={<Button size="sm" variant="secondary" onClick={() => void logins.reload()}>Retry</Button>}>
              <span className="font-code"><ServerText text={logins.error} /></span>
              <p className="text-ui-sm text-text">Your default login&apos;s kind is unknown: pick one below, or read the logins again.</p>
            </Callout>
          )}
          {agent?.console_login_command
            ? kindRead || logins.error !== null
              ? <SignInKindChoice value={kind} onChange={setChosen} use="default" />
              : <p role="status" className="text-ui-sm text-muted">Reading your logins…</p>
            : <p className="text-ui text-text">{loginInfo?.hint}</p>}
          {loginInfo?.alternative && <LoginAlternative text={loginInfo.alternative} />}
        </StepBody>
        <div className={dialogFooterClass}>
          <Button variant="secondary" onClick={onClose}>Cancel</Button>
          <Button disabled={!kind || !command} onClick={() => {
            const prior = target.switching ? logins.logins?.find((item) => item.id === 'default') : undefined
            const start = () => {
              if (agent?.console_login_command) setChosen(kind)
              setStartedCommand(command!)
              setBefore(prior)
            }
            if (target.switching) runCheck(start)
            else start()
          }}>Start sign-in</Button>
        </div>
      </>
    )
  }

  return (
    <>
      {header}
      <StepIndicator steps={steps} current={0} />
      {command ? (
        <SignInTerminal
          key={attempt}
          agent={{ name: target.agent, display_name: name }}
          socket={() => client.terminalSocket(tab)}
          initialLine={`${command}; exit\r`}
          input={input}
          paste={claude}
          onAttached={() => setAttached(true)}
          onExit={() => setExited(true)}
          grow
          className="max-md:flex-1"
          terminalClassName="max-md:min-h-64 max-md:flex-1"
          footer={(over) => (
            <div className="flex flex-col gap-2">
              <p className="text-ui-sm text-muted">
                {over
                  ? <>The connection dropped. The sign-in keeps running in the Environment terminal tab <span className="font-code">{tab}</span>.</>
                  : <>Close keeps it running in the Environment terminal tab <span className="font-code">{tab}</span>.</>}
              </p>
              <div className={dialogFooterClass}>
                {!over && (
                  <Button variant="secondary" disabled={cancelling || !attached} onClick={() => {
                    setCancelling(true)
                    input.current?.send('\x03')
                  }}>{cancelling ? 'Cancelling…' : 'Cancel sign-in'}</Button>
                )}
                <Button variant="secondary" onClick={onClose}>Close</Button>
              </div>
            </div>
          )}
        />
      ) : (
        <p role="status" className="text-ui-sm text-muted">Reading your agents…</p>
      )}
    </>
  )
}
