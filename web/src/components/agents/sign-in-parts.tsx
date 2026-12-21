import { RadioGroup as RadioGroupPrimitive } from 'radix-ui'
import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { kindWords, LoginPerUseBadge } from '@/components/agents/agent-logins'
import { SignInTerminal } from '@/components/assistant/sign-in'
import { Code, CodeBlock } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { Input } from '@/components/ui/input'
import { maxLoginNameLength } from '@/lib/login-name'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Label } from '@/components/ui/label'
import { ServerText } from '@/components/ui/server-text'
import { DialogHeader, DialogTitle, dialogFooterClass } from '@/components/ui/dialog'
import { ApiError, type Api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { message } from '@/lib/format'
import type { AgentInfo, AgentLogin, AgentLoginSignIn } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { sameIdentity } from '@/store'
import { useCommandName } from '@/store/hooks'
import { closeSignIn, type SignInTarget } from '@/store/sign-in-dialog'
import { unanswered } from '@/store/optimistic'

export type SignInOutcome = { login: AgentLogin } | { refused: string }

const rewaitMs = 1000

/**
 * Waits on agent.login.result for sign-in `id` until the server says how it ended, then calls `onEnded` once.
 * A wait the server did not answer (the gateway's bound, a dropped hop, a proxy's 502 or 504 with no protocol code, a failed fetch)
 * is not an outcome: it waits again.
 */
export function useSignInResult(client: Pick<Api, 'agentLoginResult'>, agent: string, id: string | undefined, onEnded: (outcome: SignInOutcome) => void) {
  const ended = useRef(onEnded)
  ended.current = onEnded
  useEffect(() => {
    if (!id) return
    const abort = new AbortController()
    const same = sameIdentity()
    let timer: ReturnType<typeof setTimeout> | undefined
    const end = (outcome: SignInOutcome) => {
      if (!abort.signal.aborted && same()) ended.current(outcome)
    }
    const wait = () => {
      client.agentLoginResult(agent, id, abort.signal).then(
        (login) => end({ login }),
        (err: unknown) => {
          if (abort.signal.aborted) return
          if (err instanceof ApiError && err.code !== undefined && !unanswered(err)) end({ refused: message(err) })
          else timer = setTimeout(wait, rewaitMs)
        },
      )
    }
    wait()
    return () => {
      abort.abort()
      clearTimeout(timer)
    }
  }, [client, agent, id])
}

/** Minutes until the server stops a sign-in, at least one while it runs. */
export function useMinutesLeft(endsAt: string | undefined): number | undefined {
  useClock()
  if (!endsAt) return undefined
  return Math.max(1, Math.ceil((Date.parse(endsAt) - Date.now()) / 60_000))
}

/** The time a running sign-in has left, as the dialog and the Agents page both say it. */
export function endsWords(minutes: number): string {
  return `If you do not finish, it stops in about ${minutes} minute${minutes === 1 ? '' : 's'} and adds nothing.`
}

/** What leaving a running sign-in does, and the time it has left. */
export function LeaveNote({ endsAt }: { endsAt?: string }) {
  const minutes = useMinutesLeft(endsAt)
  return (
    <p className="text-ui-sm text-muted">
      Close keeps it running.{minutes !== undefined && ` ${endsWords(minutes)}`}
    </p>
  )
}

/** A dialog step's body: on a phone sheet it scrolls, so the actions after it stay at the bottom. */
export function StepBody({ children, className }: { children: ReactNode; className?: string }) {
  // The inline margin and padding hold a coarse pointer's hit area (coarseHitArea, 14px) beside the edge, which would otherwise scroll the body sideways.
  return <div className={cn('flex min-h-0 flex-col gap-3 max-md:-mx-3.5 max-md:flex-1 max-md:overflow-y-auto max-md:px-3.5', className)}>{children}</div>
}

/** Cancels a running sign-in on the server, showing its refusal verbatim. */
export function useCancelSignIn(client: Pick<Api, 'agentLoginCancel'>, agent: string, onCancelled: () => void) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const cancel = (id: string) => {
    setBusy(true)
    setError(null)
    client.agentLoginCancel(agent, id).then(
      () => {
        setBusy(false)
        onCancelled()
      },
      (err: unknown) => {
        setBusy(false)
        setError(message(err))
      },
    )
  }
  return { busy, error, cancel }
}

/** "Sign-in for <name> is still running", with Return and Cancel sign-in. */
export function RunningSignIn({ signIn, client, agent, onReturn, onCancelled, className }: {
  signIn: AgentLoginSignIn
  client: Pick<Api, 'agentLoginCancel'>
  agent: string
  onReturn: () => void
  onCancelled: () => void
  className?: string
}) {
  const minutes = useMinutesLeft(signIn.ends_at)
  const { busy, error, cancel } = useCancelSignIn(client, agent, onCancelled)
  return (
    <Callout
      tone="neutral"
      role="status"
      className={className}
      title={<span className="text-text">Sign-in{signIn.replaces && ' again'} for <span className="font-code">{signIn.name}</span> is still running</span>}
      actions={
        <>
          <Button size="sm" onClick={onReturn}>Return to the sign-in</Button>
          <Button size="sm" variant="secondary" disabled={busy} onClick={() => cancel(signIn.login_id)}>{busy ? 'Cancelling…' : 'Cancel sign-in'}</Button>
        </>
      }
    >
      {minutes !== undefined && <p className="text-ui-sm text-muted">{endsWords(minutes)}</p>}
      {error && <p role="alert" className="font-code text-ui-sm break-words text-state-failed"><ServerText text={error} /></p>}
    </Callout>
  )
}

/** What the server read of a login: kind and plan, email and organisation. */
export function LoginFacts({ login }: { login: AgentLogin }) {
  return (
    <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
      {[kindWords(login), login.email, login.organization_name].filter(Boolean).join(' · ')}
      <LoginPerUseBadge login={login} />
    </span>
  )
}

/** A sign-in that ended without adding anything: the server's words, verbatim. */
/** A sign-in that added nothing, in the server's words. Start again shows only with `onAgain`, where trying again can succeed. */
export function NothingAdded({ text, onAgain, onClose, below }: { text: string; onAgain?: () => void; onClose: () => void; below?: ReactNode }) {
  return (
    <>
      <StepBody>
        <Callout tone="failed" role="alert" title={below ? 'Sign-in result' : undefined}>
          <span className="font-code"><ServerText text={text} /></span>
        </Callout>
        {below}
      </StepBody>
      <div className={dialogFooterClass}>
        <Button variant="secondary" onClick={onClose}>Close</Button>
        {onAgain && <Button onClick={onAgain}>Start again</Button>}
      </div>
    </>
  )
}

type ElsewhereSignIn = Pick<AgentInfo, 'name' | 'sign_in_sandbox' | 'sign_in_refused'>

/** Whether the server keeps `agent`'s default sign-in out of the dashboard: it runs in a sandbox the CLI starts, or nowhere. */
export function signsInElsewhere(agent: ElsewhereSignIn): boolean {
  return !!(agent.sign_in_refused || agent.sign_in_sandbox)
}

/** What stands in for a default sign-in where signsInElsewhere: the server's refusal verbatim, else the command that signs in, on a line of its own. */
export function SignInElsewhere({ agent }: { agent: ElsewhereSignIn }) {
  const cli = useCommandName()
  const source = useRef<HTMLPreElement>(null)
  if (agent.sign_in_refused) {
    return <Callout tone="needs-you" role="alert"><ServerText text={agent.sign_in_refused} /></Callout>
  }
  const command = `${cli} agent login ${agent.name}`
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <p>Run this command in your terminal to sign in.</p>
      <div className="flex min-w-0 items-center gap-1">
        <CodeBlock ref={source} aria-label="Sign-in command" className="min-w-0 flex-1 p-2 select-all">{command}</CodeBlock>
        <CopyButton text={command} label="Copy sign-in command" source={source} />
      </div>
    </div>
  )
}

/**
 * Whether the dialog is on a sign-in of the default login: the one it was opened to return to, or the member's running one.
 * The CLI started it in a sandbox of its own, so the dashboard neither returns to it nor starts another beside it.
 */
export function defaultSignInRuns(target: Pick<SignInTarget, 'replaces'>, listed: Pick<AgentLoginSignIn, 'replaces'> | null): boolean {
  return target.replaces === 'default' || listed?.replaces === 'default'
}

/** The dialog in place of a named sign-in where defaultSignInRuns. */
export function DefaultSignInRuns({ agent, name }: { agent: string; name: string }) {
  return (
    <>
      <DialogHeader><DialogTitle>Sign in to {name}</DialogTitle></DialogHeader>
      <SignInElsewhere agent={{ name: agent, sign_in_sandbox: true }} />
      <div className={dialogFooterClass}><Button variant="secondary" onClick={closeSignIn}>Close</Button></div>
    </>
  )
}

export function LoginAlternative({ text }: { text: string }) {
  return (
    <p className="text-ui-sm break-words text-muted">
      <span className="font-medium text-text">Environment alternative</span> · {text} Set the variable on the server or as a workspace secret. Anyone who can start or message a session there can read the secret.
    </p>
  )
}

/** Which account a Claude Code sign-in signs in to. */
export type SignInKind = 'subscription' | 'console'

const signInKinds: { value: SignInKind; label: string; description: string }[] = [
  { value: 'subscription', label: 'Claude subscription', description: 'Pro, Max, Ultra, Team or Enterprise, signed in at claude.ai' },
  { value: 'console', label: 'Anthropic Console', description: 'API usage billing' },
]

/** The sign-in command `agent` runs for `kind`. */
export function signInCommand(agent: Pick<AgentInfo, 'login_command' | 'console_login_command'>, kind: SignInKind): string | undefined {
  return kind === 'console' ? agent.console_login_command : agent.login_command
}

const optionName = (text: string) => <span className="font-medium text-text">{text}</span>

/** Which login a Console sign-in signs in: one it adds, an added one it signs in again, or the default login. */
export type ConsoleUse = 'add' | 'again' | 'default'

/** What Claude Code may ask after the Console sign-in starts, and what a saved API key leads to for `use`. */
export function ConsoleDetail({ id, use }: { id: string; use: ConsoleUse }) {
  return (
    <p id={id} className="text-ui-sm text-muted">
      If Claude Code asks how to sign in, choose {optionName('Sign in with your Console account')}, which creates no API key.{' '}
      {use === 'add'
        ? <>A sign-in that saves an API key instead, as {optionName('Create an API key')} does, adds nothing: Cloudfield does not keep an added login holding an API key.</>
        : use === 'again'
          ? <>A sign-in that saves an API key instead, as {optionName('Create an API key')} does, replaces nothing: this login stays as it was.</>
          : <>A sign-in that saves an API key instead, as {optionName('Create an API key')} does, keeps that key as your default login, in Claude Code&apos;s configuration in your home. Either way the API bills each request.</>}
    </p>
  )
}

/**
 * Claude subscription or Anthropic Console, chosen before the sign-in starts; `value` null shows neither checked. With the Console
 * chosen, ConsoleDetail says what Claude Code may ask next for `use`.
 */
export function SignInKindChoice({ value, onChange, use, disabled = false }: { value: SignInKind | null; onChange: (kind: SignInKind) => void; use: ConsoleUse; disabled?: boolean }) {
  const id = useId()
  return (
    <SignInChoices options={signInKinds} value={value} onChange={onChange} disabled={disabled} describedBy={value === 'console' ? id : undefined}>
      {value === 'console' && <ConsoleDetail id={id} use={use} />}
    </SignInChoices>
  )
}

export function SignInChoices<T extends string>({ options, value, onChange, disabled, describedBy, children }: {
  options: readonly { value: T; label: string; description: string }[]
  value: T | null
  onChange: (kind: T) => void
  disabled?: boolean
  describedBy?: string
  children?: ReactNode
}) {
  const id = useId()
  return (
    <div className="flex flex-col gap-1">
      <Label asChild>
        <p id={`${id}-label`}>Sign in with</p>
      </Label>
      <RadioGroupPrimitive.Root
        aria-labelledby={`${id}-label`}
        aria-describedby={describedBy}
        value={value ?? ''}
        onValueChange={(next) => onChange(next as T)}
        disabled={disabled}
        className="grid gap-2 sm:grid-cols-2"
      >
        {options.map((kind) => (
          <RadioGroupPrimitive.Item
            key={kind.value}
            value={kind.value}
            aria-labelledby={`${id}-${kind.value}`}
            aria-describedby={`${id}-${kind.value}-description`}
            className={cn(
              focusRingInset,
              'group flex min-w-0 cursor-pointer items-start gap-2 rounded-control border border-seam px-3 py-2 text-left transition-colors duration-100 motion-reduce:transition-none',
              'hover:enabled:bg-hover data-[state=checked]:border-accent data-[state=checked]:bg-accent-soft',
              'disabled:cursor-not-allowed disabled:opacity-50',
            )}
          >
            <span className="mt-0.5 grid size-4 shrink-0 place-items-center rounded-full border border-control bg-canvas group-data-[state=checked]:border-accent group-disabled:border-seam">
              <span className="size-2 rounded-full bg-accent opacity-0 group-data-[state=checked]:opacity-100" />
            </span>
            <span className="flex min-w-0 flex-col gap-0.5">
              <span id={`${id}-${kind.value}`} className="text-ui font-medium text-text">{kind.label}</span>
              <span id={`${id}-${kind.value}-description`} className="text-ui-sm text-muted">{kind.description}</span>
            </span>
          </RadioGroupPrimitive.Item>
        ))}
      </RadioGroupPrimitive.Root>
      {children}
    </div>
  )
}

export function LoginName({ name, problem, onChange }: { name: string; problem: string | null; onChange: (name: string) => void }) {
  const field = useId()
  return (
    <div className="flex flex-col gap-1">
      <Label htmlFor={field}>Name</Label>
      <Input
        id={field}
        value={name}
        autoFocus
        autoComplete="off"
        spellCheck={false}
        aria-invalid={problem ? true : undefined}
        aria-describedby={`${field}-rule`}
        className="aria-[invalid=true]:focus-visible:outline-state-failed"
        onChange={(event) => onChange(event.target.value)}
      />
      <p id={`${field}-rule`} className={cn('text-ui-sm', problem ? 'text-state-failed' : 'text-muted')}>{problem ?? <>1 to {maxLoginNameLength} lowercase letters, digits and <Code>-</Code>, starting with a letter or digit</>}</p>
    </div>
  )
}

export function AddedTerminal({ client, agent, id, endsAt, onAttached, onClose }: {
  client: Api
  agent: string
  id: string
  endsAt?: string
  onAttached: () => void
  onClose: () => void
}) {
  const { busy: cancelling, error: cancelError, cancel } = useCancelSignIn(client, agent, onClose)
  return (
    <SignInTerminal
      key={id}
      agent={{ name: agent, display_name: agent === 'codex' ? 'Codex' : 'Claude Code' }}
      socket={() => client.agentLoginSocket(id)}
      reattaches
      paste={agent === 'claude'}
      grow
      onAttached={onAttached}
      className="max-md:flex-1"
      terminalClassName="max-md:min-h-64 max-md:flex-1"
      footer={(_, finishing) => (
        <div className="flex flex-col gap-2">
          {cancelError && <Callout tone="failed" role="alert" title="Not cancelled"><span className="font-code"><ServerText text={cancelError} /></span></Callout>}
          {!finishing && <LeaveNote endsAt={endsAt} />}
          <div className={dialogFooterClass}>
            <Button variant="secondary" disabled={cancelling || finishing} onClick={() => cancel(id)}>{cancelling ? 'Cancelling…' : 'Cancel sign-in'}</Button>
            <Button variant="secondary" onClick={onClose}>Close</Button>
          </div>
        </div>
      )}
    />
  )
}
