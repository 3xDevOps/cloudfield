import { useId, useState } from 'react'
import { automaticWords, kindWords, loginAgent, LoginPerUseBadge, names, perUsePayer, shareWords, SwitchRow, useLoginControls } from '@/components/agents/agent-logins'
import { SignInTerminal } from '@/components/assistant/sign-in'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import type { Api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { message } from '@/lib/format'
import type { AgentLogin, Member } from '@/lib/types'
import { sameIdentity } from '@/store'
import { useHeaderPrimary, usePerUseUnsharedServer } from '@/store/hooks'
import type { LoginSignIn, LoginSignInOutcome } from '@/store/login-sign-in'

// The server refuses a second sign-in while one runs, naming it; its terminal reattaches until it ends.
const runningSignIn = /the sign-in of login "([^"]+)" \((lgn-[^)\s]+)\) is still running/

/** The server's AgentLoginSignInTimeout, counted from the sign-in's container start, a little before its terminal first opens. */
const signInRunsMs = 15 * 60_000

function LeaveNote({ opened }: { opened?: number }) {
  useClock()
  const minutes = opened === undefined ? undefined : Math.max(1, Math.ceil((opened + signInRunsMs - Date.now()) / 60_000))
  return (
    <>
      If you leave this page, the sign-in keeps running {minutes === undefined ? 'until about 15 minutes after it started' : `for about ${minutes} more minute${minutes === 1 ? '' : 's'}`}, and{' '}
      <strong className="font-medium">Add login</strong> offers <strong className="font-medium">Return to the sign-in</strong> for it; after a reload, once{' '}
      <strong className="font-medium">Start sign-in</strong> is refused because it is still running.
    </>
  )
}

/** The added login's two switches, each saying what it does for this login, live as on its row. */
function AddedSwitches({ login, sharedWith, client, onChanged }: {
  login: AgentLogin
  sharedWith: Member[] | null
  client: Pick<Api, 'agentLoginAutomatic' | 'agentLoginShare'>
  onChanged: () => Promise<unknown>
}) {
  const { pending, error, act } = useLoginControls(onChanged)
  return (
    <div className="flex flex-col gap-2 pt-1">
      <SwitchRow
        label="Automatic"
        detail={automaticWords(login) ?? 'Sessions can move here when the automatic logins above it run out.'}
        checked={login.automatic}
        pending={`automatic:${login.id}` in pending}
        onChange={(on) => act(`automatic:${login.id}`, '', client.agentLoginAutomatic(loginAgent, login.id, on))}
      />
      <SwitchRow
        label="Use for shares"
        detail={
          !login.automatic ? 'No new teammate session starts or moves onto it while Automatic is off; one already on it keeps running.'
            : login.per_use && !login.shared ? (sharedWith?.length
              ? `Off, because sessions of ${names(sharedWith)} here would be charged per use to ${perUsePayer(login)}. Turn it on to let them run here.`
              : `Off, because a teammate's session here would be charged per use to ${perUsePayer(login)}. Turn it on to let sessions of teammates you share your account with run here.`)
              : shareWords(login, sharedWith)
        }
        checked={login.shared}
        pending={`shared:${login.id}` in pending}
        onChange={(on) => act(`shared:${login.id}`, '', client.agentLoginShare(loginAgent, login.id, on))}
      />
      {error && <p role="alert" className="font-code text-ui-sm break-words text-state-failed">{error}</p>}
    </div>
  )
}

/**
 * Names a new Claude Code login, runs its sign-in in a terminal of its own and shows what the server made of it.
 * `running` is the sign-in the page knows is still running, which `resume` opens at once; the page waits on its result and passes it as `ended`.
 * `logins` is the page's read of the list, which shows the added login's switches as the server keeps them once `onChanged` reads it again.
 */
export function AddLogin({ client, sharedWith, logins, onChanged, running, ended, resume, onRunning, onOpened, onClose }: {
  client: Pick<Api, 'agentLoginAdd' | 'agentLoginSocket' | 'agentLoginAutomatic' | 'agentLoginShare'>
  /** Whom the account is shared with; null until read. */
  sharedWith: Member[] | null
  logins: AgentLogin[] | null
  onChanged: () => Promise<unknown>
  running: LoginSignIn | null
  ended: { id: string; outcome: LoginSignInOutcome } | null
  resume?: boolean
  onRunning: (signIn: LoginSignIn) => void
  /** The terminal of a sign-in this panel started opened for the first time. */
  onOpened: (id: string) => void
  onClose: () => void
}) {
  const perUseUnshared = usePerUseUnsharedServer()
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [signIn, setSignIn] = useState<(LoginSignIn & { fresh?: boolean }) | null>(resume ? running : null)
  const field = useId()
  useHeaderPrimary(true)

  const open = (next: LoginSignIn) => {
    setError(null)
    setSignIn(next)
  }

  const named = error ? runningSignIn.exec(error) : null
  // A refusal naming a sign-in that has since ended no longer blocks.
  const refusedBy = named && ended?.id !== named[2] ? { id: named[2], name: named[1] } : null
  const blocking = refusedBy ?? running

  if (signIn) {
    const outcome = ended?.id === signIn.id ? ended.outcome : null
    const added = outcome && 'login' in outcome ? logins?.find((login) => login.id === outcome.login.id) ?? outcome.login : null
    // Known once the list is read again: the server puts a subscription before the first login billed per use, and one billed per use last.
    const place = added && logins ? logins.findIndex((login) => login.id === added.id) : -1
    const perUseAbove = logins && place > 0 ? logins.slice(0, place).filter((login) => login.per_use && login.automatic).map((login) => login.name) : []
    return (
      <div className="flex flex-col gap-3">
        <h2 className="text-title">{added ? 'Added' : 'Sign in to'} <span className="font-code">{signIn.name}</span></h2>
        {outcome && (added ? (
          <Callout
            tone="done"
            className="max-w-xl"
            title={
              <span role="status" className="flex flex-wrap items-center gap-x-2 gap-y-1">
                {[kindWords(added), added.email, added.organization_name].filter(Boolean).join(' · ')}
                <LoginPerUseBadge login={added} />
              </span>
            }
          >
            {place >= 0 && (
              <p className="text-ui-sm text-text">
                Added as number {place + 1} in your order
                {perUseAbove.length > 0 && `, after ${perUseAbove.join(', ')}, billed per use`}.
              </p>
            )}
            <AddedSwitches login={added} sharedWith={sharedWith} client={client} onChanged={onChanged} />
          </Callout>
        ) : 'refused' in outcome && (
          <Callout tone="failed" role="alert" title={`Login ${signIn.name} was not added`} actions={<Button size="sm" variant="secondary" onClick={() => setSignIn(null)}>Start again</Button>}>
            <span className="font-code">{outcome.refused}</span>
          </Callout>
        ))}
        <SignInTerminal
          key={signIn.id}
          agent={{ name: loginAgent, display_name: 'Claude Code' }}
          socket={() => client.agentLoginSocket(signIn.id)}
          reattaches
          onAttached={signIn.fresh ? () => onOpened(signIn.id) : undefined}
          onDone={onClose}
          ended={outcome !== null}
          cancel={outcome ? undefined : { onCancel: onClose, note: <LeaveNote opened={running?.id === signIn.id ? running.opened : undefined} /> }}
        >
          {!added && <>Sign in with the account for <span className="font-code">{signIn.name}</span>. The sign-in runs <span className="font-code">claude auth login</span> in a container of its own; your other logins are not touched.</>}
        </SignInTerminal>
      </div>
    )
  }

  if (blocking) {
    return (
      <section aria-label="Add a Claude Code login" className="flex max-w-xl flex-col gap-3">
        <h2 className="text-title">Add a Claude Code login</h2>
        <Callout
          tone="neutral"
          role="status"
          title={<>Sign-in for <span className="font-code">{blocking.name}</span> is still running</>}
          actions={
            <>
              <Button size="sm" onClick={() => open(blocking)}>Return to the sign-in</Button>
              <Button size="sm" variant="ghost" onClick={onClose}>Close</Button>
            </>
          }
        >
          {refusedBy ? <span className="font-code">{error}</span> : 'Finish or cancel it before you add another login.'}
        </Callout>
      </section>
    )
  }

  return (
    <form
      aria-label="Add a Claude Code login"
      className="flex max-w-xl flex-col gap-3"
      onSubmit={(event) => {
        event.preventDefault()
        const chosen = name.trim()
        const same = sameIdentity()
        setBusy(true)
        setError(null)
        client.agentLoginAdd(loginAgent, chosen).then(
          ({ login_id: id }) => {
            if (!same()) return
            setBusy(false)
            onRunning({ id, name: chosen })
            setSignIn({ id, name: chosen, fresh: true })
          },
          (err: unknown) => {
            if (!same()) return
            setBusy(false)
            const refusal = message(err)
            const found = runningSignIn.exec(refusal)
            if (found) onRunning({ id: found[2], name: found[1] })
            setError(refusal)
          },
        )
      }}
    >
      <h2 className="text-title">Add a Claude Code login</h2>
      <p className="text-ui text-muted">
        Sign in to another Claude subscription or a Console account beside your default login.
        An API key is not added here: keep it as your default login or as a workspace secret with <span className="font-code">cloudfield workspace env set --secret ANTHROPIC_API_KEY</span>.
      </p>
      <div className="flex flex-col gap-1">
        <Label htmlFor={field}>Name</Label>
        <Input id={field} value={name} autoFocus autoComplete="off" spellCheck={false} placeholder="e.g. team-max" className="max-w-xs" onChange={(event) => setName(event.target.value)} />
        <p className="text-ui-sm text-muted">Lowercase letters, digits and <span className="font-code">-</span>, up to 32 characters.</p>
      </div>
      <p className="text-ui-sm text-text">
        {perUseUnshared ? <>
          <span className="font-medium">Automatic</span> starts on, so Cloudfield may start or move your sessions onto it.{' '}
          <span className="font-medium">Use for shares</span> lets {sharedWith?.length ? `sessions of ${names(sharedWith)}` : 'sessions of teammates you share your account with'} run
          on it; it starts on for a subscription and off for a Console account, which charges your organisation per use. Change
          either on the next screen.
        </> : <>
        Automatic and Use for shares both start on: Cloudfield may start or move your sessions onto it, and
        {sharedWith?.length ? ` sessions of ${names(sharedWith)} can run on it too.` : ' teammates you share your account with can use it too.'} If
        you sign in to a Console account, its organisation is charged per use for those sessions, yours and theirs. You can
        turn either off on the next screen as soon as the login is added.
        </>}
      </p>
      {error && (
        <Callout tone="failed" role="alert" title="Sign-in not started">
          <span className="font-code">{error}</span>
        </Callout>
      )}
      <div className="flex gap-2">
        <Button type="submit" disabled={busy || !name.trim()}>Start sign-in</Button>
        <Button type="button" variant="ghost" disabled={busy} onClick={onClose}>Cancel</Button>
      </div>
    </form>
  )
}
