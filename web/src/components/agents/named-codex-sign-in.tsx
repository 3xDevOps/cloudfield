import { useEffect, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { DialogHeader, DialogTitle, dialogFooterClass } from '@/components/ui/dialog'
import { StepIndicator } from '@/components/ui/step-indicator'
import { type Api, ApiError, codeInvalidState } from '@/lib/api'
import { capability } from '@/lib/capability'
import { message } from '@/lib/format'
import { insecurePage } from '@/lib/gateway-binding'
import { loginNameProblem } from '@/lib/login-name'
import type { AgentInfo, AgentLoginSignIn } from '@/lib/types'
import { useStore } from '@/store'
import { closeSignIn, type SignInTarget, useSignInDialog } from '@/store/sign-in-dialog'
import { useAgentLogins } from './agent-logins'
import { codexDevice, codexMethod, serverChanged, useCodexLogin, useNamedCodex } from './codex-login'
import { CodexSignIn, keyLoginFailure } from './codex-sign-in'
import { AddedTerminal, DefaultSignInRuns, defaultSignInRuns, LoginName, NothingAdded, RunningSignIn, type SignInOutcome, StepBody, useSignInResult, Waiting } from './sign-in-parts'

export function NamedCodexSignIn({ client, target, onSaving }: { client: Api; target: SignInTarget; onSaving: (pending: boolean) => void }) {
  const enabled = useNamedCodex()
  const { read, stillHere, changed, local, link } = useCodexLogin(client, true, 'named')
  const { logins, signIn, error, addedRefused, reload } = useAgentLogins(client, enabled, 'codex')
  const [agent, setAgent] = useState<AgentInfo>()
  const [name, setName] = useState('')
  const [chosen, setChosen] = useState('')
  const [running, setRunning] = useState<Pick<AgentLoginSignIn, 'login_id' | 'name' | 'replaces'>>()
  const [outcome, setOutcome] = useState<SignInOutcome>()
  const [failure, setFailure] = useState('')
  const [busy, setBusy] = useState(false)
  const mounted = useRef(false)
  const active = () => mounted.current && stillHere() && useSignInDialog.getState().target === target
  useEffect(() => {
    if (!enabled) return
    mounted.current = true
    let live = true
    read().then((list) => {
      if (!live || !list) return
      const current = list.find((item) => item.name === 'codex' && item.source === 'shipped' && item.installed)
      if (!current) setFailure('Shipped Codex is no longer available.')
      else setAgent(current)
    }, (err: unknown) => { if (live) setFailure(message(err)) })
    return () => { live = false; mounted.current = false }
  }, [read, enabled])

  const resume = target.mode === 'add' && target.login !== undefined
  const returning = resume && target.login?.startsWith('lgn-') && target.name
    ? { login_id: target.login, name: target.name, replaces: target.replaces ?? undefined } : undefined
  const device = running ?? returning
  const listed = signIn?.login_id === device?.login_id ? signIn : undefined
  const replace = target.mode === 'again'
  const replacing = replace ? logins?.find((item) => item.id === target.login) : undefined
  const problem = loginNameProblem(name, logins?.map((item) => item.name) ?? [])
  const deviceSupported = useStore((s) => codexDevice(capability(s.capabilities)))
  const id = device?.login_id ?? (resume ? undefined : signIn?.login_id)
  const elsewhere = defaultSignInRuns(target, signIn)
  const canWait = deviceSupported && enabled && agent && logins && !changed && !outcome && !elsewhere
  useSignInResult(client, 'codex', canWait ? id : undefined, (result) => {
    if (!device) void reload()
    else if ('login' in result && (result.login.id !== (device.replaces ?? device.login_id) || result.login.kind !== 'subscription')) {
      setFailure('Cloudfield could not confirm the ChatGPT login. Check your Codex logins.')
    } else setOutcome(result)
  })

  const start = async (key?: string) => {
    if (busy || !agent) return
    setBusy(true)
    let savingKey = false
    try {
      const state = await client.agentLoginState('codex')
      const agents = await read()
      if (!active()) return
      const current = agents?.find((item) => item.name === 'codex' && item.source === 'shipped' && item.installed)
      const fresh = state.logins.find((item) => item.id === replacing?.id)
      const caps = capability(useStore.getState().capabilities)
      if (!current || state.agent !== 'codex' || state.sign_in || !caps.hasMethod('agent.login.list') ||
        (replace ? !replacing || !fresh || fresh.name !== replacing.name || fresh.kind !== replacing.kind
          : !chosen || loginNameProblem(chosen, state.logins.map((item) => item.name)))) {
        throw new Error('Your Codex logins changed. Close this dialog and check them again.')
      }
      if (state.added_refused) throw new Error(state.added_refused)
      if (key !== undefined) {
        if (!caps.hasMethod('agent.login.api_key') || insecurePage() || (local && !link) || !current.api_key_login || (replace && fresh?.kind !== 'api_key')) throw new Error(serverChanged)
        savingKey = true
        onSaving(true)
        const login = await client.codexNamedKey(key, replacing ? { login_id: replacing.id } : { name: chosen }, link)
        if (!active()) return
        if (login.kind !== 'api_key' || !login.id.startsWith('lgn-') || (replacing ? login.id !== replacing.id : login.name !== chosen)) throw new Error()
        setOutcome({ login })
      } else {
        if (!codexDevice(caps) || !current.login_command || current.login_command !== agent.login_command || (replace && fresh?.kind !== 'subscription')) throw new Error(serverChanged)
        const { login_id } = await client.agentLoginAdd('codex', replacing ? '' : chosen, replacing ? { replace: replacing.id } : {})
        if (!active()) return
        if (!login_id.startsWith('lgn-')) throw new Error('The server returned no named sign-in ID.')
        setRunning({ login_id, name: replacing?.name ?? chosen, replaces: replacing?.id })
      }
    } catch (err) {
      if (!active()) return
      if (savingKey && err instanceof ApiError && err.code === codeInvalidState) setFailure(serverChanged)
      else setFailure(savingKey ? `API key save unconfirmed. ${keyLoginFailure(err)}` : message(err))
    } finally {
      if (savingKey) onSaving(false)
      if (active()) setBusy(false)
    }
  }

  if (elsewhere) return <DefaultSignInRuns agent="codex" name="Codex" />

  const again = replace || !!device?.replaces
  const steps = again ? ['Sign in', 'Done'] : ['Name', 'Sign in', 'Done']
  const title = again ? `Sign in to private login “${device?.name ?? target.name}” again`
    : chosen || device ? `Sign in to private login “${device?.name ?? chosen}”` : 'Add a private Codex login'
  const header = <DialogHeader><DialogTitle className="wrap-anywhere">{title}</DialogTitle></DialogHeader>
  const unavailable = !enabled || changed ? serverChanged
    : failure || (!running && error) || (!device && addedRefused)
      || ((signIn || device) && !deviceSupported && 'This gateway cannot attach to the running device sign-in.')
      || (logins && resume && !device && 'This sign-in is no longer running. Check your Codex logins.')
      || (logins && replace && (!replacing?.id.startsWith('lgn-') || replacing.name !== target.name ||
        (replacing.kind !== 'api_key' && replacing.kind !== 'subscription')) && 'This login is missing or its sign-in method is unknown. Check your Codex logins.')
  if (unavailable) return <>{header}<NothingAdded text={unavailable} onClose={closeSignIn} /></>
  if (outcome) {
    const failed = 'refused' in outcome
    return (
      <>
        {header}
        <StepIndicator steps={steps} current={failed ? steps.length - 1 : steps.length} failed={failed} />
        {failed ? <NothingAdded text={outcome.refused} onClose={closeSignIn} /> : (
          <>
            <StepBody>
              <Callout tone="done" title={again ? 'Signed in again' : 'Login added'}>
                {codexMethod(outcome.login)}. {outcome.login.kind === 'api_key' && 'OpenAI checks the key on use. '}Choose this private login when you start a new session.
              </Callout>
            </StepBody>
            <div className={dialogFooterClass}><Button onClick={closeSignIn}>Done</Button></div>
          </>
        )}
      </>
    )
  }
  if (!agent || !logins || busy) return <>{header}<Waiting>{busy ? 'Starting sign-in…' : 'Checking Codex logins…'}</Waiting></>
  if (returning && !running && !listed) return <>{header}<Waiting>Checking the sign-in result…</Waiting></>
  if (signIn && !device) {
    return <>{header}<RunningSignIn client={client} agent="codex" signIn={signIn} onReturn={() => setRunning(signIn)} onCancelled={() => void reload()} /></>
  }
  return (
    <>
      {header}
      <StepIndicator steps={steps} current={again ? 0 : chosen || device ? 1 : 0} />
      {device ? (
        <>
          {error && <Callout tone="failed" role="alert">{error}</Callout>}
          <AddedTerminal client={client} agent="codex" id={device.login_id} endsAt={listed?.ends_at}
            onAttached={() => { setRunning(device); void reload() }} onClose={() => { if (active()) closeSignIn() }} />
        </>
      ) : chosen || replacing ? (
        <CodexSignIn agent={agent} named={{ name: replacing?.name ?? chosen, replacing }} initial={replacing?.kind === 'api_key' ? 'key' : 'device'}
          missingLink={local && !link} optionsChanged={false} onClose={closeSignIn} onStart={start} />
      ) : (
        <form className="flex min-h-0 flex-col gap-3" onSubmit={(event) => { event.preventDefault(); if (name && !problem) setChosen(name) }}>
          <StepBody>
            <p className="text-ui-sm text-text">Keep a ChatGPT login or API key alongside your default. Only you can choose it in New session.</p>
            <LoginName name={name} problem={problem} onChange={setName} />
          </StepBody>
          <div className={dialogFooterClass}>
            <Button type="button" variant="secondary" onClick={closeSignIn}>Cancel</Button>
            <Button type="submit" disabled={!name || !!problem}>Continue</Button>
          </div>
        </form>
      )}
    </>
  )
}
