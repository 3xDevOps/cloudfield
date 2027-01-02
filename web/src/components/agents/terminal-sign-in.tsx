import { useCallback, useEffect, useRef, useState } from 'react'
import { SetupTerminal, type StopTerminal, typedCommand } from '@/components/agents/setup-terminal'
import { LoginAlternative } from '@/components/agents/sign-in-parts'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { StatusMark } from '@/components/ui/status-dot'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { AgentInfo } from '@/lib/types'

const pollMs = 4000
// A CLI can still be writing after its login file appears, so the terminal closes only once nothing moved in it for this long.
const quietMs = 5000

const signedIn = (agent: AgentInfo) => agent.login_found === true && !agent.login_problem

/**
 * Signs an agent in by running its own command in a terminal under the step. It reads the agent again while the terminal is open and
 * goes on by itself once a login shows; an agent with no login file to look for waits for the person to say so.
 */
export function TerminalSignIn({ agent, name, command: suggested, hint, alternative, client, read, primary, proves, settled, onDone }: {
  agent: AgentInfo
  name: string
  command: string
  hint?: string
  alternative?: string
  client: Api
  /** Reads the agent again and shows what it found. */
  read: () => Promise<AgentInfo>
  primary: boolean
  /** A login that appears means that the person signed in. */
  proves: boolean
  /** The sign-in is over, or the person says none is needed. */
  onDone: () => void
  /** The sign-in step needs nothing more. */
  settled: boolean
}) {
  const own = agent.source === 'member'
  const [command, setCommand] = useState(suggested)
  // `watching` is whether a login appearing would show: not for one that was there before, nor without a login file to look for.
  const [running, setRunning] = useState<{ id: number; command: string; watching: boolean } | null>(null)
  const [ended, setEnded] = useState(false)
  const [found, setFound] = useState(false)
  const [stopping, setStopping] = useState(false)
  const [checking, setChecking] = useState(false)
  const [reopened, setReopened] = useState(false)
  const [result, setResult] = useState<{ text: string; failed?: boolean } | null>(null)
  const stop = useRef<StopTerminal | null>(null)
  const moved = useRef(0)
  const reading = useRef(read)
  reading.current = read
  const done = useRef(onDone)
  done.current = onDone

  const start = () => {
    moved.current = Date.now()
    setEnded(false)
    setFound(false)
    setStopping(false)
    setResult(null)
    setRunning({ id: Date.now(), command: command.trim(), watching: proves && !signedIn(agent) })
  }
  const close = useCallback((over: boolean) => {
    setRunning(null)
    if (!over) return
    setReopened(false)
    done.current()
  }, [])

  const watching = running?.watching === true && !ended && !found
  useEffect(() => {
    if (!watching) return
    let live = true
    const timer = setInterval(() => {
      if (document.hidden) return
      // A read that fails here is tried again; Check now shows its error.
      reading.current().then((next) => live && signedIn(next) && setFound(true), () => {})
    }, pollMs)
    return () => {
      live = false
      clearInterval(timer)
    }
  }, [watching])
  const end = useCallback((over: boolean) => {
    setStopping(true)
    stop.current?.(() => close(over))
  }, [close])
  useEffect(() => {
    if (!found || ended || stopping) return
    const timer = setInterval(() => {
      if (Date.now() - moved.current >= quietMs) end(true)
    }, 500)
    return () => clearInterval(timer)
  }, [found, ended, stopping, end])

  const check = async (after?: 'ended') => {
    setChecking(true)
    try {
      const next = await read()
      if (running?.watching && signedIn(next)) {
        if (after) close(true)
        else setFound(true)
        return
      }
      setResult(next.login_problem
        ? { text: next.login_problem, failed: true }
        : after
          ? running?.watching ? { text: 'ended, but no login was found in your home.', failed: true } : { text: 'ended.' }
          : { text: 'No login found yet.' })
    } catch (err) {
      setResult({ text: message(err), failed: true })
    } finally {
      setChecking(false)
    }
  }

  if (!running && settled && !reopened) {
    return (
      <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
        <p className="text-ui text-text">{signedIn(agent) ? `${name} has a login in your home on the server, for all your workspaces.` : `You said that ${name} is ready.`}</p>
        <Button variant="secondary" onClick={() => setReopened(true)}>{signedIn(agent) ? 'Sign in again' : `Start ${name} again`}</Button>
      </div>
    )
  }
  if (!running) {
    return (
      <form className="flex min-w-0 flex-col gap-3" onSubmit={(event) => {
        event.preventDefault()
        start()
      }}>
        {own ? (
          <>
            <p className="text-ui text-text">Start {name} once and sign in the way it asks. Skip this if it needs no sign-in.</p>
            <FormField label="Command" help="Runs in a terminal that opens here. Change it if signing in has its own command.">
              <Input className="font-code text-ui-sm" required spellCheck={false} autoComplete="off" value={command} onChange={(event) => setCommand(event.target.value)} />
            </FormField>
          </>
        ) : (
          <p className="text-ui text-text">
            Opens a terminal here and runs <Code>{command}</Code> in it. {hint} The login stays in your home on the server, for all your workspaces.
          </p>
        )}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" variant={primary ? 'primary' : 'secondary'} disabled={!command.trim()}>
            {own ? `Start ${name}` : signedIn(agent) ? `Sign in to ${name} again` : `Sign in to ${name}`}
          </Button>
          {own && <Button type="button" variant="secondary" onClick={() => close(true)}>No sign-in needed</Button>}
        </div>
        {alternative && <LoginAlternative text={alternative} />}
      </form>
    )
  }

  const line = `${typedCommand(running.command)}; exit`
  return (
    <SetupTerminal
      key={running.id}
      agent={agent.name}
      name={name}
      kind="login"
      line={line}
      client={client}
      stop={stop}
      onActivity={() => { moved.current = Date.now() }}
      onExit={() => {
        setEnded(true)
        void check('ended')
      }}
      actions={ended ? (
        <>
          {!running.watching && <Button size="sm" onClick={() => close(true)}>I signed in</Button>}
          {own && !running.watching && <Button size="sm" variant="secondary" onClick={() => close(true)}>No sign-in needed</Button>}
          <Button size="sm" variant={running.watching ? 'primary' : 'secondary'} onClick={start}>Try again</Button>
          <Button size="sm" variant="secondary" onClick={() => close(false)}>{own ? 'Change the command' : 'Close'}</Button>
        </>
      ) : (
        <>
          {running.watching
            ? !found && <Button size="sm" variant="secondary" busy={checking} disabled={stopping} onClick={() => void check()}>Check now</Button>
            : <Button size="sm" disabled={stopping} onClick={() => end(true)}>I signed in</Button>}
          <Button size="sm" variant="secondary" busy={stopping} onClick={() => end(found)}>{found ? 'Close terminal' : 'Cancel'}</Button>
        </>
      )}
    >
      <div className="flex min-w-0 flex-col gap-1">
        {hint && <p className="text-ui text-text">{hint}</p>}
        {result?.failed ? (
          <Callout tone="failed" role="alert" title={ended ? <span className="font-code">{running.command}</span> : undefined}><span className="break-words">{result.text}</span></Callout>
        ) : (
          <p role="status" className="flex items-center gap-2 text-ui-sm text-muted">
            {found
              ? <><StatusMark tone="done" />Login found. The terminal closes once {name} is quiet for 5 seconds.</>
              : ended
                ? <span><Code>{running.command}</Code> ended. If you signed in, go on.{own && ' If signing in has its own command, change it.'}</span>
                : running.watching
                  ? <><Spinner />{result ? `${result.text} ` : ''}Waiting for your login. The next step opens by itself once it is saved.</>
                  : <>Finish in the terminal, then choose I signed in.</>}
          </p>
        )}
      </div>
    </SetupTerminal>
  )
}
