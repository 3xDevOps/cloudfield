import { type ReactNode, type RefObject, useEffect, useImperativeHandle, useRef, useState } from 'react'
import { type SignInInput, SignInTerminal } from '@/components/assistant/sign-in'
import { Button } from '@/components/ui/button'
import type { Api } from '@/lib/api'
import { prefersReducedMotion } from '@/lib/hooks'

/** A fresh Environment terminal tab, named as the CLI names its own (terminal tab names are 1 to 32 of a-z, 0-9 and -). */
export function freshTab(kind: 'login' | 'install', agent: string): string {
  const suffix = Array.from(crypto.getRandomValues(new Uint8Array(6)), (byte) => 'abcdefghijklmnopqrstuvwxyz0123456789'[byte % 36]).join('')
  return `${kind}-${agent.toLowerCase().replace(/[^a-z0-9-]+/g, '-')}`.slice(0, 25) + `-${suffix}`
}

/**
 * `command` as it can be typed at a shell's prompt and run unchanged. There a tab completes a word, a ! recalls a command and other
 * control characters edit the line, so a command that holds one is quoted on one line.
 */
export function typedCommand(command: string): string {
  // eslint-disable-next-line no-control-regex
  if (!/[\x00-\x1f\x7f#!]/.test(command)) return command
  const quoted = command.replaceAll('\r', '').replaceAll('\\', '\\\\').replaceAll('\n', '\\n').replaceAll('\t', '\\t')
    // eslint-disable-next-line no-control-regex
    .replace(/[\x00-\x1f\x7f'!]/g, (char) => `\\x${char.charCodeAt(0).toString(16).padStart(2, '0')}`)
  return `eval $'${quoted}'`
}

// Full-screen agents quit on the second of two quick Ctrl-Cs, and omp's setup screen takes a pair of its own. What is then at an empty
// prompt, the shell or an agent that stayed, ends on Ctrl-D, which no agent takes for a message.
const endShell = '\x15\x04'
const stopKeys: [number, string][] = [[300, '\x03'], [1000, '\x03'], [1300, '\x03'], [2000, endShell]]
// One that ignores all of it keeps its tab, and the steps go on without it.
const stopWithinMs = 4000

/**
 * Ends what runs in a setup terminal, then calls `stopped`. With `letFinish` only the shell ends: now at its prompt, or else once
 * its command is done.
 */
export type StopTerminal = (stopped: () => void, letFinish?: boolean) => void

/**
 * Runs `line` in a fresh Environment terminal tab under the step that asked for it, scrolled into view. The tab's shell closes with
 * the line where the line ends in an `exit`; `stop` ends what
 * runs in it, then calls back instead of `onExit`.
 */
export function SetupTerminal({ agent, name, kind, line, client, stop, onExit, onActivity, children, actions }: {
  agent: string
  name: string
  kind: 'login' | 'install'
  line: string
  client: Api
  stop: RefObject<StopTerminal | null>
  onExit: () => void
  onActivity?: () => void
  /** Shown over the terminal. */
  children?: ReactNode
  actions: ReactNode
}) {
  const [tab] = useState(() => freshTab(kind, agent))
  const [attempt, setAttempt] = useState(0)
  const [exited, setExited] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  const input = useRef<SignInInput | null>(null)
  const timers = useRef<ReturnType<typeof setTimeout>[]>([])
  const stopped = useRef<(() => void) | null>(null)
  const over = useRef(false)
  useEffect(() => {
    // From the step's heading, so that the terminal shows with what it is for.
    box.current?.closest('section')?.scrollIntoView({ block: 'start', behavior: prefersReducedMotion() ? 'auto' : 'smooth' })
    const pending = timers.current
    return () => pending.forEach(clearTimeout)
  }, [])
  useImperativeHandle(stop, () => (after, letFinish = false) => {
    if (stopped.current) return
    if (over.current) return after()
    stopped.current = after
    const send = (data: string) => input.current?.send(data)
    if (letFinish) {
      send(endShell)
      timers.current.push(setTimeout(after, stopWithinMs))
      return
    }
    send('\x03')
    timers.current.push(...stopKeys.map(([ms, keys]) => setTimeout(() => send(keys), ms)), setTimeout(after, stopWithinMs))
  }, [])
  return (
    <div ref={box} className="flex min-w-0 flex-col gap-3">
      {children}
      <SignInTerminal
        key={attempt}
        agent={{ name: agent, display_name: name }}
        noun={kind === 'login' ? 'sign-in' : 'install'}
        socket={() => client.terminalSocket(tab)}
        initialLine={attempt === 0 ? `${line.replaceAll('\n', '\r')}\r` : undefined}
        input={input}
        resizable
        onActivity={onActivity}
        onExit={() => {
          over.current = true
          setExited(true)
          if (stopped.current) stopped.current()
          else onExit()
        }}
        footer={(over) => (
          <div className="flex flex-wrap items-center gap-2">
            {over && !exited && (
              <>
                <p role="status" className="text-ui-sm text-muted">The connection dropped. The command keeps running in your Environment.</p>
                <Button size="sm" variant="secondary" onClick={() => setAttempt((n) => n + 1)}>Reconnect</Button>
              </>
            )}
            {actions}
          </div>
        )}
      />
    </div>
  )
}
