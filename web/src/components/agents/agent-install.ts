import { Terminal } from '@xterm/xterm'
import { useEffect, useRef, useState } from 'react'
import { type Api, ApiError, codeMethodNotFound } from '@/lib/api'
import { message } from '@/lib/format'
import type { AgentInstallOutput, AgentInstallResult } from '@/lib/types'
import { refusedByServer } from '@/store/optimistic'

const pollMs = 1000

/** An install as the screen shows it: its output as a terminal draws it, and when it began by this browser's clock. */
export type ShownInstall = Pick<AgentInstallOutput, 'name' | 'command' | 'phase' | 'running' | 'error' | 'received'> & {
  text: string
  /** Tells one install from another. */
  startedAt?: string
  began: number
  elapsed: number
}

/** The lines on `terminal`, with wrapped rows joined. */
function terminalText(terminal: Terminal): string {
  const buffer = terminal.buffer.active
  let text = ''
  for (let y = 0; y < buffer.length; y++) {
    const line = buffer.getLine(y)!
    if (y > 0 && !line.isWrapped) text += '\n'
    text += line.translateToString(!buffer.getLine(y + 1)?.isWrapped)
  }
  return text.trimEnd()
}

/** Reads agent.install.output from where the last read ended, drawing it on a terminal nobody sees. */
function outputReader(client: Api) {
  let terminal: Terminal | undefined
  let startedAt: string | undefined
  let offset = 0
  const draw = (output: string, fresh: boolean) => new Promise<string>((resolve) => {
    if (fresh) {
      terminal?.dispose()
      terminal = undefined
    }
    terminal ??= new Terminal({ cols: 80, rows: 24, scrollback: 2000, allowProposedApi: true })
    const drawn = terminal
    drawn.write(output, () => resolve(terminalText(drawn)))
  })
  const next = async (): Promise<ShownInstall | null> => {
    for (;;) {
      const read = await client.agentInstallOutput(offset, startedAt)
      if (!read.name) return null
      const fresh = read.started_at !== startedAt || read.start !== offset
      startedAt = read.started_at
      offset = read.offset
      const text = await draw(read.output, fresh)
      if (read.more) continue
      const elapsed = read.elapsed_ms ?? 0
      const { name, command, phase, running, error, received } = read
      return { name, command, phase, running, error, received, text, startedAt, elapsed, began: Date.now() - elapsed }
    }
  }
  let last: Promise<unknown> = Promise.resolve()
  return {
    /** One read at a time: two from the same offset would draw its output twice. */
    read(): Promise<ShownInstall | null> {
      const read = last.then(next, next)
      last = read
      return read
    },
    dispose: () => terminal?.dispose(),
  }
}

/** What a request for an install left open: whether it was lost, and the install there was before it, null where none was read. */
type Request = { before: string | undefined | null; lost?: unknown }

/**
 * The member's install of `agent`, started here or found running, with its live output. `onEnded` is called for one that
 * `install` did not return: it was running before this screen opened, or its request was lost. On a server without
 * agent.install.output `shown` stays null and `install` still answers at the end.
 */
export function useAgentInstall(client: Api, agent: string, onEnded: (error: string | undefined) => void) {
  const [shown, setShown] = useState<ShownInstall | null>(null)
  const [pressed, setPressed] = useState<number | null>(null)
  const [round, setRound] = useState(0)
  const [supported, setSupported] = useState(true)
  const last = useRef<ShownInstall | null | undefined>(undefined)
  const request = useRef<Request | null>(null)
  const reader = useRef<ReturnType<typeof outputReader> | null>(null)
  const ended = useRef(onEnded)
  ended.current = onEnded

  useEffect(() => {
    const reading = outputReader(client)
    reader.current = reading
    return () => reading.dispose()
  }, [client])

  useEffect(() => {
    let live = true
    let timer: ReturnType<typeof setTimeout> | undefined
    const again = () => { timer = setTimeout(() => void read(), pollMs) }
    const read = async () => {
      let next: ShownInstall | null
      try {
        next = await reader.current!.read()
      } catch (err) {
        if (!live) return
        if (err instanceof ApiError && err.code === codeMethodNotFound) setSupported(false)
        // A read that fails while an install runs says nothing about the install.
        else if (request.current || last.current?.running) again()
        return
      }
      if (!live) return
      const asked = request.current
      const fresh = next?.name === agent && (next.running || (asked?.before !== null && next.startedAt !== asked?.before))
      // Until the server has this request's install, it answers with the one before it.
      if (asked && !fresh && asked.lost === undefined) return again()
      const followed = !!last.current?.running && !asked
      last.current = next
      // An older install is not the outcome of a request that never arrived.
      setShown(asked && !fresh && !next?.running ? null : next)
      if (next?.running) return again()
      if (asked && asked.lost === undefined) return again()
      if (asked) {
        request.current = null
        setPressed(null)
        ended.current(fresh ? next?.error : message(asked.lost))
      } else if (followed && next?.name === agent) ended.current(next.error)
    }
    if (supported) void read()
    return () => {
      live = false
      clearTimeout(timer)
    }
  }, [client, agent, round, supported])

  const install = async (enhanced: boolean): Promise<AgentInstallResult | null> => {
    request.current = { before: last.current === undefined ? null : last.current?.startedAt }
    setPressed(Date.now())
    setRound((n) => n + 1)
    const settle = () => {
      request.current = null
      setPressed(null)
      setRound((n) => n + 1)
    }
    try {
      const answer = await client.agentInstall(agent, enhanced)
      settle()
      return answer
    } catch (err) {
      // The install may have started, or run to its end, without this request: what the server reads back says which.
      if (!refusedByServer(err) && supported) {
        request.current.lost = err
        setRound((n) => n + 1)
        return null
      }
      const running = await client.agentInstallOutput(0).catch(() => null)
      settle()
      if (running?.running && running.name === agent) return null
      throw err
    }
  }

  return {
    install,
    shown: supported && pressed !== null && !shown?.running
      ? { name: agent, phase: 'starting' as const, running: true, text: '', began: pressed, elapsed: 0 }
      : shown,
    /** An install is running, of this agent or of another. */
    running: pressed !== null || !!shown?.running,
    live: supported,
  }
}
