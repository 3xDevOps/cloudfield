import { type ReactNode, useEffect, useId, useState } from 'react'
import { AddedSwitches, loginAgent, shareReach, SwitchRow, useAgentLogins } from '@/components/agents/agent-logins'
import { DefaultSignIn } from '@/components/agents/sign-in-default'
import { ConsoleDetail, LeaveNote, LoginFacts, NothingAdded, RunningSignIn, signInCommand, type SignInKind, SignInKindChoice, type SignInOutcome, StepBody, useCancelSignIn, useSignInResult } from '@/components/agents/sign-in-parts'
import { SignInTerminal } from '@/components/assistant/sign-in'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, dialogFooterClass } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { ServerText } from '@/components/ui/server-text'
import { Label } from '@/components/ui/label'
import { StepIndicator } from '@/components/ui/step-indicator'
import { api, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import { loginNameProblem, maxLoginNameLength } from '@/lib/login-name'
import { cn } from '@/lib/utils'
import type { Member } from '@/lib/types'
import { useAgentList } from '@/routes/agents/use-agents'
import { sameIdentity, useStore } from '@/store'
import { usePerUseUnsharedServer, useShareChoiceServer } from '@/store/hooks'
import { closeSignIn, type SignInTarget, useSignInDialog } from '@/store/sign-in-dialog'

/** Whose sessions a login on for shares serves; null until account.list answers. */
function useSharedWith(client: Pick<Api, 'accountList'>, enabled: boolean): Member[] | null {
  const [members, setMembers] = useState<Member[] | null>(null)
  useEffect(() => {
    if (!enabled) return
    let live = true
    client.accountList().then((access) => live && setMembers(access.shared_with), () => {})
    return () => { live = false }
  }, [client, enabled])
  return members
}

const ordinals = ['first', 'second', 'third', 'fourth', 'fifth', 'sixth', 'seventh', 'eighth', 'ninth', 'tenth']

/** A place in the login order, 0 first, in words. */
function placeWords(place: number): string {
  return ordinals[place] ?? `number ${place + 1}`
}

/**
 * Where the dialog is. `replaces` is the login a sign-in signs in again, null when it adds one, and undefined while a sign-in
 * reopened by id waits for the list to say which. `console` is whether it runs the Console sign-in, undefined until the list says.
 */
type Phase =
  | { step: 'name'; replaces?: string }
  | { step: 'sign-in'; id: string; name: string; replaces?: string | null; console?: boolean }
  | { step: 'done'; id: string; name: string; replaces: string | null; console?: boolean; outcome: SignInOutcome }

function NameStep({ taken, shareNew, ready, choice, perUseUnshared, offersConsole, kind, onKind, sharedWith, busy, error, onStart }: {
  taken: string[]
  shareNew: boolean
  /** The logins are read, so shareNew is the server's and the name can be checked. */
  ready: boolean
  /** The server takes the choice; without it, it adds a subscription login shared and the switch only says so. */
  choice: boolean
  /** The server adds a Console login unshared; without it, it adds every login shared. */
  perUseUnshared: boolean
  /** The server runs a Console sign-in when asked, so the Name step offers the choice. */
  offersConsole: boolean
  /** The account kind chosen, kept by the dialog across Start again. */
  kind: SignInKind
  onKind: (kind: SignInKind) => void
  sharedWith: Member[] | null
  busy: boolean
  error: string | null
  onStart: (name: string, shared: boolean | undefined, kind: SignInKind) => void
}) {
  const [name, setName] = useState('')
  const [share, setShare] = useState<boolean | null>(null)
  const field = useId()
  const problem = loginNameProblem(name, taken)
  const shared = choice ? share ?? shareNew : true
  return (
    <form className="flex min-h-0 flex-col gap-3 max-md:flex-1" onSubmit={(event) => {
      event.preventDefault()
      if (ready && name && !problem) onStart(name, choice ? shared : undefined, kind)
    }}>
      <StepBody>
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
          onChange={(event) => setName(event.target.value)}
        />
        <p id={`${field}-rule`} className={cn('text-ui-sm', problem ? 'text-state-failed' : 'text-muted')}>{problem ?? <>1 to {maxLoginNameLength} lowercase letters, digits and <Code>-</Code>, starting with a letter or digit</>}</p>
      </div>
      {offersConsole && <SignInKindChoice value={kind} onChange={onKind} use="add" disabled={busy} />}
      <SwitchRow
        label="Use for shares"
        checked={shared}
        disabled={!ready ? 'Reading your logins…'
          : !perUseUnshared ? "This server adds every login, a Console one too, on for shares, and a teammate's session on a Console login is charged per use; turn sharing off on the last step."
            : !choice ? 'This server always adds a subscription login for shares; turn sharing off on the last step.'
              : sharedWith?.length === 0 ? 'Your account is not shared with anyone, so this has no effect until you share it.' : undefined}
        detail={perUseUnshared ? `${shareReach(sharedWith)}. A Console account is added unshared, as it is billed per use.` : `${shareReach(sharedWith)}.`}
        onChange={setShare}
      />
      <p className="text-ui-sm text-text">
        <span className="font-medium">Automatic</span> is on: Cloudfield may move your sessions onto this login when the ones above it run out. Change it on the last step.
      </p>
      {error && (
        <Callout tone="failed" role="alert" title="Sign-in not started">
          <span className="font-code"><ServerText text={error} /></span>
        </Callout>
      )}
      </StepBody>
      <div className={dialogFooterClass}>
        <Button type="button" variant="secondary" disabled={busy} onClick={closeSignIn}>Cancel</Button>
        <Button type="submit" disabled={!ready || busy || !name || problem !== null}>Start sign-in</Button>
      </div>
    </form>
  )
}

/** Adds a Claude Code login, or signs an added one in again, in a sign-in container of its own. */
function AddedSignIn({ target, client }: { target: SignInTarget; client: Api }) {
  const { logins, signIn: listedSignIn, shareNew, addedRefused, error: readError, reload } = useAgentLogins(client, true)
  // A sign-in whose result arrived is over, though the list read before it still names it.
  const [over, setOver] = useState<string | null>(null)
  const signIn = listedSignIn?.login_id === over ? null : listedSignIn
  const [phase, setPhase] = useState<Phase>(() => target.mode === 'add' && target.login
    ? { step: 'sign-in', id: target.login, name: target.name ?? '', replaces: target.replaces, console: target.console }
    : { step: 'name', replaces: target.mode === 'again' ? target.login : undefined })
  const listed = signIn && phase.step !== 'name' && signIn.login_id === phase.id ? signIn : null
  const replaces = phase.step === 'name' ? phase.replaces
    : phase.replaces !== undefined ? phase.replaces ?? undefined : listed?.replaces
  const replacing = replaces ? logins?.find((login) => login.id === replaces) : undefined
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const sharedWith = useSharedWith(client, true)
  // The choice waits for agent.list: only an answer without console_login_command means a server that offers none.
  const { agents, error: agentsError, reload: reloadAgents } = useAgentList(client)
  const claude = agents?.find((agent) => agent.name === loginAgent)
  const offersConsole = !!claude?.console_login_command
  const [addKind, setAddKind] = useState<SignInKind>('subscription')
  const [againKind, setAgainKind] = useState<SignInKind>('subscription')
  const shareChoice = useShareChoiceServer()
  const perUseUnshared = usePerUseUnsharedServer()
  const running = phase.step === 'sign-in' ? phase : null
  const name = running?.name || listed?.name || ''
  const { busy: cancelling, error: cancelError, cancel } = useCancelSignIn(client, loginAgent, closeSignIn)
  // While the intro offers a running sign-in, its end on another device drops the offer.
  const offered = phase.step === 'name' ? signIn?.login_id : undefined
  // Start again after a sign-in ended waits for a list read after the end, so it never acts on a list from before it.
  const [afterEnd, setAfterEnd] = useState<'reading' | 'read' | 'failed'>('reading')
  const readAfterEnd = () => {
    setAfterEnd('reading')
    void reload().then((landed) => setAfterEnd(landed ? 'read' : 'failed'))
  }
  useSignInResult(client, loginAgent, running?.id ?? offered, (outcome) => {
    if (running) {
      setPhase({ step: 'done', id: running.id, name, replaces: replaces ?? null, console: running.console ?? (listed ? !!listed.console : undefined), outcome })
      if ('login' in outcome && !replaces) target.onAdded?.(outcome.login)
      readAfterEnd()
      return
    }
    if (offered) setOver(offered)
    void reload()
  })

  const start = (chosen: string, options: { shared?: boolean; replace?: string }, kind: SignInKind) => {
    const same = sameIdentity()
    const viaConsole = kind === 'console'
    if (!options.replace) setAddKind(kind)
    setBusy(true)
    setError(null)
    client.agentLoginAdd(loginAgent, chosen, viaConsole ? { ...options, console: true } : options).then(
      ({ login_id: id }) => {
        if (!same()) return
        setBusy(false)
        setPhase({ step: 'sign-in', id, name: chosen, replaces: options.replace ?? null, console: viaConsole })
      },
      (err: unknown) => {
        if (!same()) return
        setBusy(false)
        setError(message(err))
        // A refusal because another sign-in runs shows that sign-in once the list names it.
        void reload()
      },
    )
  }
  const named = !replaces
  const steps = named ? ['Name', 'Sign in', 'Done'] : ['Sign in', 'Done']
  const offset = named ? 1 : 0

  if (phase.step === 'done') {
    const { outcome } = phase
    const added = 'login' in outcome
      ? logins?.find((login) => login.id === outcome.login.id) ?? logins?.find((login) => login.id === replacing?.id) ?? outcome.login
      : null
    const place = added && logins ? logins.findIndex((login) => login.id === added.id) : -1
    return (
      <>
        <DialogHeader>
          <DialogTitle>{added ? (replaces ? 'Signed in again:' : 'Added') : (replaces ? 'Not signed in again:' : 'Not added:')} <span className="font-code">{phase.name}</span></DialogTitle>
        </DialogHeader>
        <StepIndicator steps={added ? steps : [...steps.slice(0, -1), replaces ? 'Not signed in' : 'Not added']} current={added ? steps.length : offset + 1} failed={!added} />
        {added ? (
          <>
            <StepBody>
              <Callout tone="done" title={<span role="status"><LoginFacts login={added} /></span>}>
                {place >= 0 && <p className="text-ui-sm text-text">{replaces ? 'Kept' : 'Added'} {placeWords(place)} in your Claude Code login order.</p>}
                <AddedSwitches login={added} sharedWith={sharedWith} client={client} onChanged={reload} />
              </Callout>
            </StepBody>
            <div className={dialogFooterClass}>
              <Button onClick={closeSignIn}>Done</Button>
            </div>
          </>
        ) : 'refused' in outcome && (
          <NothingAdded
            text={outcome.refused}
            onClose={closeSignIn}
            onAgain={afterEnd === 'read' && !addedRefused && (!replaces || logins?.some((login) => login.id === replaces))
              ? () => {
                setError(null)
                if (!replaces && phase.console !== undefined) setAddKind(phase.console ? 'console' : 'subscription')
                setPhase({ step: 'name', replaces: replaces ?? undefined })
              }
              : undefined}
            below={afterEnd === 'failed' && (
              <Callout tone="failed" title="Your logins were not read" actions={<Button size="sm" variant="secondary" onClick={readAfterEnd}>Read logins again</Button>}>
                <span className="font-code">{readError}</span>
              </Callout>
            )}
          />
        )}
      </>
    )
  }

  if (running) {
    // The server leaves out console for a subscription sign-in.
    const viaConsole = running.console ?? (listed ? !!listed.console : undefined)
    const command = claude && viaConsole !== undefined ? signInCommand(claude, viaConsole ? 'console' : 'subscription') : undefined
    return (
      <>
        <DialogHeader>
          <DialogTitle>Sign in to <span className="font-code">{name}</span>{replaces && ' again'}</DialogTitle>
          {command && <DialogDescription>Runs <span className="font-code">{command}</span> in a sandbox of its own.</DialogDescription>}
        </DialogHeader>
        <StepIndicator steps={steps} current={offset} />
        <SignInTerminal
          key={running.id}
          agent={{ name: loginAgent, display_name: 'Claude Code' }}
          socket={() => client.agentLoginSocket(running.id)}
          reattaches
          paste
          grow
          onAttached={() => void reload()}
          className="max-md:flex-1"
          terminalClassName="max-md:min-h-64 max-md:flex-1"
          footer={(_, finishing) => (
            <div className="flex flex-col gap-2">
              {cancelError && <Callout tone="failed" role="alert" title="Not cancelled"><span className="font-code"><ServerText text={cancelError} /></span></Callout>}
              {!finishing && <LeaveNote endsAt={listed?.ends_at} />}
              <div className={dialogFooterClass}>
                <Button variant="secondary" disabled={cancelling || finishing} onClick={() => cancel(running.id)}>{cancelling ? 'Cancelling…' : 'Cancel sign-in'}</Button>
                <Button variant="secondary" onClick={closeSignIn}>Close</Button>
              </div>
            </div>
          )}
        />
      </>
    )
  }

  const startError = error && <Callout tone="failed" role="alert" title="Sign-in not started"><span className="font-code"><ServerText text={error} /></span></Callout>
  if (addedRefused && !readError && !signIn) {
    return (
      <>
        <DialogHeader>
          <DialogTitle>Added logins cannot run on this server</DialogTitle>
        </DialogHeader>
        <StepBody>
          {error !== addedRefused && startError}
          <Callout tone="failed" role="alert"><span className="font-code"><ServerText text={addedRefused} /></span></Callout>
        </StepBody>
        <div className={dialogFooterClass}>
          <Button variant="secondary" onClick={closeSignIn}>Close</Button>
        </div>
      </>
    )
  }
  // The server refuses a sign-in again of another kind than the login's, so a login of known kind is signed in as that kind.
  const replaceKind: SignInKind = replacing?.kind === 'console' ? 'console' : replacing?.kind === 'subscription' ? 'subscription' : againKind
  const title = replacing ? <>Sign in to <span className="font-code">{replacing.name}</span> again</> : named ? 'Add a Claude Code login' : 'Sign in again'
  return (
    <>
      <DialogHeader>
        <DialogTitle>{title}</DialogTitle>
        {(replacing || named) && (
          <DialogDescription>
            {replacing
              ? `Sign in with the same account${replacing.email ? `, ${[replacing.email, replacing.organization_name].filter(Boolean).join(' · ')}` : ''}. The login keeps its name, place and switches, and stays as it is until the sign-in ends.`
              : offersConsole
                ? 'Sign in to another Claude subscription or Anthropic Console account beside your default login.'
                : 'Sign in to another Claude subscription beside your default login.'}
          </DialogDescription>
        )}
      </DialogHeader>
      <StepIndicator steps={steps} current={0} />
      {readError ? (
        <>
          <StepBody>
            {startError}
            <Callout tone="failed" role="alert" title="Your logins were not read">
              <span className="font-code"><ServerText text={readError} /></span>
            </Callout>
          </StepBody>
          <div className={dialogFooterClass}>
            <Button variant="secondary" onClick={closeSignIn}>Cancel</Button>
            <Button onClick={() => void reload()}>Retry</Button>
          </div>
        </>
      ) : signIn ? (
        <StepBody>
          {startError}
          <RunningSignIn signIn={signIn} client={client} agent={loginAgent} onReturn={() => {
            if (!signIn.replaces) setAddKind(signIn.console ? 'console' : 'subscription')
            setPhase({ step: 'sign-in', id: signIn.login_id, name: signIn.name, replaces: signIn.replaces ?? null, console: !!signIn.console })
          }} onCancelled={() => void reload()} />
        </StepBody>
      ) : !agents ? (
        agentsError ? (
          <>
            <StepBody>
              <Callout tone="failed" role="alert" title="Your agents were not read">
                <span className="font-code"><ServerText text={agentsError} /></span>
              </Callout>
            </StepBody>
            <div className={dialogFooterClass}>
              <Button variant="secondary" onClick={closeSignIn}>Cancel</Button>
              <Button onClick={reloadAgents}>Retry</Button>
            </div>
          </>
        ) : <p role="status" className="text-ui-sm text-muted">Reading your agents…</p>
      ) : replacing && replacing.kind === 'console' && !offersConsole ? (
        <>
          <StepBody>
            <Callout tone="failed" role="alert">
              This login signs in with Anthropic Console, and this server cannot run an Anthropic Console sign-in: agent.list gives Claude Code no console_login_command. An admin updates the server with <span className="font-code">cloudfield server update</span>.
            </Callout>
          </StepBody>
          <div className={dialogFooterClass}>
            <Button variant="secondary" onClick={closeSignIn}>Close</Button>
          </div>
        </>
      ) : replacing ? (
        <>
          <StepBody>
            {offersConsole && (replacing.kind === 'console' || replacing.kind === 'subscription'
              ? (
                <div className="flex flex-col gap-1">
                  <p className="text-ui text-text">Signs in with {replaceKind === 'console' ? 'Anthropic Console' : 'a Claude subscription'}, as this login does; to sign in with {replaceKind === 'console' ? 'a Claude subscription' : 'Anthropic Console'}, add a new login.</p>
                  {replaceKind === 'console' && <ConsoleDetail id={`${replacing.id}-console`} use="again" />}
                </div>
              )
              : <SignInKindChoice value={replaceKind} onChange={setAgainKind} use="again" disabled={busy} />)}
            {startError}
          </StepBody>
          <div className={dialogFooterClass}>
            <Button variant="secondary" disabled={busy} onClick={closeSignIn}>Cancel</Button>
            <Button disabled={busy} onClick={() => start(replacing.name, { replace: replacing.id }, offersConsole ? replaceKind : 'subscription')}>Start sign-in</Button>
          </div>
        </>
      ) : replaces && logins ? (
        <>
          <StepBody>
            {startError}
            <Callout tone="failed" role="alert">Login {(replaces === target.login && target.name) || replaces} is no longer in your logins.</Callout>
          </StepBody>
          <div className={dialogFooterClass}>
            <Button variant="secondary" onClick={closeSignIn}>Close</Button>
          </div>
        </>
      ) : named ? (
        <NameStep
          taken={(logins ?? []).map((login) => login.name)}
          shareNew={shareNew}
          ready={logins !== null}
          choice={shareChoice}
          perUseUnshared={perUseUnshared}
          offersConsole={offersConsole}
          kind={addKind}
          onKind={setAddKind}
          sharedWith={sharedWith}
          busy={busy}
          error={error}
          onStart={(chosen, shared, kind) => start(chosen, shared === undefined ? {} : { shared }, offersConsole ? kind : 'subscription')}
        />
      ) : (
        <p role="status" className="text-ui-sm text-muted">Reading your logins…</p>
      )}
    </>
  )
}

/** The one sign-in dialog: any surface opens it with openSignIn. */
export function SignInDialog({ client = api }: { client?: Api }) {
  const target = useSignInDialog((s) => s.target)
  const identity = useStore((s) => s.identityKey)
  if (!target) return null
  const added = target.agent === loginAgent && (target.mode === 'add' || (target.mode === 'again' && !!target.login && target.login !== 'default'))
  return (
    <SignInSheet codex={target.agent === 'codex'} onClose={closeSignIn}>
      {added
        ? <AddedSignIn key={`${identity}:${target.mode}:${target.login ?? ''}`} target={target} client={client} />
        : <DefaultSignIn key={`${identity}:${target.agent}`} target={target} client={client} />}
    </SignInSheet>
  )
}

export function SignInSheet({ children, onClose, codex }: { children: ReactNode; onClose: () => void; codex?: boolean }) {
  return (
    <Dialog open onOpenChange={(open) => { if (!open) onClose() }}>
      <DialogContent
        aria-describedby={undefined}
        className={cn(
          'flex flex-col',
          codex
            ? 'md:max-w-3xl max-md:has-[[data-sign-in-terminal]]:h-[calc(100dvh-var(--keyboard-inset,0px))] max-md:has-[[data-sign-in-terminal]]:max-h-none max-md:has-[[data-sign-in-terminal]]:rounded-none max-md:has-[[data-sign-in-terminal]]:border-0 max-md:has-[[data-sign-in-terminal]]:pt-[calc(1rem+var(--safe-top))]'
            : 'sm:max-w-xl sm:has-[[data-sign-in-terminal]]:max-w-3xl max-md:h-[calc(100dvh-var(--keyboard-inset,0px))] max-md:max-h-none max-md:rounded-none max-md:border-0 max-md:pt-[calc(1rem+var(--safe-top))]',
        )}
      >
        {children}
      </DialogContent>
    </Dialog>
  )
}
