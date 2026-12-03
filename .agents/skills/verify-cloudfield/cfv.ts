#!/usr/bin/env bun
// The verify-cloudfield helper. Run it through ./control-cloudfield; SKILL.md
// documents every subcommand.

import { execFileSync, spawn, spawnSync } from 'node:child_process'
import {
  accessSync, chmodSync, chownSync, closeSync, constants, copyFileSync, existsSync, mkdirSync,
  openSync, readFileSync, readdirSync, symlinkSync, writeFileSync,
} from 'node:fs'
import { createConnection } from 'node:net'
import { availableParallelism, tmpdir } from 'node:os'
import path from 'node:path'
import { createRequire } from 'node:module'

import { GatewayClient } from '../../../web/e2e/harness/client'
import { removeContainers, removeMemberImages, removeUpdaters, runContainer, terminalContainer } from '../../../web/e2e/harness/docker'
import { startGateway } from '../../../web/e2e/harness/gateway'
import { seedRepo } from '../../../web/e2e/harness/git'
import { binaries, repoRoot } from '../../../web/e2e/harness/paths'
import { dockerReachable, standardImage, startServer } from '../../../web/e2e/harness/server'
import { memberID, seedWorkspace } from '../../../web/e2e/harness/setup'

const skillDir = import.meta.dir
const helper = path.join(skillDir, 'control-cloudfield')
const madeBy = 'verify-cloudfield'
const runPattern = /^\/tmp\/cfv-[A-Za-z0-9]{6}$/
const evidenceRoot = '/tmp/cloudfield-verify-evidence'
const claimsDir = '/tmp/aether-e2e-ports'
const sharedNetworks = ['aether-agents', 'aether-egress']
const publishedStandardRepo = 'ghcr.io/3xdevops/aether-standard'
const testRunPrefixes = ['/tmp/cfv-', path.join(tmpdir(), 'aether-e2e-')]
const refusedCommands = new Set([
  'link', 'init', 'gui', 'update', 'server', 'login', 'logout', 'edge', 'edge-ssh',
  'servers', 'daemon', 'mcp', 'github', 'slack',
])

interface Meta {
  made_by: string
  run: string
  repo: string
  evidence: string
  owner: { uid: number; gid: number }
  sudo: boolean
  commit: string
  baseline: { networks: string[]; images: string[] }
}

interface State {
  made_by: string
  run: string
  supervisor_pid: number
  server: { pid: number; addr: string; data_dir: string }
  gateway: { pid: number; addr: string; url: string; token: string }
  member: { name: string; id: string }
  workspace: { id: string; name: string }
  repo: string
}

function fail(message: string): never {
  console.error(`control-cloudfield: ${message}`)
  process.exit(1)
}

function readJSON<T>(file: string): T {
  return JSON.parse(readFileSync(file, 'utf8')) as T
}

function redact(text: string, token?: string): string {
  const out = token ? text.replaceAll(token, '[token]') : text
  return out.replace(/token=[^&\s"'<>]+/g, 'token=[token]')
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

function docker(args: string[]): string {
  return execFileSync('docker', args, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'], timeout: 60_000 }).trim()
}

function commitOf(binary: string): string {
  const out = execFileSync(binary, ['version'], { encoding: 'utf8' }).trim()
  const match = out.match(/\(([0-9a-f]+)\)\s*$/)
  if (!match) fail(`cannot read the commit from \`${binary} version\`: ${out}`)
  return match[1]
}

// Any run directory a subcommand acts on must be one `launch` made, so the
// helper can never be pointed at a server it did not start.
function ownRun(run: string | undefined): { run: string; meta: Meta } {
  if (!run) fail('name the run directory that `launch` printed, for example /tmp/cfv-Ab12Cd')
  const resolved = path.resolve(run)
  if (!runPattern.test(resolved)) fail(`${resolved} is not a run directory this helper made (/tmp/cfv-XXXXXX); refusing`)
  const metaFile = path.join(resolved, 'meta.json')
  if (!existsSync(metaFile)) fail(`${metaFile} is missing: ${resolved} was not made by \`control-cloudfield launch\`; refusing`)
  const meta = readJSON<Meta>(metaFile)
  if (meta.made_by !== madeBy || meta.run !== resolved) fail(`${metaFile} does not describe ${resolved}; refusing`)
  return { run: resolved, meta }
}

function ownState(run: string): State {
  const file = path.join(run, 'state.json')
  if (!existsSync(file)) fail(`${file} is missing: the instance never became ready; read ${run}/stack.log, then run cleanup`)
  const state = readJSON<State>(file)
  if (state.made_by !== madeBy || state.run !== run) fail(`${file} does not describe ${run}; refusing`)
  return state
}

function asRoot(meta: Meta, argv: string[]): string[] {
  return meta.sudo ? ['sudo', '-n', ...argv] : argv
}

// The server lstat's <DockerRootDir>/engine-id before it admits a launch
// (internal/runtime/docker_disk.go verifyLocalDocker); a stock Docker keeps
// that file readable by root only.
function needsSudo(): boolean {
  if (process.getuid?.() === 0) return false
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

// Evidence that a Cloudfield server this helper did not start uses the
// daemon. SKILL.md, "The hard rule", says what each sign would let the
// private server break.
async function otherServers(): Promise<string[]> {
  const found: string[] = []
  for (const id of listNames(['ps', '-aq', '--filter', 'label=aether.managed=true'])) {
    const [name, ...sources] = docker(['inspect', '--format', '{{.Name}}{{range .Mounts}}{{"\\n"}}{{.Source}}{{end}}', id]).split('\n')
    if (!sources.some((s) => testRunPrefixes.some((p) => s.startsWith(p)))) {
      found.push(`container ${name.replace(/^\//, '')} carries aether.managed=true and mounts nothing under ${testRunPrefixes.map((p) => p + '*').join(' or ')}`)
    }
  }
  for (const image of listNames(['images', publishedStandardRepo, '--format', '{{.Repository}}:{{.Tag}}'])) {
    found.push(`image ${image} is present; the private server's image sweep would untag it unless a container uses it`)
  }
  if (listNames(['network', 'ls', '--format', '{{.Name}}']).includes('aether-egress')) {
    for (const gateway of docker(['network', 'inspect', 'aether-egress', '--format', '{{range .IPAM.Config}}{{.Gateway}} {{end}}']).split(' ')) {
      if (/^\d+\.\d+\.\d+\.\d+$/.test(gateway) && await answers(gateway, 3128)) {
        found.push(`something listens on ${gateway}:3128, the egress proxy address on network aether-egress`)
      }
    }
  }
  return found
}

async function launch(): Promise<void> {
  const bins = binaries()
  const head = execFileSync('git', ['-C', repoRoot, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim()
  for (const binary of [bins.cli, bins.server]) {
    const commit = commitOf(binary)
    if (!head.startsWith(commit)) fail(`${binary} is built from ${commit}, the checkout is at ${head.slice(0, 9)}; run \`make build\` first`)
  }
  try {
    docker(['info', '--format', '{{.ServerVersion}}'])
  } catch (err) {
    fail(`docker info failed, and every session needs a Docker daemon:\n${(err as { stderr?: string }).stderr ?? String(err)}`)
  }
  const others = await otherServers()
  if (others.length > 0) {
    fail(`refusing to launch: this Docker daemon shows a Cloudfield server this helper did not start:\n${others.map((o) => `  - ${o}\n`).join('')}`
      + 'A private server on the same daemon can untag that server\'s standard image and take over its egress proxy, so its sessions could break. '
      + 'Run this skill on a machine or session sandbox whose Docker daemon holds nothing else. '
      + `If a listed image is your own and no server uses it, remove it with \`docker rmi <image>\` and launch again.`)
  }
  const sudo = needsSudo()
  if (sudo && spawnSync('sudo', ['-n', 'true']).status !== 0) {
    fail('the server must read Docker\'s engine-id, which only root can read here, and `sudo -n true` failed: run this as root or allow sudo without a password')
  }

  const run = execFileSync('mktemp', ['-d', '/tmp/cfv-XXXXXX'], { encoding: 'utf8' }).trim()
  const evidence = path.join(evidenceRoot, path.basename(run))
  mkdirSync(evidence, { recursive: true })
  const meta: Meta = {
    made_by: madeBy,
    run,
    repo: repoRoot,
    evidence,
    owner: { uid: process.getuid?.() ?? 0, gid: process.getgid?.() ?? 0 },
    sudo,
    commit: head.slice(0, 9),
    baseline: {
      networks: listNames(['network', 'ls', '--format', '{{.Name}}']).filter((n) => sharedNetworks.includes(n)),
      images: listNames(['images', '--format', '{{.Repository}}:{{.Tag}}']).filter((i) => i === standardImage),
    },
  }
  writeFileSync(path.join(run, 'meta.json'), JSON.stringify(meta, null, 2) + '\n')
  console.log(`run       ${run}`)
  console.log(`evidence  ${evidence}`)

  const bin = path.join(run, 'bin')
  mkdirSync(bin)
  symlinkSync(bins.cli, path.join(bin, 'cloudfield'))
  symlinkSync(bins.server, path.join(bin, 'cloudfield-server'))
  console.log('building the mock agent (go build ./internal/acphost/acpmock/agent)')
  const build = spawnSync('go', ['build', '-o', path.join(bin, 'acp-mock'), './internal/acphost/acpmock/agent'], {
    cwd: repoRoot, env: { ...process.env, CGO_ENABLED: '0' }, stdio: 'inherit',
  })
  if (build.status !== 0) fail(`go build of the mock agent failed; run \`${helper} cleanup ${run}\``)

  const log = openSync(path.join(run, 'stack.log'), 'a')
  const portBase = 10000 + Math.floor(Math.random() * 30) * 500
  const env = [
    `PATH=${path.dirname(process.execPath)}:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin`,
    `HOME=${path.join(run, 'home')}`,
    'BUN_RUNTIME_TRANSPILER_CACHE_PATH=0',
    `CLOUDFIELD_E2E_PORT_BASE=${portBase}`,
    'AETHER_NO_UPDATE_CHECK=1',
    `CFV_OWNER=${meta.owner.uid}:${meta.owner.gid}`,
  ]
  const argv = asRoot(meta, ['env', '-i', ...env, process.execPath, path.join(skillDir, 'cfv.ts'), 'stack', run])
  console.log(`starting the stack${sudo ? ' as root (sudo -n)' : ''}; log: ${run}/stack.log`)
  const child = spawn(argv[0], argv.slice(1), { detached: true, stdio: ['ignore', log, log] })
  child.unref()
  closeSync(log)

  const deadline = Date.now() + 180_000
  const stateFile = path.join(run, 'state.json')
  while (!existsSync(stateFile)) {
    if (child.exitCode !== null || Date.now() > deadline) {
      const tail = readFileSync(path.join(run, 'stack.log'), 'utf8').split('\n').slice(-30).join('\n')
      fail(`the stack did not become ready:\n${redact(tail)}\nrun \`${helper} cleanup ${run}\``)
    }
    await new Promise((resolve) => setTimeout(resolve, 500))
  }
  const state = ownState(run)
  console.log(`server    ${state.server.addr} (pid ${state.server.pid}, data ${state.server.data_dir})`)
  console.log(`gateway   ${state.gateway.addr} (pid ${state.gateway.pid}); its tokened URL stays in ${stateFile}`)
  console.log(`member    ${state.member.name} ${state.member.id}`)
  console.log(`workspace ${state.workspace.name} ${state.workspace.id}, clone ${state.repo}`)
  console.log(`agent     mock (the acpmock agent, Enhanced mode)`)
  console.log(`next: ${helper} doctor ${run}`)
}

async function stack(run: string): Promise<void> {
  const meta = readJSON<Meta>(path.join(run, 'meta.json'))
  const [uid, gid] = (process.env.CFV_OWNER ?? '0:0').split(':').map(Number)
  writeFileSync(path.join(run, 'supervisor.pid'), String(process.pid))
  const serverLog = path.join(run, 'server.log')
  let server: Awaited<ReturnType<typeof startServer>> | undefined
  let gateway: Awaited<ReturnType<typeof startGateway>> | undefined
  let flush: ReturnType<typeof setInterval> | undefined

  const teardown = async () => {
    if (flush) clearInterval(flush)
    let containers: string[] = []
    let members: string[] = []
    if (gateway) {
      const api = new GatewayClient(gateway.addr, gateway.token)
      try {
        const listed = await api.rpc<{ members: { id: string }[] }>('member.list')
        const { runs } = await api.rpc<{ runs: { id: string }[] | null }>('run.list')
        members = listed.members.map((m) => m.id)
        containers = [...members.map(terminalContainer), ...(runs ?? []).map((r) => runContainer(r.id))]
      } catch (err) {
        console.error(`teardown: asking the server what it owns failed: ${redact(String(err), gateway.token)}`)
      }
      await gateway.stop()
    }
    if (server) {
      await server.stop()
      writeFileSync(serverLog, server.output(), { mode: 0o644 })
    }
    if (dockerReachable()) {
      await removeContainers(containers)
      await removeUpdaters(members)
      await removeMemberImages(members)
    }
    if (existsSync(claimsDir)) {
      for (const port of readdirSync(claimsDir)) {
        const file = path.join(claimsDir, port)
        try {
          if (readFileSync(file, 'utf8') === String(process.pid)) execFileSync('rm', ['-f', file])
        } catch {
          // Another run's claim changed under us; it is not ours.
        }
      }
    }
    console.log('teardown: done')
  }

  try {
    server = await startServer(run)
    const started = server
    flush = setInterval(() => writeFileSync(serverLog, started.output(), { mode: 0o644 }), 2000)
    gateway = await startGateway(run, 'alice')
    const alice = { name: 'alice', url: gateway.url, home: gateway.home, api: new GatewayClient(gateway.addr, gateway.token) }
    const repo = await seedRepo(path.join(run, 'repos'), 'project')
    await seedWorkspace(alice, server.addr, repo)
    const id = await memberID(alice)
    const bin = path.join(server.memberHome(id), '.local', 'bin')
    mkdirSync(bin, { recursive: true })
    copyFileSync(path.join(run, 'bin', 'acp-mock'), path.join(bin, 'acp-mock'))
    chmodSync(path.join(bin, 'acp-mock'), 0o755)
    await alice.api.rpc('agent.register', {
      definition: { name: 'mock', executable: 'acp-mock', tui_args: ['acp-mock'], headless_args: ['acp-mock'], acp_args: ['acp-mock'] },
    })
    const { workspaces } = await alice.api.rpc<{ workspaces: { id: string; name: string }[] }>('workspace.list')
    const kids = childrenOf(process.pid).map((pid) => ({ pid, argv: cmdline(pid) }))
    const serverPid = kids.find((k) => k.argv.includes('serve') && k.argv.includes(server!.dataDir))?.pid
    const gatewayPid = kids.find((k) => k.argv.includes('gui') && k.argv.includes(gateway!.addr.split(':')[1]))?.pid
    if (!serverPid || !gatewayPid) throw new Error(`could not find the server and gateway among this process's children: ${JSON.stringify(kids)}`)
    const state: State = {
      made_by: madeBy,
      run,
      supervisor_pid: process.pid,
      server: { pid: serverPid, addr: server.addr, data_dir: server.dataDir },
      gateway: { pid: gatewayPid, addr: gateway.addr, url: gateway.url, token: gateway.token },
      member: { name: 'alice', id },
      workspace: workspaces[0],
      repo,
    }
    const tmp = path.join(run, 'state.json.tmp')
    writeFileSync(tmp, JSON.stringify(state, null, 2) + '\n', { mode: 0o600 })
    chownSync(tmp, uid, gid)
    execFileSync('mv', [tmp, path.join(run, 'state.json')])
    console.log(`ready: server ${server.addr}, gateway ${gateway.addr}, member ${id}, workspace ${workspaces[0].id} (meta commit ${meta.commit})`)
  } catch (err) {
    console.error(`launch failed: ${redact(String((err as Error).stack ?? err), gateway?.token)}`)
    await teardown()
    process.exit(1)
  }

  const stop = async () => {
    await teardown()
    process.exit(0)
  }
  process.on('SIGTERM', stop)
  process.on('SIGINT', stop)
}

async function doctor(runArg: string | undefined): Promise<void> {
  const { run, meta } = ownRun(runArg)
  const state = ownState(run)
  let failed = false
  const check = (ok: boolean, what: string) => {
    console.log(`${ok ? 'ok  ' : 'FAIL'} ${what}`)
    if (!ok) failed = true
  }
  const has = (pid: number, ...words: string[]) => alive(pid) && words.every((w) => cmdline(pid).includes(w))
  check(has(state.supervisor_pid, path.join(skillDir, 'cfv.ts'), 'stack', run), `supervisor pid ${state.supervisor_pid} runs cfv.ts stack ${run}`)
  check(has(state.server.pid, 'serve', '--data-dir', state.server.data_dir, '--addr', state.server.addr),
    `server pid ${state.server.pid} serves ${state.server.addr} from ${state.server.data_dir}`)
  check(has(state.gateway.pid, 'gui', '--json', state.gateway.addr.split(':')[1]), `gateway pid ${state.gateway.pid} serves ${state.gateway.addr}`)
  const head = execFileSync('git', ['-C', meta.repo, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim()
  const built = commitOf(binaries().cli)
  check(head.startsWith(built) && built === meta.commit, `dist/aether is built from ${built}; checkout HEAD ${head.slice(0, 9)}; launched at ${meta.commit}`)
  const dirty = execFileSync('git', ['-C', meta.repo, 'status', '--porcelain', '--', 'cmd', 'internal', 'web/src', 'go.mod', 'go.sum'], { encoding: 'utf8' }).trim()
  if (dirty) console.log(`note uncommitted changes under cmd/, internal/ or web/src: dist/ holds them only if \`make build\` ran after them`)
  const api = new GatewayClient(state.gateway.addr, state.gateway.token)
  const ask = async <T>(what: string, call: () => Promise<T>): Promise<T | undefined> => {
    try {
      return await call()
    } catch (err) {
      check(false, `${what}: ${redact(String(err), state.gateway.token)}`)
      return undefined
    }
  }
  const caps = await ask('GET /api/v1/capabilities', async () => {
    const res = await fetch(`http://${state.gateway.addr}/api/v1/capabilities`, {
      headers: { authorization: `Bearer ${state.gateway.token}` }, signal: AbortSignal.timeout(10_000),
    })
    if (!res.ok) throw new Error(`${res.status} ${await res.text()}`)
    return res.json() as Promise<{ version: string; commit: string }>
  })
  if (caps) check(caps.commit === built, `gateway answers this run's token; it serves the dashboard of ${caps.version} (${caps.commit})`)
  const link = await ask('local link.status', () => api.local<{ linked: boolean; addr: string }>('link.status'))
  if (link) check(link.addr === state.server.addr, `gateway is linked to ${link.addr}, this run's server is ${state.server.addr}`)
  const asked = Date.now()
  const info = await ask('server.info', () => api.rpc<{ server_version: string; member: { id: string; role: string } }>('server.info'))
  const took = Date.now() - asked
  if (info) check(info.member.id === state.member.id, `signed in as ${state.member.name} ${info.member.id} (${info.member.role}) on server ${info.server_version} in ${took} ms`)
  const ws = await ask('workspace.list', () => api.rpc<{ workspaces: { id: string; name: string }[] }>('workspace.list'))
  if (ws) check(ws.workspaces.some((w) => w.id === state.workspace.id), `workspace ${state.workspace.name} ${state.workspace.id} exists`)
  const agents = await ask('agent.list', () => api.rpc<{ agents: { name: string; installed: boolean }[] }>('agent.list'))
  if (agents) check(agents.agents.some((a) => a.name === 'mock' && a.installed), 'agent mock is installed')
  let dockerOK = true
  try {
    docker(['info', '--format', '{{.ServerVersion}}'])
  } catch {
    dockerOK = false
  }
  check(dockerOK, 'docker info answers (sessions need it)')
  const load = Number(readFileSync('/proc/loadavg', 'utf8').split(' ')[0])
  const cpus = availableParallelism()
  if (load > cpus || took > 2000) {
    console.log(`note load average ${load} on ${cpus} CPUs, server.info took ${took} ms: pages can show \`Not connected\` or \`Loading session details…\` for a minute; wait until \`uptime\` drops below ${cpus}, then run doctor again`)
  }
  if (failed) {
    console.log(`not worth driving: fix the FAIL lines or run \`${helper} cleanup ${run}\` and launch again`)
    process.exit(1)
  }
  console.log('worth driving')
}

async function drive(runArg: string | undefined, script: string | undefined, rest: string[]): Promise<void> {
  const { run, meta } = ownRun(runArg)
  const state = ownState(run)
  if (!script) fail('name a drive script, for example drives/launch-session.ts')
  let viewport = 'desktop'
  let label = path.basename(script).replace(/\.[^.]+$/, '')
  for (let i = 0; i < rest.length; i += 2) {
    if (rest[i] === '--viewport') viewport = rest[i + 1]
    else if (rest[i] === '--label') label = rest[i + 1]
    else fail(`unknown drive flag ${rest[i]}`)
  }
  if (viewport !== 'desktop' && viewport !== 'phone') fail('--viewport is desktop or phone')
  let out = path.join(meta.evidence, `${label}-${viewport}`)
  for (let n = 2; existsSync(out); n++) out = path.join(meta.evidence, `${label}-${viewport}-${n}`)
  mkdirSync(out, { recursive: true })
  console.log(`evidence  ${out}`)
  const token = state.gateway.token
  const logFile = path.join(out, 'steps.log')
  const log = (line: string) => {
    const text = redact(`${new Date().toISOString()} ${line}`, token)
    console.log(text)
    writeFileSync(logFile, text + '\n', { flag: 'a' })
  }

  const pw = createRequire(path.join(repoRoot, 'web', 'package.json'))('@playwright/test')
  const device = viewport === 'desktop' ? pw.devices['Desktop Chrome'] : pw.devices['Pixel 7']
  const browser = await pw.chromium.launch()
  const context = await browser.newContext({ ...device, colorScheme: 'dark', recordVideo: { dir: out, size: device.viewport } })
  // The same limits as web/playwright.config.ts.
  context.setDefaultTimeout(30_000)
  context.setDefaultNavigationTimeout(30_000)
  const page = await context.newPage()
  page.on('pageerror', (err: Error) => log(`pageerror ${err.message}`))
  const api = new GatewayClient(state.gateway.addr, token)
  const values: Record<string, unknown> = {}
  let shots = 0
  let failed = false
  const t = {
    page,
    expect: pw.expect.configure({ timeout: 30_000 }),
    viewport,
    state: { member_id: state.member.id, workspace_id: state.workspace.id, server_addr: state.server.addr, repo: state.repo },
    open: async (query = '') => {
      await page.goto(query ? `${state.gateway.url}&${query}` : state.gateway.url)
    },
    rpc: <T>(method: string, params: unknown = {}) => api.rpc<T>(method, params),
    local: <T>(verb: string, params: unknown = {}) => api.local<T>(verb, params),
    cli: (...args: string[]) => {
      const res = spawnSync(helper, ['cli', run, '--', 'cloudfield', ...args], { encoding: 'utf8' })
      log(`cli cloudfield ${args.join(' ')} -> exit ${res.status}`)
      return { code: res.status, stdout: res.stdout, stderr: res.stderr }
    },
    note: (key: string, value: unknown) => {
      values[key] = value
      writeFileSync(path.join(out, 'values.json'), JSON.stringify(values, null, 2) + '\n')
    },
    shot: async (name: string) => {
      const base = path.join(out, `${String(++shots).padStart(2, '0')}-${name}`)
      await page.screenshot({ path: `${base}.png` })
      writeFileSync(`${base}.aria.txt`, redact(await page.locator('body').ariaSnapshot(), token))
      log(`shot ${base}.png`)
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
  log(`drive ${path.resolve(script)} on ${viewport} (${device.viewport.width}x${device.viewport.height}, dark), run ${run}`)
  try {
    const mod = await import(path.resolve(script))
    await mod.default(t)
  } catch (err) {
    failed = true
    log(`drive failed: ${(err as Error).message}`)
    await page.screenshot({ path: path.join(out, 'failure.png') }).catch(() => {})
  }
  const video = page.video()
  await context.close()
  await browser.close()
  if (video) {
    const recorded = await video.path()
    execFileSync('mv', [recorded, path.join(out, 'video.webm')])
  }
  for (const file of readdirSync(out)) {
    if (/\.(txt|log|json)$/.test(file) && readFileSync(path.join(out, file), 'utf8').includes(token)) {
      fail(`${path.join(out, file)} holds the gateway token; delete it before sharing the evidence`)
    }
  }
  log(`${failed ? 'FAILED' : 'passed'}; evidence in ${out}`)
  if (failed) process.exit(1)
}

function cli(runArg: string | undefined, rest: string[]): void {
  const { run, meta } = ownRun(runArg)
  const state = ownState(run)
  if (!alive(state.server.pid)) fail(`this run's server (pid ${state.server.pid}) is not running; run doctor`)
  const args = rest[0] === '--' ? rest.slice(1) : rest
  if (args[0] !== 'cloudfield') fail('usage: control-cloudfield cli <run> -- cloudfield <command> [args]; only the client CLI runs here')
  if (refusedCommands.has(args[1] ?? '')) {
    fail(`refusing \`cloudfield ${args[1]}\`: it re-links this profile, reaches an outside service or replaces a binary, and a verification run must stay on its own server`)
  }
  const home = path.join(run, 'alice', 'home')
  const env = [
    `HOME=${home}`,
    `USERPROFILE=${home}`,
    `AETHER_CONFIG_DIR=${path.join(run, 'alice', 'config')}`,
    `GIT_CONFIG_GLOBAL=${path.join(home, '.gitconfig')}`,
    'GIT_CONFIG_NOSYSTEM=1',
    'SSH_AUTH_SOCK=',
    `GIT_SSH_COMMAND=ssh -i ${path.join(home, '.ssh', 'id_ed25519')} -o IdentitiesOnly=yes -o UserKnownHostsFile=${path.join(home, '.ssh', 'known_hosts')} -o BatchMode=yes`,
    'AETHER_NO_UPDATE_CHECK=1',
    `PATH=${path.join(run, 'bin')}:/usr/bin:/bin`,
    'TERM=dumb',
  ]
  const argv = asRoot(meta, ['env', '-i', ...env, ...args])
  const res = spawnSync(argv[0], argv.slice(1), { cwd: state.repo, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'], timeout: 300_000 })
  const output = redact((res.stdout ?? '') + (res.stderr ?? ''), state.gateway.token)
  process.stdout.write(output)
  const entry = `$ ${args.join(' ')}\n${output}${output.endsWith('\n') || output === '' ? '' : '\n'}[exit ${res.status}]\n\n`
  writeFileSync(path.join(meta.evidence, 'cli-transcript.txt'), entry, { flag: 'a' })
  process.exit(res.status ?? 1)
}

async function cleanup(runArg: string | undefined): Promise<void> {
  const { run, meta } = ownRun(runArg)
  const root = (argv: string[]) => {
    const full = asRoot(meta, argv)
    return spawnSync(full[0], full.slice(1), { encoding: 'utf8' })
  }
  const pidFile = path.join(run, 'supervisor.pid')
  const supervisor = existsSync(pidFile) ? Number(readFileSync(pidFile, 'utf8')) : 0
  const state = existsSync(path.join(run, 'state.json')) ? ownState(run) : undefined
  const ours = (pid: number, ...words: string[]) => pid > 0 && alive(pid) && words.every((w) => cmdline(pid).includes(w))
  if (ours(supervisor, 'stack', run)) {
    console.log(`stopping the stack (pid ${supervisor}); it stops the gateway, the server and their containers`)
    root(['kill', '-TERM', String(supervisor)])
    const deadline = Date.now() + 120_000
    while (alive(supervisor) && Date.now() < deadline) await new Promise((resolve) => setTimeout(resolve, 500))
    if (alive(supervisor)) {
      console.log(`the stack did not stop in 120 s; killing pid ${supervisor}`)
      root(['kill', '-KILL', String(supervisor)])
    }
  }
  if (state) {
    const left = [
      { what: 'server', pid: state.server.pid, words: ['serve', '--data-dir', state.server.data_dir] },
      { what: 'gateway', pid: state.gateway.pid, words: ['gui', '--json', state.gateway.addr.split(':')[1]] },
    ]
    for (const { what, pid, words } of left) {
      if (ours(pid, ...words)) {
        console.log(`killing the ${what} left behind (pid ${pid})`)
        root(['kill', '-KILL', String(pid)])
      }
    }
  }

  try {
    const managed = listNames(['ps', '-aq', '--filter', 'label=aether.managed=true'])
    for (const id of managed) {
      const sources = docker(['inspect', '--format', '{{range .Mounts}}{{.Source}} {{end}}', id]).split(' ')
      if (sources.some((s) => s === run || s.startsWith(`${run}/`))) {
        console.log(`removing container ${id}: it mounts ${run}`)
        docker(['rm', '-f', id])
      }
    }
    if (state) {
      for (const image of listNames(['images', '--filter', `reference=aether/member-${state.member.id}`, '--format', '{{.ID}}'])) {
        console.log(`removing image ${image} (aether/member-${state.member.id})`)
        docker(['rmi', '-f', image])
      }
    }
    for (const network of sharedNetworks) {
      if (meta.baseline.networks.includes(network) || !listNames(['network', 'ls', '--format', '{{.Name}}']).includes(network)) continue
      // Docker removes a network that only stopped containers reference, and
      // they cannot start again: another run's sleeping session would not wake.
      const users = listNames(['ps', '-aq', '--filter', `network=${network}`])
      if (users.length > 0) {
        console.log(`keeping network ${network}: containers this run did not create still use it (${users.join(' ')})`)
        continue
      }
      console.log(`removing network ${network}: it did not exist at launch and no container uses it`)
      spawnSync('docker', ['network', 'rm', network], { stdio: 'inherit' })
    }
    if (meta.baseline.images.includes(standardImage)) {
      console.log(`keeping image ${standardImage}: it existed before launch`)
    } else if (listNames(['images', '--format', '{{.Repository}}:{{.Tag}}']).includes(standardImage)) {
      console.log(`removing image ${standardImage}: this run pulled it`)
      spawnSync('docker', ['rmi', standardImage], { stdio: 'inherit' })
    }
  } catch (err) {
    console.error(`docker sweep failed: ${(err as { stderr?: string }).stderr ?? String(err)}`)
  }

  if (supervisor > 0 && existsSync(claimsDir)) {
    for (const port of readdirSync(claimsDir)) {
      const file = path.join(claimsDir, port)
      try {
        if (readFileSync(file, 'utf8') === String(supervisor)) root(['rm', '-f', file])
      } catch {
        // Not ours, or already gone.
      }
    }
  }

  for (const name of ['server.log', 'stack.log']) {
    const file = path.join(run, name)
    if (existsSync(file)) {
      writeFileSync(path.join(meta.evidence, name), redact(readFileSync(file, 'utf8'), state?.gateway.token))
    }
  }
  const removed = root(['rm', '-rf', '--one-file-system', run])
  if (removed.status !== 0 || existsSync(run)) fail(`could not remove ${run}: ${removed.stderr}`)
  console.log(`removed ${run}`)
  const rootOwned = spawnSync('find', [meta.repo, '-xdev', '-path', path.join(meta.repo, '.git'), '-prune', '-o', '-uid', '0', '-print', '-quit'], { encoding: 'utf8' }).stdout.trim()
  console.log(rootOwned ? `WARNING root-owned file in the checkout: ${rootOwned}` : `no root-owned file in ${meta.repo}`)
  console.log(`evidence kept in ${meta.evidence}:`)
  for (const entry of readdirSync(meta.evidence)) console.log(`  ${entry}`)
}

const [command, ...args] = process.argv.slice(2)
switch (command) {
  case 'launch': await launch(); break
  case 'stack': await stack(args[0]); break
  case 'doctor': await doctor(args[0]); break
  case 'drive': await drive(args[0], args[1], args.slice(2)); break
  case 'cli': cli(args[0], args.slice(1)); break
  case 'cleanup': await cleanup(args[0]); break
  default:
    fail('usage: control-cloudfield launch | doctor <run> | drive <run> <script> [--viewport desktop|phone] [--label name] | cli <run> -- cloudfield <args> | cleanup <run>')
}
