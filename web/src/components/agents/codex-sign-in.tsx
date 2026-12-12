import { useCallback, useId, useRef, useState } from 'react'
import { codexBusy, codexDevice, loginInUse, savedCodexKind, useNamedCodex } from '@/components/agents/codex-login'
import { loginFor } from '@/components/agents/agent-copy'
import { SignInChoices, StepBody } from '@/components/agents/sign-in-parts'
import { Shield, TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { Code } from '@/components/ui/code'
import { dialogFooterClass } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { ApiError, codeMethodNotFound, codeUpgradeRequired } from '@/lib/api'
import { insecurePage } from '@/lib/gateway-binding'
import type { AgentInfo, AgentLogin } from '@/lib/types'
import { useCapability, useCommandName } from '@/store/hooks'

export type CodexMethod = 'device' | 'key'

const choices = [
  { value: 'device', label: 'ChatGPT device code', description: 'Use your ChatGPT plan in a browser.' },
  { value: 'key', label: 'OpenAI API key', description: 'Pay for API usage separately.' },
] as const

// Show only known reasons. An error from a proxy or the login process may echo part of the key.
export function keyLoginFailure(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.status === 426 || err.code === codeMethodNotFound || err.code === codeUpgradeRequired) {
      return 'Update the Cloudfield client and server before trying API key sign-in again.'
    }
    if (err.code === -32003) {
      if (err.message.includes('finish the pending sign-in')) return 'Finish or cancel the pending sign-in on Agents, then try again.'
      if (err.message.includes('is in use by a session or retained sandbox')) return codexBusy
      if (err.message.includes('you already have a Codex login named')) return 'You already have a Codex login with that name. Choose another name.'
      if (err.message.includes('your account is shared')) return 'Cloudfield cannot save the key while your account is shared.'
      return loginInUse(err) ?? 'The Codex login may have changed. Check the current login before replacing it.'
    }
  }
  return 'Check your connection and Codex installation before trying again.'
}

export function CodexSignIn({ agent, named, missingLink, initial = 'device', optionsChanged, onStart, onClose }: {
  agent: AgentInfo
  named?: { name: string; replacing?: AgentLogin }
  missingLink: boolean
  initial?: CodexMethod
  optionsChanged: boolean
  onStart: (key?: string) => void
  onClose: () => void
}) {
  const caps = useCapability()
  const supportsNamed = useNamedCodex()
  const cli = useCommandName()
  const id = useId()
  const input = useRef<HTMLInputElement>(null)
  const bindInput = useCallback((field: HTMLInputElement | null) => {
    input.current = field
    if (field) return () => {
      field.value = ''
      input.current = null
    }
  }, [])
  const [method, setMethod] = useState(initial)
  const [confirmed, setConfirmed] = useState(false)
  const [invalid, setInvalid] = useState(false)
  const [hasValue, setHasValue] = useState(false)
  const kind = savedCodexKind(agent)
  const key = method === 'key'
  const supported = !key || !!agent.api_key_login
  const blocked = key && (insecurePage() ? 'Open Cloudfield over HTTPS or on localhost to enter an API key.' : missingLink && 'Update Cloudfield and reload. This gateway reports no link_key.')
  const device = named ? !!agent.login_command && codexDevice(caps) : caps.hasWS('terminal')
  const here = supported && !blocked && (key ? caps.hasMethod('agent.login.api_key') : device)
  const replace = named ? !!named.replacing : agent.login_found === true
  const ready = here && (!key || hasValue) && (!replace || confirmed)
  return (
    <form className="flex min-h-0 flex-col gap-3" autoComplete="off" onSubmit={(event) => {
      event.preventDefault()
      if (!ready) return
      if (!key) return onStart()
      const field = input.current!
      const value = field.value.trim()
      field.value = ''
      setHasValue(false)
      if (!/^[!-~]{1,4096}$/.test(value)) {
        setInvalid(true)
        field.focus()
        return
      }
      onStart(value)
    }}>
      <StepBody>
        {optionsChanged && method === initial && (
          <Callout tone="needs-you" role="alert">
            Your login or sign-in options changed. {key ? 'No key was sent.' : 'Device sign-in did not start.'}{' '}
            {key && here ? 'Review the options and enter your key again.' : 'Review the options before continuing.'}
          </Callout>
        )}
        {named?.replacing ? <p className="text-ui font-medium">{key ? 'OpenAI API key · billed per use' : 'ChatGPT device code'}</p> : <SignInChoices options={choices} value={method} onChange={(next) => {
          setMethod(next)
          setHasValue(false)
          setInvalid(false)
          setConfirmed(false)
        }} />}
        {key && here && (
          <>
            <div className="flex flex-col gap-1">
              <Label htmlFor={`${id}-key`}>OpenAI API key</Label>
              <Input
                ref={bindInput}
                className="max-w-lg [&::-ms-reveal]:hidden"
                id={`${id}-key`}
                type="password"
                placeholder="Paste your API key"
                autoComplete="new-password"
                autoCapitalize="none"
                spellCheck={false}
                aria-invalid={invalid}
                aria-describedby={id}
                required
                onChange={(event) => { setHasValue(!!event.target.value.trim()); setInvalid(false) }}
                onCopy={(event) => event.preventDefault()}
                onCut={(event) => event.preventDefault()}
                onDragStart={(event) => event.preventDefault()}
              />
              {invalid && <p role="alert" className="text-ui-sm text-state-failed">Enter one key of up to 4096 printable ASCII characters without spaces.</p>}
              <p id={id} className="flex items-start gap-1.5 text-ui-sm text-text">
                <Shield className="size-4 shrink-0 text-state-needs-you" />
                Masked here. {named ? 'Only use this login with trusted code. The session can read the saved key.' : 'Anyone with access to your Cloudfield home can read the saved key.'}
              </p>
            </div>
            {named ? <p className="text-ui-sm text-muted">API usage is billed separately. OpenAI checks the key on use.</p> : <p className="text-ui-sm text-muted">
              Standard and Enhanced use the saved key. For Background <Code>codex exec</Code> sessions, <Code>CODEX_API_KEY</Code> overrides the saved key. Adapters may ignore the variable.
              Verify access with a request using the saved login.
            </p>}
          </>
        )}
        {!key && (named ? (
          <>
            <p className="text-ui-sm text-text">Enable device code login in ChatGPT’s security settings or your ChatGPT workspace’s permissions.</p>
            {here && <p className="text-ui-sm text-muted">Cloudfield runs <Code>{agent.login_command}</Code> in a private sandbox. Open the printed URL and enter the code.</p>}
          </>
        ) : (
          <p className="text-ui-sm text-muted">
            {here && <>Runs <Code>{agent.login_command ?? loginFor(agent)?.command}</Code> in a new Environment terminal tab. </>}
            {loginFor(agent)?.hint}
          </p>
        ))}
        {!supported ? (
          <Callout tone="needs-you">
            <p className="flex items-start gap-2"><TriangleAlert className="size-4 shrink-0" />This server does not offer API key sign-in. Choose ChatGPT device code or ask an admin to update Cloudfield.</p>
          </Callout>
        ) : !here ? (
          <p className="text-ui-sm text-muted">
            {blocked || 'This gateway cannot start this sign-in.'} On your computer, run <Code>{cli} agent login codex{named && ` --as ${named.name}`}{key && ' --with-api-key'}{replace && (named || key) && ' --replace'}</Code>.
          </p>
        ) : replace ? (
          <div className="flex flex-col gap-1">
            <p className="text-ui-sm text-muted">
              {named ? (
                <>This replaces {named.name} only. {key ? 'The new key can change who pays for future requests.' : 'Use the same ChatGPT account.'}</>
              ) : (
                <>
                  This replaces your default Codex login{kind && <> ({kind})</>} across workspaces.{' '}
                  {supportsNamed ? 'To keep both, choose Add private login on Agents.' : 'To keep both, use a separate home or Cloudfield installation.'}
                </>
              )}
            </p>
            <Label className="flex items-center gap-2 py-2">
              <Checkbox checked={confirmed} onCheckedChange={(checked) => setConfirmed(checked === true)} />
              {named ? `Replace ${named.name}` : 'Replace my existing Codex login'}
            </Label>
          </div>
        ) : (
          <p className="text-ui-sm text-muted">{named ? 'Private to you. Choose this login when starting a session.' : 'This becomes your default Codex login across workspaces.'}</p>
        )}
      </StepBody>
      <div className={dialogFooterClass}>
        <Button type="button" variant="secondary" onClick={onClose}>{here ? 'Cancel' : 'Close'}</Button>
        {here && <Button type="submit" disabled={!ready}>{key ? 'Save API key' : 'Start device sign-in'}</Button>}
      </div>
    </form>
  )
}
