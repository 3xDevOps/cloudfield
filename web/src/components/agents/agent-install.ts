import { Terminal } from '@xterm/xterm'
import { useEffect, useRef, useState } from 'react'
import { type Api, ApiError, codeMethodNotFound } from '@/lib/api'
import type { AgentInstallOutput, AgentInstallResult } from '@/lib/types'

const pollMs = 1000

/** An install as the screen shows it: its output as a terminal draws it, and when it began by this browser's clock. */
export type ShownInstall = Pick<AgentInstallOutput, 'name' | 'command' | 'phase' | 'running' | 'error' | 'received'> & {
  text: string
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
      const read = await client.agentInstallOutput(offset)
      if (!read.name) return null
      const fresh = read.started_at !== startedAt || read.start !== offset
      startedAt = read.started_at
      offset = read.offset
      const text = await draw(read.output, fresh)
      if (read.more) continue
      const elapsed = read.elapsed_ms ?? 0
      const { name, command, phase, running, error, received } = read
      return { name, command, phase, running, error, received, text, elapsed, began: Date.now() - elapsed }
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

/**
 * The member's install of `agent`, started here or found running, with its live output. `onEnded` is called for one that
 * `install` did not return: it was running before this screen opened, or its request was lost. On a server without
 * agent.install.output `shown` stays null and `install` still answers at the end.
 */
export function useAgentInstall(client: Api, agent: string, onEnded: (error: string | undefined) => void) {
  const [shown, setShown] = useState<ShownInstall | null>(null)
  const [pressed, setPressed] = useState<number | null>(null)
  const [round, setRound] = useState(0)
  const requested = useRef(false)
  const following = useRef(false)
  const reader = useRef<ReturnType<typeof outputReader> | null>(null)
  const [supported, setSupported] = useState(true)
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
        if (err instanceof ApiError && err.code === codeMethodNotFound) setSupported(false)
        // A read that fails while an install runs says nothing about the install.
        else if (live && (requested.current || following.current)) again()
        return
      }
      if (!live) return
      // Until the server has this request's install, it answers with the one before it.
      if (requested.current && !next?.running) return again()
      setShown(next)
      if (next?.running) {
        following.current = true
        return again()
      }
      if (following.current && !requested.current && next?.name === agent) ended.current(next.error)
      following.current = false
    }
    if (supported) void read()
    return () => {
      live = false
      clearTimeout(timer)
    }
  }, [client, agent, round, supported])

  const install = async (enhanced: boolean): Promise<AgentInstallResult | null> => {
    requested.current = true
    setPressed(Date.now())
    setRound((n) => n + 1)
    let lost = false
    try {
      return await client.agentInstall(agent, enhanced)
    } catch (err) {
      const running = await client.agentInstallOutput(0).catch(() => null)
      if (!running?.running || running.name !== agent) throw err
      lost = true
      return null
    } finally {
      requested.current = false
      following.current = lost
      setPressed(null)
      setRound((n) => n + 1)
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
