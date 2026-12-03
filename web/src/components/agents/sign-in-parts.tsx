import { type ReactNode, useEffect, useRef, useState } from 'react'
import { kindWords, LoginPerUseBadge } from '@/components/agents/agent-logins'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { dialogFooterClass } from '@/components/ui/dialog'
import { ApiError, type Api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { message } from '@/lib/format'
import type { AgentLogin, AgentLoginSignIn } from '@/lib/types'
import { sameIdentity } from '@/store'
import { unanswered } from '@/store/optimistic'

export type SignInOutcome = { login: AgentLogin } | { refused: string }

const rewaitMs = 1000

/**
 * Waits on agent.login.result for sign-in `id` until the server says how it ended, then calls `onEnded` once.
 * A wait the server did not answer (the gateway's bound, a dropped hop, a failed fetch) is not an outcome: it waits again.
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
          if (err instanceof ApiError && !unanswered(err)) end({ refused: message(err) })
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

export function minutesWords(minutes: number): string {
  return `${minutes} minute${minutes === 1 ? '' : 's'}`
}

/** What leaving a running sign-in does, and what its end does. */
export function LeaveNote({ endsAt, where }: { endsAt?: string; where: ReactNode }) {
  const minutes = useMinutesLeft(endsAt)
  return (
    <p className="text-ui-sm text-muted">
      Closing this leaves the sign-in running; {where}.
      {minutes !== undefined && ` In about ${minutesWords(minutes)} it is stopped and nothing is added.`}
    </p>
  )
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
      title={<>Sign-in for <span className="font-code">{signIn.name}</span> is still running</>}
      actions={
        <>
          <Button size="sm" onClick={onReturn}>Return to the sign-in</Button>
          <Button size="sm" variant="secondary" disabled={busy} onClick={() => cancel(signIn.login_id)}>{busy ? 'Cancelling…' : 'Cancel sign-in'}</Button>
        </>
      }
    >
      {minutes !== undefined && <p>It ends by itself in about {minutesWords(minutes)}, and then nothing is added.</p>}
      {error && <p role="alert" className="font-code text-ui-sm break-words text-state-failed">{error}</p>}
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
export function NothingAdded({ title = 'Nothing was added', text, onAgain, onClose }: { title?: string; text: string; onAgain: () => void; onClose: () => void }) {
  return (
    <>
      <Callout tone="failed" role="alert" title={title}>
        <span className="font-code">{text}</span>
      </Callout>
      <div className={dialogFooterClass}>
        <Button variant="secondary" onClick={onClose}>Close</Button>
        <Button onClick={onAgain}>Start again</Button>
      </div>
    </>
  )
}
