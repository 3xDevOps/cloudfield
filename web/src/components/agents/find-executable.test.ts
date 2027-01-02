import { execFileSync, spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, symlinkSync, utimesSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { findExecutable } from '@/components/agents/find-executable'

// The search and the commands it offers run in a real shell, with a home and a system directory of their own.
let dir: string
let home: string
const program = (file: string, text = 'echo it ran') => {
  mkdirSync(path.dirname(file), { recursive: true })
  writeFileSync(file, `#!/bin/sh\n${text}\n`, { mode: 0o755 })
}
const env = () => ({ PATH: '/usr/bin:/bin', HOME: home, NODE_ENV: 'test' as const })
const client = {
  terminalExec: async (command: string) => {
    const { status, stdout, stderr } = spawnSync('bash', ['-c', command], { env: env(), encoding: 'utf8' })
    return { exit_code: status ?? 1, stdout, stderr }
  },
}
const search = (known: string[] = []) => findExecutable(client, 'mycli', 5, known)
const bin = () => path.join(home, '.local/bin/mycli')

beforeEach(() => {
  dir = realpathSync(mkdtempSync(path.join(tmpdir(), 'find-')))
  home = path.join(dir, 'home')
  mkdirSync(path.join(home, '.local/bin'), { recursive: true })
})
afterEach(() => rmSync(dir, { recursive: true, force: true }))

it('links one that an installer put in the home and on the PATH of .bashrc', async () => {
  program(path.join(home, '.mycli dir/bin/mycli'))
  writeFileSync(path.join(home, '.bashrc'), 'PATH="$PATH:$HOME/.mycli dir/bin"\n')
  const { found } = await search()
  expect(found).toMatchObject({ path: '~/.mycli dir/bin/mycli', outsideHome: false })
  execFileSync('bash', ['-c', found!.command], { env: env() })
  expect(execFileSync(bin(), { encoding: 'utf8' })).toBe('it ran\n')
})

it('replaces a link that leads out of the home with a script, and leaves the executable alone', async () => {
  const real = path.join(dir, 'opt/mycli')
  program(real)
  symlinkSync(real, bin())
  const { broken, found } = await search()
  expect(broken).toEqual({ outside: real })
  expect(found).toMatchObject({ path: real, outsideHome: true })
  execFileSync('bash', ['-c', found!.command], { env: env() })
  expect(readFileSync(real, 'utf8')).toContain('echo it ran')
  expect(execFileSync(bin(), { encoding: 'utf8', timeout: 5000 })).toBe('it ran\n')
})

it('takes a link in the home to a file outside it for one outside', async () => {
  const real = path.join(dir, 'store/tools')
  program(real, 'basename "$0"')
  mkdirSync(path.join(home, 'bin'))
  symlinkSync(real, path.join(home, 'bin/mycli'))
  const { found } = await search()
  expect(found).toMatchObject({ path: '~/bin/mycli', outsideHome: true })
  execFileSync('bash', ['-c', found!.command], { env: env() })
  expect(execFileSync(bin(), { encoding: 'utf8' })).toBe('mycli\n')
})

it('offers what was just unpacked under another name, without other agents', async () => {
  for (const name of ['mycli-linux', 'claude']) {
    program(path.join(home, '.local/bin', name))
    utimesSync(path.join(home, '.local/bin', name), 0, 0)
  }
  const { found, added } = await search(['claude'])
  expect(found).toBeUndefined()
  expect(added).toEqual([{ path: '~/.local/bin/mycli-linux', outsideHome: false, command: 'ln -sf ~/.local/bin/mycli-linux ~/.local/bin/mycli' }])
  expect(existsSync(bin())).toBe(false)
})

it('tells a broken link and a file that is not executable', async () => {
  symlinkSync('/gone/mycli', bin())
  expect((await search()).broken).toEqual({ link: '/gone/mycli' })
  rmSync(bin())
  writeFileSync(bin(), 'x')
  expect((await search()).broken).toEqual({})
})
