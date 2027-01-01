#!/usr/bin/env bun
// The verify-cloudfield helper. Run it through ./control-cloudfield; SKILL.md
// documents every subcommand.

import { execFileSync, spawn, spawnSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import {
  accessSync, chmodSync, chownSync, closeSync, constants, copyFileSync, existsSync, lstatSync, mkdirSync,
  openSync, readFileSync, readdirSync, rmSync, symlinkSync, writeFileSync,
} from 'node:fs'
import { createConnection } from 'node:net'
import { availableParallelism, tmpdir } from 'node:os'
import path from 'node:path'
import { createRequire } from 'node:module'

import { GatewayClient } from '../../../web/e2e/harness/client'
import { reclaimOwnership, removeContainers, removeUpdaters, runContainer, terminalContainer } from '../../../web/e2e/harness/docker'
import { startGateway } from '../../../web/e2e/harness/gateway'
import { cloneRepo, seedRepo } from '../../../web/e2e/harness/git'
import { binaries, repoRoot } from '../../../web/e2e/harness/paths'
import { dockerReachable, standardImage, startServer } from '../../../web/e2e/harness/server'
import { join, memberID, seedWorkspace } from '../../../web/e2e/harness/setup'
import { cliTarget, confinedPath, exportImportArgs, playwrightLogging, rpcMethod } from './cliargs'
import { stopRunVMs } from './vmcleanup'

const skillDir = import.meta.dir
const helper = path.join(skillDir, 'control-cloudfield')
const madeBy = 'verify-cloudfield'
const runPattern = /^\/tmp\/cfv-[A-Za-z0-9]{6}$/
const uid = process.getuid?.() ?? 0
const evidenceRoot = `/tmp/cloudfield-verify-evidence-${uid}`
const claimsDir = '/tmp/cloudfield-e2e-ports'
const defaultSocket = 'unix:///var/run/docker.sock'
// Images of these repositories on the daemon mean another server uses it. The sweep itself untags only the default standard and browser tags its own record lists.
const serverRepos = ['ghcr.io/cloudfield-ai/cloudfield-standard', 'ghcr.io/cloudfield-ai/cloudfield-browser']
const testRunPrefixes = ['/tmp/cfv-', path.join(tmpdir(), 'cloudfield-e2e-')]
// The commands the feature map uses. To allow another, add it here and to the feature file that drives it.
const allowedCommands = new Set([
  'status', 'sessions', 'session', 'message', 'interrupt', 'answer', 'close', 'pull', 'reopen',
  'adopt', 'memory', 'terminal', 'env', 'wait', 'logs', 'export', 'import', 'agent', 'home', 'grant', 'member', 'template', 'trigger',
])
// Of `cloudfield agent`, only the sign-in subcommands: the others register or remove agents.
const allowedAgentCommands = new Set(['login', 'logins'])
// Of `cloudfield member`, only the list and colors: the others change roles, sign-ins or membership.
const allowedMemberCommands = new Set(['list', 'color'])
// Gateway verbs that only read. Every other /local/v1 verb re-links the gateway, pushes, forwards or reaches an outside service.
const readOnlyLocal = new Set(['link.status', 'daemon.status', 'edge.status', 'forward.status', 'sync.status', 'update.status', 'git.identity'])

interface Meta {
  made_by: string
  run: string
  repo: string
  evidence: string
  owner: { uid: number; gid: number }
  sudo: boolean
  commit: string
  launch_nonce: string
  second_member: boolean
  scripted_assistant: boolean
}

interface Gateway { pid: number; addr: string; url: string; token: string }

// One member and the machine they work from: their own gateway and clone.
interface Person {
  gateway: Gateway
  member: { name: string; id: string }
  repo: string
}

interface State {
  made_by: string
  run: string
  supervisor_pid: number
  server: { pid: number; addr: string; data_dir: string }
  gateway: Gateway
  member: { name: string; id: string }
  workspace: { id: string; name: string }
  repo: string
  bob?: Person
}

function people(state: State): Person[] {
  return [{ gateway: state.gateway, member: state.member, repo: state.repo }, ...(state.bob ? [state.bob] : [])]
}

function tokens(state: State | undefined): string[] {
  return state ? people(state).map((p) => p.gateway.token) : []
}

function fail(message: string): never {
  console.error(`control-cloudfield: ${message}`)
  process.exit(1)
}

function readJSON<T>(file: string): T {
  return JSON.parse(readFileSync(file, 'utf8')) as T
}

function redact(text: string, ...secrets: (string | undefined)[]): string {
  let out = text
  for (const token of secrets) if (token) out = out.replaceAll(token, '[token]')
  return out.replace(/token=[^&\s"'<>]+/g, '[token]')
}

function alive(pid: number): boolean {
  try {
    process.kill(pid, 0)
    return true
  } catch (err) {
    return (err as NodeJS.ErrnoException).code === 'EPERM'
  }
}

function cmdline(pid: number): string[] {
  try {
    return readFileSync(`/proc/${pid}/cmdline`, 'utf8').split('\0').filter((a) => a !== '')
  } catch {
    return []
  }
}

// The pid and start time (field 22 of /proc/<pid>/stat) name one process, whatever path started it and however pids are reused.
function identity(pid: number): string | undefined {
  try {
    const stat = readFileSync(`/proc/${pid}/stat`, 'utf8')
    return `${pid} ${stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19]}`
  } catch {
    return undefined
  }
}

function zombie(pid: number): boolean {
  try {
    const stat = readFileSync(`/proc/${pid}/stat`, 'utf8')
    return stat.slice(stat.lastIndexOf(')') + 2).startsWith('Z')
  } catch {
    return true
  }
}

function recordedAlive(file: string): number | undefined {
  if (!existsSync(file)) return undefined
  const recorded = readFileSync(file, 'utf8').trim()
  const pid = Number(recorded.split(' ')[0])
  return pid > 0 && identity(pid) === recorded ? pid : undefined
}

// Stops a whole process group, so go's compile and link children go with it. A group that is already gone counts as stopped.
async function stopGroup(pgid: number): Promise<void> {
  const signal = (sig: NodeJS.Signals | 0) => {
    try {
      process.kill(-pgid, sig)
      return true
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code === 'ESRCH') return false
      throw err
    }
  }
  if (!signal('SIGTERM')) return
  for (const until = Date.now() + 10_000; Date.now() < until;) {
    await new Promise((resolve) => setTimeout(resolve, 200))
    if (!signal(0)) return
  }
  signal('SIGKILL')
}

function childrenOf(parent: number): number[] {
  const out: number[] = []
  for (const entry of readdirSync('/proc')) {
    if (!/^\d+$/.test(entry)) continue
    try {
      const stat = readFileSync(`/proc/${entry}/stat`, 'utf8')
      const ppid = Number(stat.slice(stat.lastIndexOf(')') + 2).split(' ')[1])
      if (ppid === parent) out.push(Number(entry))
    } catch {
      // The process ended while we read it.
    }
  }
  return out
}

// Every docker call names the default local socket, the one the server (started with `env -i`) uses.
function dockerEnv(): NodeJS.ProcessEnv {
  const env = { ...process.env, DOCKER_HOST: defaultSocket }
  delete env.DOCKER_CONTEXT
  return env
}

function docker(args: string[]): string {
  return execFileSync('docker', args, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'], timeout: 60_000, env: dockerEnv() }).trim()
}

function commitOf(binary: string): string {
  const out = execFileSync(binary, ['version'], { encoding: 'utf8' }).trim()
  const match = out.match(/\(([0-9a-f]+)\)\s*$/)
  if (!match) fail(`cannot read the commit from \`${binary} version\`: ${out}`)
  return match[1]
}

function ownedByCaller(file: string, kind: 'directory' | 'file'): string | undefined {
  let st
  try {
    st = lstatSync(file)
  } catch {
    return `${file} is missing`
  }
  if (kind === 'directory' ? !st.isDirectory() : !st.isFile()) return `${file} is not a plain ${kind}`
  if (st.uid !== uid) return `${file} belongs to uid ${st.uid}, not to you (uid ${uid})`
  return undefined
}

// Any run directory a subcommand acts on must be one `launch` made for this
// user, so the helper can never be pointed at a server it did not start.
function ownRun(run: string | undefined): { run: string; meta: Meta } {
  if (!run) fail('name the run directory that `launch` printed, for example /tmp/cfv-Ab12Cd')
  const resolved = path.resolve(run)
  if (!runPattern.test(resolved)) fail(`${resolved} is not a run directory this helper made (/tmp/cfv-XXXXXX); refusing`)
  const metaFile = path.join(resolved, 'meta.json')
  for (const problem of [ownedByCaller(resolved, 'directory'), ownedByCaller(metaFile, 'file')]) {
    if (problem) fail(`${problem}: ${resolved} is not a run you launched; refusing`)
  }
  if ((lstatSync(resolved).mode & 0o077) !== 0) fail(`${resolved} is open to other users; a run directory launch made is mode 700; refusing`)
  const meta = readJSON<Meta>(metaFile)
  if (meta.made_by !== madeBy || meta.run !== resolved) fail(`${metaFile} does not describe ${resolved}; refusing`)
  if (meta.owner.uid !== uid) fail(`${metaFile} records uid ${meta.owner.uid} as the launcher, not you (uid ${uid}); refusing`)
  return { run: resolved, meta }
}

function ownState(run: string): State {
  const file = path.join(run, 'state.json')
  if (!existsSync(file)) fail(`${file} is missing: the instance never became ready; read ${run}/stack.log, then run cleanup`)
  const problem = ownedByCaller(file, 'file')
  if (problem) fail(`${problem}; refusing`)
  const state = readJSON<State>(file)
  if (state.made_by !== madeBy || state.run !== run) fail(`${file} does not describe ${run}; refusing`)
  return state
}

function servesGateway(meta: Meta, pid: number, addr: string): boolean {
  if (!(pid > 0) || !alive(pid) || !/^127\.0\.0\.1:[1-9]\d{0,4}$/.test(addr)) return false
  const argv = cmdline(pid)
  if (argv[0] !== path.join(meta.repo, 'dist', 'cloudfield') || argv[1] !== 'gui' || !argv.includes('--json')) return false
  // Both gateways start with --port 0. Only root can see the socket owner for a stack launched through sudo.
  const ss = ['ss', '-H4ltnp', 'src', addr]
  const [command, ...args] = uid === 0 ? ss : asRoot(meta, ss)
  const listener = execFileSync(command, args, { encoding: 'utf8', timeout: 10_000 })
  return listener.includes(`,pid=${pid},`)
}

// The checks doctor prints first; drive and cli refuse unless every one holds.
function liveChecks(meta: Meta, state: State): [boolean, string][] {
  const { run } = meta
  const children = childrenOf(state.supervisor_pid)
  const has = (pid: number, ...words: string[]) => alive(pid) && words.every((w) => cmdline(pid).includes(w))
  const gatewayChecks = ({ gateway, member }: Person): [boolean, string][] => {
    let url: URL | undefined
    try {
      url = new URL(gateway.url)
    } catch {
      // Reported below.
    }
    return [
      [children.includes(gateway.pid) && servesGateway(meta, gateway.pid, gateway.addr), `${member.name}'s gateway pid ${gateway.pid} serves ${gateway.addr}`],
      [gateway.addr.startsWith('127.0.0.1:') && url?.protocol === 'http:' && url.host === gateway.addr,
        `${member.name}'s gateway is on loopback and its dashboard URL names it, ${gateway.addr}`],
    ]
  }
  return [
    [has(state.supervisor_pid, path.join(skillDir, 'cfv.ts'), 'stack', run), `supervisor pid ${state.supervisor_pid} runs cfv.ts stack ${run}`],
    [has(state.server.pid, 'serve', '--data-dir', state.server.data_dir, '--addr', state.server.addr) && state.server.addr.startsWith('127.0.0.1:'),
      `server pid ${state.server.pid} serves ${state.server.addr} on loopback from ${state.server.data_dir}`],
    ...people(state).flatMap(gatewayChecks),
  ]
}

function refuseUnlessLive(meta: Meta, state: State): void {
  const failed = liveChecks(meta, state).filter(([ok]) => !ok)
  if (failed.length > 0) fail(`refusing: ${failed.map(([, what]) => `not true: ${what}`).join('; ')}; run doctor`)
}

// The gateway can be re-linked from its dashboard; no backend call goes out before this holds.
async function linkProblem(gatewayAddr: string, token: string, serverAddr: string): Promise<string | undefined> {
  try {
    const link = await new GatewayClient(gatewayAddr, token).local<{ addr: string }>('link.status')
    return link.addr === serverAddr ? undefined : `the gateway is linked to ${link.addr}, not to this run's server ${serverAddr}`
  } catch (err) {
    return `local link.status failed: ${redact(String(err), token)}`
  }
}

async function refuseUnlessLinked(state: State): Promise<void> {
  for (const { gateway, member } of people(state)) {
    const problem = await linkProblem(gateway.addr, gateway.token, state.server.addr)
    if (problem) fail(`refusing: ${member.name}'s gateway: ${problem}; run doctor`)
  }
}

function asRoot(meta: Meta, argv: string[]): string[] {
  return meta.sudo ? ['sudo', '-n', ...argv] : argv
}

// The server lstat's <DockerRootDir>/engine-id before it admits a launch
// (internal/runtime/docker_disk.go verifyLocalDocker); a stock Docker keeps
// that file readable by root only.
function needsSudo(): boolean {
  if (uid === 0) return false
  const root = docker(['info', '--format', '{{.DockerRootDir}}'])
  try {
    accessSync(path.join(root, 'engine-id'), constants.R_OK)
    return false
  } catch {
    return true
  }
}

function listNames(args: string[]): string[] {
  return docker(args).split('\n').filter((line) => line !== '')
}

function answers(host: string, port: number): Promise<boolean> {
  return new Promise((resolve) => {
    const socket = createConnection({ host, port, timeout: 2000 })
    const done = (ok: boolean) => {
      socket.destroy()
      resolve(ok)
    }
    socket.on('connect', () => done(true))
    socket.on('timeout', () => done(false))
    socket.on('error', () => done(false))
  })
}

// The caller's docker must resolve to the socket the server will use.
function dockerSelection(): string | undefined {
  if (process.env.DOCKER_HOST && process.env.DOCKER_HOST !== defaultSocket) return `DOCKER_HOST is ${process.env.DOCKER_HOST}`
  if (process.env.DOCKER_CONTEXT && process.env.DOCKER_CONTEXT !== 'default') return `DOCKER_CONTEXT is ${process.env.DOCKER_CONTEXT}`
  const env = { ...process.env }
  delete env.DOCKER_HOST
  delete env.DOCKER_CONTEXT
  const context = spawnSync('docker', ['context', 'show'], { encoding: 'utf8', env }).stdout?.trim()
  if (context && context !== 'default') return `the current docker context is ${context}`
  return undefined
}

// launch and cleanup, and the harness calls they make, all use the socket the server uses.
function pinDocker(): void {
  const selected = dockerSelection()
  if (selected) fail(`${selected}, but the server always uses ${defaultSocket}; unset it so the helper and the server see the same daemon`)
  process.env.DOCKER_HOST = defaultSocket
  delete process.env.DOCKER_CONTEXT
}

// Evidence that a Cloudfield server this helper did not start uses the
// daemon. SKILL.md, "The hard rule", says what each sign would let the
// private server break and what the check cannot see.
async function otherServers(): Promise<string[]> {
  const found: string[] = []
  for (const id of listNames(['ps', '-aq', '--filter', 'label=cloudfield.managed=true'])) {
    let inspected: string
    try {
      inspected = docker(['inspect', '--format', '{{.Name}}{{range .Mounts}}{{"\\n"}}{{.Source}}{{end}}', id])
    } catch (err) {
      // A container whose state the daemon lost is listed by `docker ps` but cannot be inspected or removed.
      found.push(`container ${id} carries cloudfield.managed=true and cannot be inspected: ${((err as { stderr?: string }).stderr ?? String(err)).trim()}`)
      continue
    }
    const [name, ...sources] = inspected.split('\n')
    if (!sources.some((s) => testRunPrefixes.some((p) => s.startsWith(p)))) {
      found.push(`container ${name.replace(/^\//, '')} carries cloudfield.managed=true and mounts nothing under ${testRunPrefixes.map((p) => p + '*').join(' or ')}`)
    }
  }
  for (const repo of serverRepos) {
    for (const image of listNames(['images', repo, '--format', '{{.Repository}}:{{.Tag}}'])) {
      found.push(`image ${image} is present, a sign that another Cloudfield server uses this daemon`)
    }
  }
  if (listNames(['network', 'ls', '--format', '{{.Name}}']).includes('cloudfield-egress')) {
    for (const gateway of docker(['network', 'inspect', 'cloudfield-egress', '--format', '{{range .IPAM.Config}}{{.Gateway}} {{end}}']).split(' ')) {
      if (/^\d+\.\d+\.\d+\.\d+$/.test(gateway) && await answers(gateway, 3128)) {
        found.push(`something listens on ${gateway}:3128, the egress proxy address on network cloudfield-egress (another Cloudfield server, a verification run or make test-e2e included)`)
      }
    }
  }
  return found
}

function evidenceDir(): string {
  if (!existsSync(evidenceRoot)) mkdirSync(evidenceRoot, { mode: 0o700 })
  const problem = ownedByCaller(evidenceRoot, 'directory')
  if (problem) fail(`${problem}; the evidence root must be yours alone`)
  chmodSync(evidenceRoot, 0o700)
  return evidenceRoot
}

// The only directory `cloudfield export` writes to and `cloudfield import` reads from, and where a drive's files live.
function runFiles(run: string): string {
  const dir = path.join(run, 'files')
  if (!existsSync(dir)) mkdirSync(dir, { mode: 0o700 })
  const problem = ownedByCaller(dir, 'directory')
  if (problem) fail(`${problem}; refusing`)
  if ((lstatSync(dir).mode & 0o077) !== 0) fail(`${dir} is open to other users; refusing`)
  return dir
}

function confined<T>(what: () => T): T {
  try {
    return what()
  } catch (err) {
    fail(`refusing: ${(err as Error).message}`)
  }
}

async function launch(flags: string[]): Promise<void> {
  if (flags.some((f) => f !== '--second-member' && f !== '--scripted-assistant')) {
    fail(`launch takes only --second-member and --scripted-assistant; got ${flags.join(' ')}`)
  }
  const bins = binaries()
  const head = execFileSync('git', ['-C', repoRoot, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim()
  for (const binary of [bins.cli, bins.server]) {
    const commit = commitOf(binary)
    if (!head.startsWith(commit)) fail(`${binary} is built from ${commit}, the checkout is at ${head.slice(0, 12)}; run \`make build\` first`)
  }
  pinDocker()
  try {
    docker(['info', '--format', '{{.ServerVersion}}'])
  } catch (err) {
    fail(`docker info failed, and every session needs a Docker daemon:\n${(err as { stderr?: string }).stderr ?? String(err)}`)
  }
  const others = await otherServers()
  if (others.length > 0) {
    fail(`refusing to launch: this Docker daemon shows a Cloudfield server this helper did not start:\n${others.map((o) => `  - ${o}\n`).join('')}`
      + 'A private server on the same daemon can untag that server\'s images and take over its egress proxy, so its sessions could break. '
      + 'Run this skill on a machine or session sandbox whose Docker daemon holds nothing else. '
      + `If a listed image is your own and no server uses it, remove it with \`docker rmi <image>\` and launch again.`)
  }
  const sudo = needsSudo()
  if (sudo && spawnSync('sudo', ['-n', 'true']).status !== 0) {
    fail('the server must read Docker\'s engine-id, which only root can read here, and `sudo -n true` failed: run this as root or allow sudo without a password')
  }

  // From here until it prints readiness, launch alone owns the run: `cleanup` refuses while the
  // `launching` marker names this live process, and a signal or failure ends in launch's own cleanup.
  // Signal handlers run only at an await, so the run, its meta.json and the marker exist by then.
  let run = ''
  let build: ReturnType<typeof spawn> | undefined
  let aborting: Promise<never> | undefined
  const abort = (why: string): Promise<never> => (aborting ??= (async (): Promise<never> => {
    console.error(`control-cloudfield: ${why}`)
    if (!run) process.exit(1)
    if (build?.pid !== undefined && build.exitCode === null && build.signalCode === null) {
      const running = build
      const exited = new Promise((resolve) => running.once('exit', resolve))
      await stopGroup(build.pid)
      await exited
    }
    console.error('cleaning up')
    await cleanup(run, true)
    process.exit(1)
  })())
  const onSignal = (signal: NodeJS.Signals) => void abort(`launch stopped by ${signal}`)
  process.on('SIGINT', onSignal)
  process.on('SIGTERM', onSignal)
  const stillLaunching = async () => {
    if (aborting) await aborting
  }

  const evidenceParent = evidenceDir()
  run = execFileSync('mktemp', ['-d', '/tmp/cfv-XXXXXX'], { encoding: 'utf8' }).trim()
  const marker = path.join(run, 'launching')
  writeFileSync(marker, identity(process.pid)!, { mode: 0o600 })
  const evidence = path.join(evidenceParent, path.basename(run))
  const meta: Meta = {
    made_by: madeBy,
    run,
    repo: repoRoot,
    evidence,
    owner: { uid, gid: process.getgid?.() ?? 0 },
    sudo,
    commit: head,
    launch_nonce: randomBytes(16).toString('hex'),
    second_member: flags.includes('--second-member'),
    scripted_assistant: flags.includes('--scripted-assistant'),
  }
  writeFileSync(path.join(run, 'meta.json'), JSON.stringify(meta, null, 2) + '\n', { mode: 0o600 })
  console.log(`run       ${run}`)
  console.log(`evidence  ${evidence}`)

  try {
    mkdirSync(evidence, { mode: 0o700 })
    const bin = path.join(run, 'bin')
    mkdirSync(bin)
    symlinkSync(bins.cli, path.join(bin, 'cloudfield'))
    symlinkSync(bins.server, path.join(bin, 'cloudfield-server'))
    const goTmp = path.join(run, 'go-tmp')
    mkdirSync(goTmp)
    // The member seeder is built here, with your Go cache, not by the stack, which runs with an empty HOME.
    for (const [what, pkg, out] of [
      ['the mock agent', './internal/acphost/acpmock/agent', 'acp-mock'],
      ['the member seeder', './internal/store/storetest/seedmember', 'seedmember'],
    ]) {
      console.log(`building ${what} (go build ${pkg})`)
      // Its own process group, so an abort stops go's compile and link children too; its scratch stays in the run.
      build = spawn('go', ['build', '-o', path.join(bin, out), pkg], {
        cwd: repoRoot, env: { ...process.env, CGO_ENABLED: '0', GOTMPDIR: goTmp }, stdio: 'inherit', detached: true,
      })
      const built = build
      // A cleanup after a killed launch stops this build by its recorded identity.
      if (built.pid !== undefined) writeFileSync(path.join(run, 'build.pid'), identity(built.pid) ?? String(built.pid), { mode: 0o600 })
      const ended = await new Promise<string>((resolve) => {
        built.once('exit', (code, signal) => resolve(code === 0 ? '' : `go build of ${what} failed (${signal ? `signal ${signal}` : `exit ${code}`})`))
        built.once('error', (err) => resolve(`could not start go build: ${err.message}`))
      })
      await stillLaunching()
      if (ended) await abort(ended)
    }

    const log = openSync(path.join(run, 'stack.log'), 'a')
    const portBase = 10000 + Math.floor(Math.random() * 30) * 500
    const env = [
      `PATH=${path.dirname(process.execPath)}:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin`,
      `HOME=${path.join(run, 'home')}`,
      'BUN_RUNTIME_TRANSPILER_CACHE_PATH=0',
      `CLOUDFIELD_E2E_PORT_BASE=${portBase}`,
      `CLOUDFIELD_E2E_SEEDMEMBER=${path.join(bin, 'seedmember')}`,
      'CLOUDFIELD_NO_UPDATE_CHECK=1',
      `CFV_OWNER=${meta.owner.uid}:${meta.owner.gid}`,
      `CFV_LAUNCH=${meta.launch_nonce}`,
    ]
    const argv = asRoot(meta, ['env', '-i', ...env, process.execPath, path.join(skillDir, 'cfv.ts'), 'stack', run])
    console.log(`starting the stack${sudo ? ' as root (sudo -n)' : ''}; log: ${run}/stack.log`)
    const child = spawn(argv[0], argv.slice(1), { detached: true, stdio: ['ignore', log, log] })
    child.once('error', (err) => void abort(`could not start the stack: ${err.message}`))
    child.unref()
    closeSync(log)

    const deadline = Date.now() + 180_000
    const stateFile = path.join(run, 'state.json')
    while (!existsSync(stateFile)) {
      const exited = child.exitCode !== null ? `exited with code ${child.exitCode}` : child.signalCode !== null ? `was killed by ${child.signalCode}` : ''
      if (exited || Date.now() > deadline) {
        const tail = readFileSync(path.join(run, 'stack.log'), 'utf8').split('\n').slice(-30).join('\n')
        await abort(`the stack ${exited || 'was not ready after the 180 s limit'}; the end of ${run}/stack.log:\n${redact(tail)}`)
      }
      await new Promise((resolve) => setTimeout(resolve, 500))
      await stillLaunching()
    }
    const state = ownState(run)
    process.off('SIGINT', onSignal)
    process.off('SIGTERM', onSignal)
    rmSync(marker)
    console.log(`server    ${state.server.addr} (pid ${state.server.pid}, data ${state.server.data_dir})`)
    console.log(`gateway   ${state.gateway.addr} (pid ${state.gateway.pid}); its tokened URL stays in ${stateFile}`)
    console.log(`member    ${state.member.name} ${state.member.id}`)
    console.log(`workspace ${state.workspace.name} ${state.workspace.id}, clone ${state.repo}`)
    if (state.bob) {
      console.log(`member    ${state.bob.member.name} ${state.bob.member.id} (collaborator of ${state.workspace.name}), clone ${state.bob.repo}`)
      console.log(`gateway   ${state.bob.gateway.addr} (pid ${state.bob.gateway.pid}), ${state.bob.member.name}'s; its tokened URL stays in ${stateFile}`)
    }
    console.log(`agent     mock (the acpmock agent, Enhanced mode)`)
    if (meta.scripted_assistant) console.log('assistant claude is the scripted acp-mock --assistant (CLOUDFIELD_FAKE_ASSISTANT)')
    console.log(`next: ${helper} doctor ${run}`)
  } catch (err) {
    await abort(`launch failed: ${(err as Error).message}`)
  }
}

// Removes `cloudfield/member-<id>` images by their own tags, never by image id.
function removeOwnImages(memberIDs: string[]): string[] {
  const failed: string[] = []
  for (const id of memberIDs) {
    for (const tag of listNames(['images', '--filter', `reference=cloudfield/member-${id}`, '--format', '{{.Repository}}:{{.Tag}}'])) {
      const res = spawnSync('docker', ['rmi', tag], { encoding: 'utf8', env: dockerEnv() })
      if (res.status === 0) console.log(`removed image ${tag}`)
      else failed.push(`image ${tag}: ${res.stderr.trim()}`)
    }
  }
  return failed
}

// Deletes this run's own port claims: regular files holding the supervisor's pid.
function dropClaims(ports: string[], pid: number, remove: (file: string) => void): void {
  for (const port of ports) {
    const file = path.join(claimsDir, port)
    try {
      if (lstatSync(file).isFile() && readFileSync(file, 'utf8') === String(pid)) remove(file)
    } catch {
      // Already gone.
    }
  }
}

async function stack(run: string | undefined): Promise<void> {
  // Only launch starts the stack, once, on the run directory it just made.
  if (!run || !runPattern.test(run)) fail('stack is started by launch only')
  const metaFile = path.join(run, 'meta.json')
  if (!existsSync(metaFile)) fail('stack is started by launch only')
  const meta = readJSON<Meta>(metaFile)
  if (meta.made_by !== madeBy || meta.run !== run || !process.env.CFV_LAUNCH || process.env.CFV_LAUNCH !== meta.launch_nonce) fail('stack is started by launch only')
  for (const name of ['state.json', 'supervisor.pid', 'data']) {
    if (existsSync(path.join(run, name))) fail(`${run}/${name} exists: this run already started; stack is started by launch only`)
  }
  const [ownerUid, ownerGid] = (process.env.CFV_OWNER ?? '0:0').split(':').map(Number)
  // Files cleanup reads as the caller belong to the caller, whatever root's umask made of their mode.
  const pidFile = path.join(run, 'supervisor.pid')
  writeFileSync(pidFile, String(process.pid), { flag: 'wx' })
  chownSync(pidFile, ownerUid, ownerGid)
  const serverLog = path.join(run, 'server.log')
  // A failed copy is reported, never thrown: teardown must go on to stop children and drop claims.
  const saveServerLog = (output: string) => {
    try {
      writeFileSync(serverLog, output, { mode: 0o600 })
      chownSync(serverLog, ownerUid, ownerGid)
    } catch (err) {
      console.error(`saving ${serverLog} failed: ${String(err)}`)
    }
  }
  let server: Awaited<ReturnType<typeof startServer>> | undefined
  let gateway: Awaited<ReturnType<typeof startGateway>> | undefined
  let bobGateway: Awaited<ReturnType<typeof startGateway>> | undefined
  let flush: ReturnType<typeof setInterval> | undefined
  let stopping: Promise<void> | undefined

  // A signal during startup and the failed startup it causes share one teardown.
  const teardown = () => (stopping ??= tearDown())
  const tearDown = async () => {
    if (flush) clearInterval(flush)
    let containers: string[] = []
    let members: string[] = []
    if (gateway && server) {
      const { addr, token } = gateway
      try {
        if (!childrenOf(process.pid).some((pid) => servesGateway(meta, pid, addr))) throw new Error(`no gateway child serves ${addr}`)
        const problem = await linkProblem(addr, token, server.addr)
        if (problem) throw new Error(problem)
        const api = new GatewayClient(addr, token)
        const listed = await api.rpc<{ members: { id: string }[] }>('member.list')
        const { runs } = await api.rpc<{ runs: { id: string }[] | null }>('run.list')
        members = listed.members.map((m) => m.id)
        containers = [...members.map(terminalContainer), ...(runs ?? []).map((r) => runContainer(r.id))]
      } catch (err) {
        console.error(`teardown: asking the server what it owns failed: ${redact(String(err), gateway.token)}`)
      }
    }
    if (gateway) await gateway.stop()
    if (bobGateway) await bobGateway.stop()
    if (server) {
      await server.stop()
      saveServerLog(server.output())
    }
    // A child that started before startServer or startGateway returned has no handle yet.
    const signal = (pid: number, sig: NodeJS.Signals) => {
      try {
        process.kill(pid, sig)
      } catch {
        // It ended on its own.
      }
    }
    const left = childrenOf(process.pid)
    for (const pid of left) signal(pid, 'SIGTERM')
    const until = Date.now() + 10_000
    while (left.some(alive) && Date.now() < until) await new Promise((resolve) => setTimeout(resolve, 200))
    for (const pid of left.filter(alive)) signal(pid, 'SIGKILL')
    if (dockerReachable()) {
      await removeContainers(containers)
      await removeUpdaters(members)
      for (const problem of removeOwnImages(members)) console.error(`teardown: ${problem}`)
    }
    // Include ports reservePort found unbindable and claims left by an interrupted server startup.
    const base = Number(process.env.CLOUDFIELD_E2E_PORT_BASE)
    dropClaims(Array.from({ length: 500 }, (_, i) => String(base + i)), process.pid, (file) => rmSync(file))
    console.log('teardown: done')
  }
  const stop = async () => {
    await teardown()
    process.exit(0)
  }
  process.on('SIGTERM', stop)
  process.on('SIGINT', stop)

  try {
    server = await startServer(run, meta.scripted_assistant ? { env: { CLOUDFIELD_FAKE_ASSISTANT: '1' } } : {})
    const started = server
    flush = setInterval(() => saveServerLog(started.output()), 2000)
    gateway = await startGateway(run, 'alice')
    const alice = { name: 'alice', url: gateway.url, home: gateway.home, configDir: gateway.configDir, api: new GatewayClient(gateway.addr, gateway.token) }
    const repo = await seedRepo(path.join(run, 'repos'), 'project')
    await seedWorkspace(alice, server, repo)
    const id = await memberID(alice)
    const installMock = async (member: { api: GatewayClient }, memberId: string) => {
      const bin = path.join(server!.memberHome(memberId), '.local', 'bin')
      mkdirSync(bin, { recursive: true })
      copyFileSync(path.join(run, 'bin', 'acp-mock'), path.join(bin, 'acp-mock'))
      chmodSync(path.join(bin, 'acp-mock'), 0o755)
      await member.api.rpc('agent.register', {
        definition: { name: 'mock', executable: 'acp-mock', tui_args: ['acp-mock'], headless_args: ['acp-mock'], acp_args: ['acp-mock'] },
      })
      if (!meta.scripted_assistant) return
      // The assistant container mounts <data>/assistant/<member>/install at /opt/cloudfield-assistant with
      // /opt/cloudfield-assistant/claude/node_modules/.bin on PATH (internal/scheduler/assistant_container.go).
      const assistantBin = path.join(server!.dataDir, 'assistant', memberId, 'install', 'claude', 'node_modules', '.bin')
      mkdirSync(assistantBin, { recursive: true })
      copyFileSync(path.join(run, 'bin', 'acp-mock'), path.join(assistantBin, 'acp-mock'))
      chmodSync(path.join(assistantBin, 'acp-mock'), 0o755)
    }
    await installMock(alice, id)
    const { workspaces } = await alice.api.rpc<{ workspaces: { id: string; name: string }[] }>('workspace.list')
    let bob: { id: string; repo: string } | undefined
    if (meta.second_member) {
      // A teammate joins as a collaborator with the admin's workspaces, as an invitation adds one, signed in
      // with GitHub as the e2e specs sign members in; the wizard's Repository step then links their own clone
      // (link.repo, its "Add remote").
      bobGateway = await startGateway(run, 'bob')
      const member = { name: 'bob', url: bobGateway.url, home: bobGateway.home, configDir: bobGateway.configDir, api: new GatewayClient(bobGateway.addr, bobGateway.token) }
      await join(alice, member, server, 'bob')
      const clone = await cloneRepo(path.join(run, 'repos'), repo, 'project-bob')
      await member.api.local('link.repo', { repo: clone, workspace_id: workspaces[0].id })
      bob = { id: await memberID(member), repo: clone }
      await installMock(member, bob.id)
    }
    const kids = childrenOf(process.pid).map((pid) => ({ pid, argv: cmdline(pid) }))
    const serverPid = kids.find((k) => k.argv.includes('serve') && k.argv.includes(server!.dataDir))?.pid
    const record = (g: { addr: string; url: string; token: string }): Gateway => {
      const pid = kids.find((k) => servesGateway(meta, k.pid, g.addr))?.pid
      if (!pid) throw new Error(`could not find the gateway ${g.addr} among this process's children: ${JSON.stringify(kids)}`)
      return { pid, addr: g.addr, url: g.url, token: g.token }
    }
    if (!serverPid) throw new Error(`could not find the server among this process's children: ${JSON.stringify(kids)}`)
    const state: State = {
      made_by: madeBy,
      run,
      supervisor_pid: process.pid,
      server: { pid: serverPid, addr: server.addr, data_dir: server.dataDir },
      gateway: record(gateway),
      member: { name: 'alice', id },
      workspace: workspaces[0],
      repo,
    }
    if (bob && bobGateway) state.bob = { gateway: record(bobGateway), member: { name: 'bob', id: bob.id }, repo: bob.repo }
    const tmp = path.join(run, 'state.json.tmp')
    writeFileSync(tmp, JSON.stringify(state, null, 2) + '\n', { mode: 0o600 })
    chownSync(tmp, ownerUid, ownerGid)
    execFileSync('mv', [tmp, path.join(run, 'state.json')])
    console.log(`ready: server ${server.addr}, gateway ${gateway.addr}, member ${id}, workspace ${workspaces[0].id}${state.bob ? `, bob ${state.bob.member.id} on gateway ${state.bob.gateway.addr}` : ''} (meta commit ${meta.commit})`)
  } catch (err) {
    console.error(`launch failed: ${redact(String((err as Error).stack ?? err), gateway?.token, bobGateway?.token)}`)
    await teardown()
    process.exit(1)
  }
}

async function doctor(runArg: string | undefined): Promise<void> {
  const { run, meta } = ownRun(runArg)
  const state = ownState(run)
  let failed = false
  const check = (ok: boolean, what: string) => {
    console.log(`${ok ? 'ok  ' : 'FAIL'} ${what}`)
    if (!ok) failed = true
  }
  const stopIfFailed = () => {
    if (!failed) return
    console.log(`not worth driving: fix the FAIL lines or run \`${helper} cleanup ${run}\` and launch again`)
    process.exit(1)
  }
  for (const [ok, what] of liveChecks(meta, state)) check(ok, what)
  const head = execFileSync('git', ['-C', meta.repo, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim()
  const built = commitOf(binaries().cli)
  check(head.startsWith(built) && meta.commit.startsWith(built), `dist/cloudfield is built from ${built}; checkout HEAD ${head.slice(0, 12)}; launched at ${meta.commit.slice(0, 12)}`)
  const dirty = execFileSync('git', ['-C', meta.repo, 'status', '--porcelain', '--', 'cmd', 'internal', 'web/src', 'go.mod', 'go.sum'], { encoding: 'utf8' }).trim()
  if (dirty) console.log(`note uncommitted changes under cmd/, internal/ or web/src: dist/ holds them only if \`make build\` ran after them`)
  // The bearer goes only to a gateway whose identity has held so far.
  stopIfFailed()
  const ask = async <T>(what: string, call: () => Promise<T>): Promise<T | undefined> => {
    try {
      return await call()
    } catch (err) {
      check(false, `${what}: ${redact(String(err), ...tokens(state))}`)
      return undefined
    }
  }
  let took = 0
  for (const { gateway, member } of people(state)) {
    const api = new GatewayClient(gateway.addr, gateway.token)
    const who = `${member.name}'s gateway`
    // capabilities already asks the backend for server.info (internal/webgate/api.go).
    const link = await ask(`${who}: local link.status`, () => api.local<{ linked: boolean; addr: string }>('link.status'))
    if (link) check(link.addr === state.server.addr, `${who} is linked to ${link.addr}, this run's server is ${state.server.addr}`)
    stopIfFailed()
    const caps = await ask(`${who}: GET /api/v1/capabilities`, async () => {
      const res = await fetch(`http://${gateway.addr}/api/v1/capabilities`, {
        headers: { authorization: `Bearer ${gateway.token}` }, signal: AbortSignal.timeout(10_000),
      })
      if (!res.ok) throw new Error(`${res.status} ${await res.text()}`)
      return res.json() as Promise<{ version: string; commit: string }>
    })
    if (caps) check(caps.commit === built, `${who} answers its token; it serves the dashboard of ${caps.version} (${caps.commit})`)
    stopIfFailed()
    const asked = Date.now()
    const info = await ask(`${who}: server.info`, () => api.rpc<{ server_version: string; member: { id: string; role: string } }>('server.info'))
    took = Math.max(took, Date.now() - asked)
    if (info) check(info.member.id === member.id, `${who} signs in as ${member.name} ${info.member.id} (${info.member.role}) on server ${info.server_version} in ${Date.now() - asked} ms`)
    stopIfFailed()
    const ws = await ask(`${who}: workspace.list`, () => api.rpc<{ workspaces: { id: string; name: string }[] }>('workspace.list'))
    if (ws) check(ws.workspaces.some((w) => w.id === state.workspace.id), `${member.name} reaches workspace ${state.workspace.name} ${state.workspace.id}`)
    stopIfFailed()
    const agents = await ask(`${who}: agent.list`, () => api.rpc<{ agents: { name: string; installed: boolean }[] }>('agent.list'))
    if (agents) check(agents.agents.some((a) => a.name === 'mock' && a.installed), `agent mock is installed for ${member.name}`)
  }
  let dockerOK = true
  try {
    docker(['info', '--format', '{{.ServerVersion}}'])
  } catch {
    dockerOK = false
  }
  check(dockerOK, `docker info answers on ${defaultSocket} (sessions need it)`)
  const load = Number(readFileSync('/proc/loadavg', 'utf8').split(' ')[0])
  const cpus = availableParallelism()
  if (load > cpus || took > 2000) {
    console.log(`note load average ${load} on ${cpus} CPUs, server.info took ${took} ms: pages can show \`Not connected\` or \`Loading session details…\` for a minute; wait until \`uptime\` drops below ${cpus}, then run doctor again`)
  }
  stopIfFailed()
  console.log('worth driving')
}

async function drive(runArg: string | undefined, script: string | undefined, rest: string[]): Promise<void> {
  const logging = playwrightLogging(process.env)
  if (logging) fail(`refusing to drive: ${logging}, and its lines carry the gateways' tokened URLs, which no redaction sees; unset it`)
  const { run, meta } = ownRun(runArg)
  const state = ownState(run)
  refuseUnlessLive(meta, state)
  await refuseUnlessLinked(state)
  if (!script) fail('name a drive script, for example drives/launch-session.ts')
  let viewport = 'desktop'
  let label = path.basename(script).replace(/\.[^.]+$/, '')
  for (let i = 0; i < rest.length; i += 2) {
    if (rest[i] === '--viewport') viewport = rest[i + 1]
    else if (rest[i] === '--label') label = rest[i + 1]
    else fail(`unknown drive flag ${rest[i]}`)
  }
  if (viewport !== 'desktop' && viewport !== 'phone') fail('--viewport is desktop or phone')
  if (!/^[A-Za-z0-9._-]+$/.test(label) || label.startsWith('.')) fail('--label is one name of letters, digits, `.`, `_` and `-`')
  const ownerProblem = ownedByCaller(meta.evidence, 'directory')
  if (ownerProblem) fail(`${ownerProblem}; refusing`)
  let out = ''
  for (let n = 1; !out; n++) {
    const candidate = path.join(meta.evidence, n === 1 ? `${label}-${viewport}` : `${label}-${viewport}-${n}`)
    try {
      mkdirSync(candidate, { mode: 0o700 })
      out = candidate
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code !== 'EEXIST') throw err
    }
  }
  console.log(`evidence  ${out}`)
  const secrets = tokens(state)
  const logFile = path.join(out, 'steps.log')
  const log = (line: string) => {
    const text = redact(`${new Date().toISOString()} ${line}`, ...secrets)
    console.log(text)
    writeFileSync(logFile, text + '\n', { flag: 'a' })
  }

  const pw = createRequire(path.join(repoRoot, 'web', 'package.json'))('@playwright/test')
  const device = viewport === 'desktop' ? pw.devices['Desktop Chrome'] : pw.devices['Pixel 7']
  const files = runFiles(run)
  const downloads = path.join(run, 'downloads')
  if (!existsSync(downloads)) mkdirSync(downloads, { mode: 0o700 })
  const browser = await pw.chromium.launch({ downloadsPath: downloads })
  // One context per member, so each keeps its own storage, as two people's browsers do.
  const openPage = async (prefix: string) => {
    const context = await browser.newContext({ ...device, colorScheme: 'dark', recordVideo: { dir: out, size: device.viewport } })
    // The same limits as web/playwright.config.ts.
    context.setDefaultTimeout(30_000)
    context.setDefaultNavigationTimeout(30_000)
    const opened = await context.newPage()
    opened.on('pageerror', (err: Error) => log(`pageerror ${prefix}${err.message}`))
    return opened
  }
  const page = await openPage('')
  const bobPage = state.bob ? await openPage('bob: ') : undefined
  const pages: [typeof page, string][] = [[page, ''], ...(bobPage ? [[bobPage, '-bob'] as [typeof page, string]] : [])]
  const values: Record<string, unknown> = {}
  const unreached: { entry: string; reason: string }[] = []
  const saveValues = () => writeFileSync(path.join(out, 'values.json'),
    JSON.stringify(values, (_, v) => (typeof v === 'string' ? redact(v, ...secrets) : v), 2) + '\n')
  let shots = 0
  let failed = false
  // What a drive does as one member: their page, their gateway, their CLI.
  const seat = ({ gateway, member }: Person, own: typeof page, prefix: string) => {
    const api = new GatewayClient(gateway.addr, gateway.token)
    return {
      page: own,
      open: async (query = '') => {
        await own.goto(query ? `${gateway.url}&${query}` : gateway.url)
      },
      rpc: <T>(method: string, params: unknown = {}) => api.rpc<T>(rpcMethod(method), params),
      local: <T>(verb: string, params: unknown = {}) => {
        if (!readOnlyLocal.has(verb)) throw new Error(`local('${verb}') is refused: it re-links the gateway, pushes, forwards or reaches an outside service; drives may call ${[...readOnlyLocal].join(', ')}`)
        return api.local<T>(verb, params)
      },
      cli: (...args: string[]) => {
        const res = spawnSync(helper, ['cli', run, '--as', member.name, '--', 'cloudfield', ...args], { encoding: 'utf8' })
        log(`cli ${prefix ? `--as ${member.name} ` : ''}cloudfield ${args.join(' ')} -> exit ${res.status}`)
        return { code: res.status, stdout: res.stdout, stderr: res.stderr }
      },
      shot: async (name: string) => {
        const base = path.join(out, `${String(++shots).padStart(2, '0')}-${prefix}${name}`)
        await own.screenshot({ path: `${base}.png` })
        writeFileSync(`${base}.aria.txt`, redact(await own.locator('body').ariaSnapshot(), ...secrets))
        log(`shot ${base}.png`)
      },
    }
  }
  const t = {
    ...seat(people(state)[0], page, ''),
    bob: state.bob && bobPage ? { ...seat(state.bob, bobPage, 'bob-'), member_id: state.bob.member.id, repo: state.bob.repo } : undefined,
    expect: pw.expect.configure({ timeout: 30_000 }),
    viewport,
    state: { member_id: state.member.id, workspace_id: state.workspace.id, server_addr: state.server.addr, repo: state.repo },
    file: (name: string) => confinedPath(files, name, 'write'),
    note: (key: string, value: unknown) => {
      values[key] = value
      saveValues()
    },
    unreached: (entry: string, reason: string) => {
      unreached.push({ entry, reason })
      values.unreached = unreached
      saveValues()
      log(`unreached: ${entry}: ${reason}`)
    },
    step: async (title: string, fn: () => Promise<void>) => {
      const started = Date.now()
      log(`step ${title}`)
      try {
        await fn()
        log(`  ok (${Date.now() - started} ms)`)
      } catch (err) {
        log(`  FAIL ${(err as Error).message}`)
        throw err
      }
    },
  }
  log(`drive ${path.resolve(script)} on ${viewport} (${device.viewport.width}x${device.viewport.height}, dark), run ${run}${state.bob ? ', members alice and bob' : ''}`)
  try {
    const mod = await import(path.resolve(script))
    await mod.default(t)
  } catch (err) {
    failed = true
    log(`drive failed: ${(err as Error).message}`)
    for (const [own, suffix] of pages) await own.screenshot({ path: path.join(out, `failure${suffix}.png`) }).catch(() => {})
  }
  try {
    for (const [own, suffix] of pages) {
      const video = own.video()
      await own.context().close()
      if (video) execFileSync('mv', [await video.path(), path.join(out, `video${suffix}.webm`)])
    }
    await browser.close()
  } finally {
    // Every file the drive left, whatever closing the browser did.
    let leaked: string[] = []
    try {
      const needles = secrets.map((s) => Buffer.from(s))
      leaked = readdirSync(out, { recursive: true, encoding: 'utf8' }).map((f) => path.join(out, f))
        .filter((file) => lstatSync(file).isFile() && needles.some((needle) => readFileSync(file).includes(needle)))
      for (const file of leaked) rmSync(file)
    } catch (err) {
      fail(`could not check ${out} for the gateway tokens (${String(err)}); treat that evidence as unsafe to share`)
    }
    if (leaked.length > 0) fail(`these files held a gateway token and were deleted: ${leaked.join(', ')}`)
  }
  const verdict = failed ? 'FAILED' : unreached.length > 0 ? `partial (${unreached.length} entry points unreached, listed in values.json)` : 'passed'
  log(`${verdict}; evidence in ${out}`)
  if (failed) process.exit(1)
}

// runOnTerminal runs argv under script(1), which gives it a pseudo terminal, and types send once the output ends in a "> " prompt.
async function runOnTerminal(argv: string[], send: string | undefined): Promise<{ status: number | null; stdout: string; stderr: string }> {
  const quote = (a: string) => `'${a.replaceAll("'", `'\\''`)}'`
  const child = spawn('script', ['-qefc', argv.map(quote).join(' '), '/dev/null'], { stdio: ['pipe', 'pipe', 'pipe'] })
  let out = ''
  let pending = send
  child.stdout.on('data', (chunk: Buffer) => {
    out += chunk.toString()
    if (pending !== undefined && out.endsWith('> ')) {
      child.stdin.write(`${pending}\n`)
      pending = undefined
    }
  })
  child.stderr.on('data', (chunk: Buffer) => { out += chunk.toString() })
  const timer = setTimeout(() => child.kill('SIGTERM'), 300_000)
  const status = await new Promise<number | null>((resolve) => child.on('close', resolve))
  clearTimeout(timer)
  return { status, stdout: out.replaceAll('\r', ''), stderr: '' }
}

async function cli(runArg: string | undefined, rest: string[]): Promise<void> {
  const { run, meta } = ownRun(runArg)
  const state = ownState(run)
  refuseUnlessLive(meta, state)
  await refuseUnlessLinked(state)
  const { as, pty, send, args } = confined(() => cliTarget(rest))
  const person = people(state).find((p) => p.member.name === as)
  if (!person) fail(`refusing --as ${as}: this run has no member ${as}; launch with --second-member for bob`)
  if (!allowedCommands.has(args[1] ?? '')) {
    fail(`refusing \`cloudfield ${args[1] ?? ''}\`: cli runs only the commands the feature map uses (${[...allowedCommands].join(', ')}). `
      + 'To allow another, check it takes no host path or outside address, add it to allowedCommands in cfv.ts and to the feature file that drives it')
  }
  if (args[1] === 'agent' && !allowedAgentCommands.has(args[2] ?? '')) {
    fail(`refusing \`cloudfield agent ${args[2] ?? ''}\`: cli runs only ${[...allowedAgentCommands].join(' and ')}`)
  }
  if (args[1] === 'member' && !allowedMemberCommands.has(args[2] ?? '')) {
    fail(`refusing \`cloudfield member ${args[2] ?? ''}\`: cli runs only ${[...allowedMemberCommands].join(' and ')}`)
  }
  if (args[1] === 'message' && args.some((a) => /^--?attach(=|$)/.test(a))) fail('refusing `cloudfield message --attach`: it uploads a file from this host, and no feature uses it')
  if (args[1] === 'export' || args[1] === 'import') {
    const files = runFiles(run)
    args.splice(1, args.length - 1, ...confined(() => exportImportArgs(args[1] as 'export' | 'import', args.slice(2), files)))
  }
  const home = path.join(run, as, 'home')
  const env = [
    `HOME=${home}`,
    `USERPROFILE=${home}`,
    `CLOUDFIELD_CONFIG_DIR=${path.join(run, as, 'config')}`,
    `GIT_CONFIG_GLOBAL=${path.join(home, '.gitconfig')}`,
    'GIT_CONFIG_NOSYSTEM=1',
    'SSH_AUTH_SOCK=',
    'CLOUDFIELD_NO_UPDATE_CHECK=1',
    `PATH=${path.join(run, 'bin')}:/usr/bin:/bin`,
    'TERM=dumb',
  ]
  // env changes directory after sudo: root may have made the clone's parents unsearchable to you.
  const argv = asRoot(meta, ['env', '-i', '-C', person.repo, ...env, ...args])
  const res = pty ? await runOnTerminal(argv, send) : spawnSync(argv[0], argv.slice(1), { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'], timeout: 300_000 })
  // A file the CLI wrote as root (mode 600) goes back to you, so copy-file, a drive's upload and cleanup can read it.
  const out = args[1] === 'export' && args.includes('--out') ? args[args.indexOf('--out') + 1] : undefined
  if (out && meta.sudo && existsSync(out) && lstatSync(out).isFile() && lstatSync(out).uid !== uid) {
    const owned = spawnSync('sudo', ['-n', 'chown', '-h', `${meta.owner.uid}:${meta.owner.gid}`, out], { encoding: 'utf8' })
    if (owned.status !== 0) console.error(`control-cloudfield: chown ${out} back to you failed: ${owned.stderr.trim()}`)
  }
  const output = redact((res.stdout ?? '') + (res.stderr ?? ''), ...tokens(state))
  process.stdout.write(output)
  const entry = `${as === 'alice' ? '' : as}$ ${redact(args.join(' '), ...tokens(state))}\n${output}${output.endsWith('\n') || output === '' ? '' : '\n'}[exit ${res.status}]\n\n`
  writeFileSync(path.join(meta.evidence, 'cli-transcript.txt'), entry, { flag: 'a', mode: 0o600 })
  process.exit(res.status ?? 1)
}

// A stand-in claude makes Claude Code count as installed, so it changes New session's agent list: only the sign-in recipe asks for it.
function standIn(runArg: string | undefined, name: string | undefined): void {
  const { run, meta } = ownRun(runArg)
  const state = ownState(run)
  refuseUnlessLive(meta, state)
  if (name !== 'claude') fail('usage: control-cloudfield stand-in <run> claude')
  const bin = path.join(state.server.data_dir, 'homes', state.member.id, '.local', 'bin')
  const argv = asRoot(meta, ['install', '-m', '755', path.join(skillDir, 'stand-ins', 'claude'), path.join(bin, 'claude')])
  const res = spawnSync(argv[0], argv.slice(1), { encoding: 'utf8' })
  if (res.status !== 0) fail(`${argv.join(' ')}: ${res.stderr}`)
  console.log(`installed the stand-in claude at ${path.join(bin, 'claude')}`)
}

// Copies one file from a run's files/ to another run's, both launched by you, never replacing one.
function copyFile(fromArg: string | undefined, name: string | undefined, toArg: string | undefined): void {
  if (!name || !toArg) fail('usage: control-cloudfield copy-file <from-run> <file-name> <to-run>')
  const from = ownRun(fromArg)
  const to = ownRun(toArg)
  if (from.run === to.run) fail('copy-file copies between two runs; name another run')
  const src = confined(() => confinedPath(runFiles(from.run), name, 'read'))
  const dst = path.join(runFiles(to.run), path.basename(src))
  confined(() => copyFileSync(src, dst, constants.COPYFILE_EXCL))
  chmodSync(dst, 0o600)
  console.log(`copied ${src} to ${dst}`)
}

// launch's own abort passes pinned: it already chose the socket, and a context switched since must not stop its cleanup.
async function cleanup(runArg: string | undefined, pinned = false): Promise<void> {
  const { run, meta } = ownRun(runArg)
  let launcher = recordedAlive(path.join(run, 'launching'))
  // A killed launch whose parent never reaps it stays in /proc as a zombie; it is as gone as a reaped one.
  if (launcher !== undefined && zombie(launcher)) launcher = undefined
  if (launcher !== undefined && launcher !== process.pid) {
    fail(`launch ${launcher} is still starting ${run}; wait for it to finish or fail (the stack gets 180 s after the mock agent and the member seeder build), `
      + `or stop it with \`kill -INT ${launcher}\` or \`kill -TERM ${launcher}\` and it cleans up after itself`)
  }
  if (!pinned) pinDocker()
  // A launch killed during the build leaves go running, and go would write into the run after its removal.
  const build = recordedAlive(path.join(run, 'build.pid'))
  if (build !== undefined && launcher === undefined) {
    console.log(`stopping the go build of the dead launch (process group ${build})`)
    await stopGroup(build)
  }
  const root = (argv: string[]) => {
    const full = asRoot(meta, argv)
    return spawnSync(full[0], full.slice(1), { encoding: 'utf8' })
  }
  const pidFile = path.join(run, 'supervisor.pid')
  // A launch that started the stack (stack.log exists) just before it stopped: the stack writes its pid first thing.
  for (const until = Date.now() + 10_000; existsSync(path.join(run, 'stack.log')) && !existsSync(pidFile) && Date.now() < until;) {
    await new Promise((resolve) => setTimeout(resolve, 200))
  }
  const supervisor = existsSync(pidFile) ? Number(readFileSync(pidFile, 'utf8')) : 0
  const state = existsSync(path.join(run, 'state.json')) ? ownState(run) : undefined
  const ours = (pid: number, ...words: string[]) => pid > 0 && alive(pid) && words.every((w) => cmdline(pid).includes(w))
  const left: string[] = []
  if (ours(supervisor, 'stack', run)) {
    // Its children, read now: if it has to be killed, they are stopped by hand.
    const kids = childrenOf(supervisor)
      .filter((pid) => !state || !people(state).some((p) => p.gateway.pid === pid))
      .map((pid) => ({ pid, argv: cmdline(pid) }))
    console.log(`stopping the stack (pid ${supervisor}); it stops the gateways, the server and their containers`)
    root(['kill', '-TERM', String(supervisor)])
    const deadline = Date.now() + 120_000
    while (alive(supervisor) && Date.now() < deadline) await new Promise((resolve) => setTimeout(resolve, 500))
    if (alive(supervisor)) {
      console.log(`the stack did not stop in 120 s; killing pid ${supervisor}`)
      root(['kill', '-KILL', String(supervisor)])
    }
    for (const kid of kids) {
      if (alive(kid.pid) && cmdline(kid.pid).join('\0') === kid.argv.join('\0')) {
        console.log(`killing ${kid.argv.slice(0, 2).join(' ')} (pid ${kid.pid}), left by the stack`)
        root(['kill', '-KILL', String(kid.pid)])
      }
    }
  }
  const procs = state ? [
    { what: 'server', pid: state.server.pid, matches: () => ours(state.server.pid, 'serve', '--data-dir', state.server.data_dir) },
    ...people(state).map(({ gateway, member }) => ({ what: `${member.name}'s gateway`, pid: gateway.pid, matches: () => servesGateway(meta, gateway.pid, gateway.addr) })),
  ] : []
  for (const { what, pid, matches } of procs) {
    if (matches()) {
      console.log(`killing the ${what} left behind (pid ${pid})`)
      root(['kill', '-KILL', String(pid)])
    }
  }
  const stillOurs = () => [
    ...(ours(supervisor, 'stack', run) ? [supervisor] : []),
    ...procs.filter((proc) => proc.matches()).map(({ pid }) => pid),
  ]
  for (const until = Date.now() + 5000; stillOurs().length > 0 && Date.now() < until;) await new Promise((resolve) => setTimeout(resolve, 200))
  for (const pid of stillOurs()) left.push(`process ${pid} (${cmdline(pid).slice(0, 3).join(' ')})`)
  if (!left.length) {
    try {
      stopRunVMs(run, root)
    } catch (err) {
      left.push(String(err))
    }
  }

  try {
    for (const id of listNames(['ps', '-aq', '--filter', 'label=cloudfield.managed=true'])) {
      const sources = docker(['inspect', '--format', '{{range .Mounts}}{{.Source}} {{end}}', id]).split(' ')
      if (!sources.some((s) => s === run || s.startsWith(`${run}/`))) continue
      console.log(`removing container ${id}: it mounts ${run}`)
      const res = spawnSync('docker', ['rm', '-f', id], { encoding: 'utf8', env: dockerEnv() })
      if (res.status !== 0) left.push(`container ${id}: ${res.stderr.trim()}`)
    }
    if (state) left.push(...removeOwnImages(people(state).map((p) => p.member.id)))
    // A subpath mount leaves one named volume per base directory, bound to a path in this run's data dir. Only those go, and only
    // once nothing else is left: a run kept on failure keeps its volumes, though a failed removal can leave some gone; a rerun removes the rest.
    if (left.length === 0) {
      for (const volume of listNames(['volume', 'ls', '-q', '--filter', 'label=cloudfield.managed=true'])) {
        const device = docker(['volume', 'inspect', '--format', '{{index .Options "device"}}', volume]).trim()
        if (!device.startsWith(`${run}/`)) continue
        console.log(`removing volume ${volume}: it binds ${device}`)
        const res = spawnSync('docker', ['volume', 'rm', volume], { encoding: 'utf8', env: dockerEnv() })
        if (res.status !== 0) left.push(`volume ${volume}: ${res.stderr.trim()}`)
      }
    }
  } catch (err) {
    left.push(`Docker could not be asked (${((err as { stderr?: string }).stderr ?? String(err)).trim()}); containers and images of this run may remain`)
  }

  if (state) dropClaims([state.server.addr, ...people(state).map((p) => p.gateway.addr)].map((a) => a.split(':')[1]), supervisor, (file) => root(['rm', '-f', file]))

  // Losing a log copy is reported; it never keeps the run's processes or directory alive.
  for (const name of ['server.log', 'stack.log']) {
    const file = path.join(run, name)
    try {
      if (existsSync(file)) writeFileSync(path.join(meta.evidence, name), redact(readFileSync(file, 'utf8'), ...tokens(state)), { mode: 0o600 })
    } catch (err) {
      console.error(`evidence: could not copy ${file} to ${meta.evidence}: ${String(err)}`)
    }
  }
  // Export files hold test data only; they are part of the proof.
  const files = path.join(run, 'files')
  if (existsSync(files) && !ownedByCaller(files, 'directory')) {
    const kept = path.join(meta.evidence, 'files')
    for (const entry of readdirSync(files).filter((e) => lstatSync(path.join(files, e)).isFile())) {
      try {
        mkdirSync(kept, { recursive: true, mode: 0o700 })
        copyFileSync(path.join(files, entry), path.join(kept, entry))
      } catch (err) {
        left.push(`files/${entry} was not copied to ${kept}: ${(err as Error).message}`)
      }
    }
  }
  if (left.length > 0) {
    console.error(`control-cloudfield: cleanup is not finished; kept ${run} so it can run again. Left:\n${left.map((l) => `  - ${l}\n`).join('')}Fix the cause and run \`${helper} cleanup ${run}\` again.`)
    process.exit(1)
  }
  // meta.json goes last, so a removal that fails leaves a run cleanup can act on again.
  const removeAllButMeta = () => root(['rm', '-rf', '--one-file-system', ...readdirSync(run).filter((e) => e !== 'meta.json').map((e) => path.join(run, e))])
  let removed = removeAllButMeta()
  if (removed.status !== 0 && !meta.sudo) {
    // A session container leaves root-owned files in the clone and the member's home.
    try {
      await reclaimOwnership(run, standardImage)
    } catch (err) {
      console.error(`handing ${run} back to you failed: ${String(err)}`)
    }
    removed = removeAllButMeta()
  }
  if (removed.status !== 0) fail(`could not remove everything in ${run}; kept it and its meta.json; fix the cause and run \`${helper} cleanup ${run}\` again:\n${removed.stderr}`)
  removed = root(['rm', '-rf', '--one-file-system', run])
  if (removed.status !== 0 || existsSync(run)) fail(`could not remove ${run}: ${removed.stderr}; fix the cause, then remove it by hand (its meta.json is gone, so cleanup refuses it)`)
  console.log(`removed ${run}`)
  const rootOwned = spawnSync('find', [meta.repo, '-xdev', '-path', path.join(meta.repo, '.git'), '-prune', '-o', '-uid', '0', '-print', '-quit'], { encoding: 'utf8' }).stdout.trim()
  console.log(rootOwned ? `WARNING root-owned file in the checkout: ${rootOwned}` : `no root-owned file in ${meta.repo}`)
  console.log(`evidence kept in ${meta.evidence}:`)
  for (const entry of readdirSync(meta.evidence)) console.log(`  ${entry}`)
}

const [command, ...args] = process.argv.slice(2)
switch (command) {
  case 'launch': await launch(args); break
  case 'stack': await stack(args[0]); break
  case 'doctor': await doctor(args[0]); break
  case 'drive': await drive(args[0], args[1], args.slice(2)); break
  case 'cli': await cli(args[0], args.slice(1)); break
  case 'copy-file': copyFile(args[0], args[1], args[2]); break
  case 'stand-in': standIn(args[0], args[1]); break
  case 'cleanup': await cleanup(args[0]); break
  default:
    fail('usage: control-cloudfield launch [--second-member] [--scripted-assistant] | doctor <run> | drive <run> <script> [--viewport desktop|phone] [--label name] | cli <run> [--as alice|bob] [--pty|--send <text>] -- cloudfield <args> | copy-file <from-run> <file-name> <to-run> | stand-in <run> claude | cleanup <run>')
}
