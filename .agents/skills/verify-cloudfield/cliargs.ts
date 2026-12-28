// The arguments `cfv.ts cli` passes to `cloudfield export` and `cloudfield
// import`, rebuilt from a strict parse so every path the CLI touches is a
// file directly in the run's own files/ directory.

import { lstatSync, realpathSync } from 'node:fs'
import path from 'node:path'

export const fileName = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/

type Kind = 'path' | 'value' | 'repeat' | 'bool'
// The flags of cmd/cloudfield/export.go and cmd/cloudfield/import.go.
const flags: Record<'export' | 'import', Record<string, Kind>> = {
  export: { out: 'path', only: 'value', 'dry-run': 'bool', 'agent-files': 'bool', 'agent-memory': 'bool' },
  import: { only: 'value', workspace: 'repeat', 'dry-run': 'bool', yes: 'bool', 'agent-files': 'bool', 'agent-memory': 'bool', overwrite: 'bool' },
}

export const members = ['alice', 'bob'] as const
export type MemberName = (typeof members)[number]

// cliTarget splits `[--as <member>] [--pty|--send <text>] [--] cloudfield ...`
// into the member the command runs as (alice unless named), whether it runs
// on a terminal, the text to type at its first "> " prompt, and the argv from
// `cloudfield` on.
export function cliTarget(rest: string[]): { as: MemberName; pty: boolean; send?: string; args: string[] } {
  let as: MemberName = 'alice'
  let pty = false
  let send: string | undefined
  let args = rest
  for (;;) {
    if (args[0] === '--as') {
      const name = args[1]
      if (!members.includes(name as MemberName)) throw new Error(`--as takes ${members.join(' or ')}, not ${name ?? 'nothing'}`)
      as = name as MemberName
      args = args.slice(2)
    } else if (args[0] === '--pty') {
      pty = true
      args = args.slice(1)
    } else if (args[0] === '--send' && args.length > 1) {
      pty = true
      send = args[1]
      args = args.slice(2)
    } else break
  }
  if (args[0] === '--') args = args.slice(1)
  if (args[0] !== 'cloudfield') throw new Error('usage: control-cloudfield cli <run> [--as alice|bob] [--pty|--send <text>] -- cloudfield <command> [args]; only the client CLI runs here')
  return { as, pty, send, args }
}

// GatewayClient.rpc puts the method into the URL path, so anything but a
// protocol method name could reach another handler, a /local/v1 verb among them.
const methodName = /^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$/

export function rpcMethod(method: string): string {
  if (!methodName.test(method)) throw new Error(`rpc('${method}') is refused: give one protocol method name such as run.get (internal/protocol)`)
  return method
}

// playwrightLogging names a setting that makes Playwright log what it does,
// navigations with their tokened URLs included, where no redaction sees it.
export function playwrightLogging(env: Record<string, string | undefined>): string | undefined {
  const patterns = (env.DEBUG ?? '').split(/[\s,]+/).filter((p) => p !== '' && !p.startsWith('-'))
  const logging = patterns.find((p) => p.includes('*') || p.startsWith('pw'))
  if (logging) return `DEBUG=${env.DEBUG} turns on Playwright's log (pattern ${logging})`
  if (env.PWDEBUG) return `PWDEBUG=${env.PWDEBUG} opens Playwright's inspector`
  return undefined
}

// confinedPath resolves a path argument to a file directly in dir: a bare
// file name, or an absolute path whose parent resolves to dir. The file is
// a regular file, or missing when the CLI is to create it; never a symlink.
export function confinedPath(dir: string, arg: string, want: 'read' | 'write'): string {
  let name = arg
  if (arg.includes('/')) {
    if (!path.isAbsolute(arg)) throw new Error(`"${arg}" is a relative path; give a file name in ${dir}, or an absolute path there`)
    let parent: string
    try {
      parent = realpathSync(path.dirname(arg))
    } catch {
      throw new Error(`"${arg}": its directory does not exist; files live directly in ${dir}`)
    }
    if (parent !== realpathSync(dir)) throw new Error(`"${arg}" is outside ${dir}; export and import read and write only there`)
    name = path.basename(arg)
  }
  if (!fileName.test(name)) throw new Error(`"${arg}" is not a file name of letters, digits, ".", "_" and "-" (no "-" or "." first)`)
  const file = path.join(dir, name)
  let st
  try {
    st = lstatSync(file)
  } catch {
    if (want === 'read') throw new Error(`${file} does not exist`)
    return file
  }
  if (!st.isFile()) throw new Error(`${file} is not a regular file`)
  return file
}

// exportImportArgs is the argv after `cloudfield` for export or import:
// known flags only, each path confined to dir, values passed as --flag=value.
// export without --dry-run must name --out: its default is the working
// directory, the test clone.
export function exportImportArgs(command: 'export' | 'import', args: string[], dir: string): string[] {
  const known = flags[command]
  const seen: Record<string, string | true> = {}
  const workspaces: string[] = []
  const positional: string[] = []
  for (let i = 0; i < args.length; i++) {
    const arg = args[i]
    if (!arg.startsWith('-') || arg === '-') {
      positional.push(arg)
      continue
    }
    const m = arg.match(/^--?([a-z-]+)(?:=([\s\S]*))?$/)
    const kind = m ? known[m[1]] : undefined
    if (!m || !kind) throw new Error(`cloudfield ${command} has no flag ${arg} that cli allows (${Object.keys(known).map((f) => `--${f}`).join(', ')})`)
    const name = m[1]
    if (kind === 'bool') {
      if (m[2] !== undefined) throw new Error(`--${name} takes no value`)
      seen[name] = true
      continue
    }
    const value = m[2] ?? args[++i]
    if (value === undefined) throw new Error(`--${name} needs a value`)
    if (kind === 'repeat') workspaces.push(value)
    else if (name in seen) throw new Error(`--${name} is given twice`)
    else seen[name] = value
  }
  const only = typeof seen.only === 'string' ? [`--only=${seen.only}`] : []
  const bools = ['dry-run', 'yes', 'agent-files', 'agent-memory', 'overwrite'].filter((b) => seen[b] === true).map((b) => `--${b}`)
  if (command === 'export') {
    if (positional.length > 0) throw new Error(`cloudfield export takes no file argument (${positional.join(' ')}); name the file with --out`)
    if (typeof seen.out !== 'string') {
      if (seen['dry-run'] !== true) throw new Error(`name the file with --out <name>: it is written to ${dir}; the CLI's default would write into the test clone`)
      return ['export', ...only, ...bools]
    }
    return ['export', '--out', confinedPath(dir, seen.out, 'write'), ...only, ...bools]
  }
  if (positional.length !== 1) throw new Error(`cloudfield import takes one file, in ${dir}; got ${positional.length}`)
  return ['import', confinedPath(dir, positional[0], 'read'), ...only, ...workspaces.map((w) => `--workspace=${w}`), ...bools]
}
