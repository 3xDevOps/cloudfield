// Child processes, loopback ports, and the polling both readiness checks
// need. Everything here is generic; the server and the gateway build on it.

import { spawn } from 'node:child_process'
import fs from 'node:fs'
import net from 'node:net'
import os from 'node:os'
import path from 'node:path'

// Each Playwright worker hands out ports from a range of its own, below the
// 32768 where Linux starts the ports it picks for a bind to port 0. The
// ranges of one run start at CLOUDFIELD_E2E_PORT_BASE, which playwright.config.ts
// picks at random, so two runs on one host do not walk the same ports in
// step.
const firstPort = Number(process.env.CLOUDFIELD_E2E_PORT_BASE ?? 20000)
const portsPerWorker = 500
let portsHandedOut = 0

// One file per port a worker has taken, holding that worker's process id,
// in a directory every run on this host shares. A bind probe alone cannot
// keep two runs apart: both find the port free before either server binds.
const claims = path.join(os.tmpdir(), 'cloudfield-e2e-ports')

function alive(pid: number): boolean {
  try {
    process.kill(pid, 0)
    return true
  } catch (err) {
    return (err as NodeJS.ErrnoException).code === 'EPERM'
  }
}

/**
 * Takes the port for this worker for as long as the worker lives. False when
 * a live process of any run holds it. A worker takes its own port again, as
 * a restart does. The sticky directory prevents a non-root worker from
 * replacing a dead root worker’s claim. See engineering/testing.md.
 */
function claim(port: number): boolean {
  fs.mkdirSync(claims, { recursive: true })
  try {
    // Root runs the suite in CI and a person runs it locally: both write here.
    fs.chmodSync(claims, 0o1777)
  } catch {
    // Another user's directory, which that user already opened up.
  }
  const file = path.join(claims, String(port))
  for (let attempt = 0; attempt < 2; attempt++) {
    try {
      fs.writeFileSync(file, String(process.pid), { flag: 'wx' })
      return true
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code !== 'EEXIST') throw err
    }
    let owner: number
    try {
      owner = Number(fs.readFileSync(file, 'utf8'))
    } catch {
      continue
    }
    if (owner === process.pid) return true
    if (owner > 0 && alive(owner)) return false
    try {
      fs.unlinkSync(file)
    } catch {
      return false
    }
  }
  return false
}

function bindable(port: number): Promise<boolean> {
  return new Promise((resolve) => {
    const probe = net.createServer()
    probe.once('error', () => resolve(false))
    probe.listen(port, '127.0.0.1', () => probe.close(() => resolve(true)))
  })
}

/**
 * A free loopback port, released before it is handed back. The server and
 * the gateway are both told which port to bind rather than being asked
 * afterwards, so a restart can claim the same address.
 *
 * Closing the probe before the caller binds leaves a window something else
 * could take the port in. No other worker of this run does, because the
 * ranges do not overlap; no worker of another run on this host does, because
 * a port is claimed before it is probed; and no process that lets the kernel
 * choose does, because the kernel chooses above the ranges.
 */
export async function reservePort(): Promise<number> {
  const base = firstPort + Number(process.env.TEST_PARALLEL_INDEX ?? 0) * portsPerWorker
  for (let tried = 0; tried < portsPerWorker; tried++) {
    const port = base + (portsHandedOut++ % portsPerWorker)
    if (claim(port) && (await bindable(port))) return port
  }
  throw new Error(`reservePort: no free port from ${base} to ${base + portsPerWorker - 1}`)
}

/** Whether something accepts a TCP connection on this loopback port. */
export function portOpen(port: number): Promise<boolean> {
  return new Promise((resolve) => {
    const socket = net.connect({ host: '127.0.0.1', port })
    const done = (open: boolean) => {
      socket.destroy()
      resolve(open)
    }
    socket.setTimeout(1000)
    socket.once('connect', () => done(true))
    socket.once('timeout', () => done(false))
    socket.once('error', () => done(false))
  })
}

const sleep = (ms: number) =>
  new Promise((resolve) => setTimeout(resolve, ms))

/**
 * Polls `ready` until it answers true. `what` names the thing being waited
 * for so a timeout says which process never came up.
 */
export async function waitFor(
  what: string,
  ready: () => Promise<boolean>,
  timeoutMs = 60_000,
): Promise<void> {
  const deadline = Date.now() + timeoutMs
  for (;;) {
    if (await ready()) return
    if (Date.now() > deadline) {
      throw new Error(`${what} was not ready after ${timeoutMs}ms`)
    }
    await sleep(200)
  }
}

export interface Child {
  /** Everything the process has written to stdout and stderr so far. */
  output: () => string
  /** Whether the process has ended, by itself or by a signal. */
  exited: () => boolean
  /** SIGTERM, then SIGKILL if it is still there, and wait for the exit. */
  stop: () => Promise<void>
  /** SIGKILL, as a crash would, and wait for the exit. */
  kill: () => Promise<void>
}

/**
 * Starts a child process and captures its output. The output is what a
 * failed readiness check reports, so nothing the process said is lost.
 */
export function start(
  command: string,
  args: string[],
  env: NodeJS.ProcessEnv,
  cwd?: string,
): Child {
  const child = spawn(command, args, {
    cwd,
    env,
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  let captured = ''
  child.stdout.setEncoding('utf8')
  child.stderr.setEncoding('utf8')
  child.stdout.on('data', (chunk: string) => {
    captured += chunk
  })
  child.stderr.on('data', (chunk: string) => {
    captured += chunk
  })

  const exited = new Promise<void>((resolve) => child.once('exit', () => resolve()))
  return {
    output: () => captured,
    exited: () => child.exitCode !== null || child.signalCode !== null,
    stop: async () => {
      if (child.exitCode !== null || child.signalCode !== null) return
      child.kill('SIGTERM')
      const killer = setTimeout(() => child.kill('SIGKILL'), 10_000)
      await exited
      clearTimeout(killer)
    },
    kill: async () => {
      if (child.exitCode !== null || child.signalCode !== null) return
      child.kill('SIGKILL')
      await exited
    },
  }
}
