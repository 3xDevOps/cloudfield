// Run: bun test ./.agents/skills/verify-cloudfield/

import { afterAll, describe, expect, test } from 'bun:test'
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'

import { cliTarget, exportImportArgs, playwrightLogging, rpcMethod } from './cliargs'

// Built before the tables below, which read the paths when the file loads.
const root = mkdtempSync(path.join(tmpdir(), 'cfv-cliargs-'))
const dir = path.join(root, 'files')
mkdirSync(dir, { mode: 0o700 })
mkdirSync(path.join(root, 'other'))
writeFileSync(path.join(dir, 'a.json'), '{}')
writeFileSync(path.join(root, 'other', 'b.json'), '{}')
symlinkSync(path.join(root, 'other', 'b.json'), path.join(dir, 'out.json'))
symlinkSync(path.join(root, 'other'), path.join(dir, 'sub'))

afterAll(() => rmSync(root, { recursive: true, force: true }))

describe('export', () => {
  test('a bare name and a confined absolute path become one canonical --out', () => {
    expect(exportImportArgs('export', ['--out', 'new.json', '--only', 'notes'], dir)).toEqual(['export', '--out', path.join(dir, 'new.json'), '--only=notes'])
    expect(exportImportArgs('export', [`-out=${path.join(dir, 'new.json')}`, '--dry-run'], dir)).toEqual(['export', '--out', path.join(dir, 'new.json'), '--dry-run'])
  })

  test('an existing regular file passes, so the CLI itself refuses to replace it', () => {
    expect(exportImportArgs('export', ['--out', 'a.json'], dir)).toEqual(['export', '--out', path.join(dir, 'a.json')])
  })

  test('--dry-run alone writes nothing and needs no --out', () => {
    expect(exportImportArgs('export', ['--dry-run'], dir)).toEqual(['export', '--dry-run'])
  })

  test.each([
    [[], /name the file with --out/],
    [['--out', path.join(root, 'other', 'x.json')], /is outside/],
    [['--out', '/etc/x.json'], /is outside/],
    [['--out', `${dir}/../other/x.json`], /is outside/],
    [['--out', '../x.json'], /relative path/],
    [['--out', '..'], /not a file name/],
    [['--out', 'sub/x.json'], /relative path/],
    [['--out', path.join(dir, 'sub', 'x.json')], /is outside/],
    [['--out', 'out.json'], /not a regular file/],
    [['--out', '-'], /not a file name/],
    [['--out', '/dev/stdout'], /is outside/],
    [['--out'], /needs a value/],
    [['--out', 'a.json', '--out', 'b.json'], /given twice/],
    [['--out', 'x.json', 'extra'], /takes no file argument/],
    [['--yes'], /has no flag --yes/],
    [['--help'], /has no flag --help/],
    [['--dry-run=false'], /takes no value/],
    [['--', '--out', 'x.json'], /has no flag --/],
  ])('refuses %j', (args, message) => {
    expect(() => exportImportArgs('export', args as string[], dir)).toThrow(message)
  })
})

describe('cli target', () => {
  test('alice unless --as names bob; the -- is optional', () => {
    expect(cliTarget(['--', 'cloudfield', 'status'])).toEqual({ as: 'alice', pty: false, args: ['cloudfield', 'status'] })
    expect(cliTarget(['cloudfield', 'sessions'])).toEqual({ as: 'alice', pty: false, args: ['cloudfield', 'sessions'] })
    expect(cliTarget(['--as', 'bob', '--', 'cloudfield', 'sessions', '--as', 'x'])).toEqual({ as: 'bob', pty: false, args: ['cloudfield', 'sessions', '--as', 'x'] })
    expect(cliTarget(['--as', 'alice', 'cloudfield', 'status'])).toEqual({ as: 'alice', pty: false, args: ['cloudfield', 'status'] })
  })

  test('--pty and --send combine with --as in either order', () => {
    expect(cliTarget(['--pty', '--', 'cloudfield', 'agent', 'login', 'claude'])).toEqual({ as: 'alice', pty: true, args: ['cloudfield', 'agent', 'login', 'claude'] })
    expect(cliTarget(['--as', 'bob', '--send', 'code#1', '--', 'cloudfield', 'agent', 'login', 'claude', '--as', 'work']))
      .toEqual({ as: 'bob', pty: true, send: 'code#1', args: ['cloudfield', 'agent', 'login', 'claude', '--as', 'work'] })
    expect(cliTarget(['--pty', '--as', 'bob', 'cloudfield', 'status'])).toEqual({ as: 'bob', pty: true, args: ['cloudfield', 'status'] })
  })

  test.each([
    [['--as', 'carol', '--', 'cloudfield', 'status'], /--as takes alice or bob, not carol/],
    [['--as'], /--as takes alice or bob, not nothing/],
    [['--as=bob', '--', 'cloudfield', 'status'], /usage/],
    [['--', '--as', 'bob', 'cloudfield', 'status'], /usage/],
    [['--', 'cloudfield', 'status'], /usage/],
    [[], /usage/],
    [['--send'], /usage/],
  ])('refuses %j', (rest, message) => {
    expect(() => cliTarget(rest as string[])).toThrow(message)
  })
})

describe('rpc method', () => {
  test('every method internal/protocol names passes', () => {
    const dir = path.join(import.meta.dir, '..', '..', '..', 'internal', 'protocol')
    const methods = readdirSync(dir).filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'))
      .flatMap((f) => [...readFileSync(path.join(dir, f), 'utf8').matchAll(/\bMethod\w+\s+=\s+"([^"]+)"/g)].map((m) => m[1]))
    expect(methods).toContain('run.handoff')
    for (const method of methods) expect(rpcMethod(method)).toBe(method)
  })

  test.each(['../../local/v1/link.apply', 'run.get/../x', 'run.get?x=1', 'run.get#', '/run.get', 'run', 'Run.get', 'run..get', ''])('refuses %j', (method) => {
    expect(() => rpcMethod(method)).toThrow(/is refused/)
  })
})

describe('playwright logging', () => {
  test.each([{}, { DEBUG: '' }, { DEBUG: 'express:router' }, { DEBUG: '-pw:api' }, { DEBUG_FILE: '/tmp/x' }])('allows %j', (env) => {
    expect(playwrightLogging(env)).toBeUndefined()
  })

  test.each([
    [{ DEBUG: 'pw:api' }, /pattern pw:api/],
    [{ DEBUG: 'express, pw:protocol' }, /pattern pw:protocol/],
    [{ DEBUG: '*' }, /pattern \*/],
    [{ DEBUG: 'p*' }, /pattern p\*/],
    [{ PWDEBUG: '1' }, /inspector/],
  ])('refuses %j', (env, message) => {
    expect(playwrightLogging(env)).toMatch(message)
  })
})

describe('import', () => {
  test('the file goes first, every flag in its = form', () => {
    expect(exportImportArgs('import', ['--dry-run', 'a.json', '--workspace', 'old=project', '--workspace=x=y', '--only=notes', '--yes'], dir))
      .toEqual(['import', path.join(dir, 'a.json'), '--only=notes', '--workspace=old=project', '--workspace=x=y', '--dry-run', '--yes'])
  })

  test('the agent-file switches pass, on export and import', () => {
    expect(exportImportArgs('export', ['--agent-files', '--agent-memory', '--out', 'new.json'], dir))
      .toEqual(['export', '--out', path.join(dir, 'new.json'), '--agent-files', '--agent-memory'])
    expect(exportImportArgs('import', ['a.json', '--agent-files', '--overwrite', '--yes'], dir))
      .toEqual(['import', path.join(dir, 'a.json'), '--yes', '--agent-files', '--overwrite'])
    expect(() => exportImportArgs('export', ['--overwrite', '--dry-run'], dir)).toThrow(/has no flag --overwrite/)
  })

  test.each([
    [['missing.json'], /does not exist/],
    [[path.join(root, 'other', 'b.json')], /is outside/],
    [['out.json'], /not a regular file/],
    [['sub'], /not a regular file/],
    [['-'], /not a file name/],
    [['/dev/stdin'], /is outside/],
    [['/proc/self/fd/0'], /is outside/],
    [[], /takes one file/],
    [['a.json', 'a.json'], /takes one file/],
    [['a.json', '--out', 'x.json'], /has no flag --out/],
    [['a.json', '--workspace'], /needs a value/],
  ])('refuses %j', (args, message) => {
    expect(() => exportImportArgs('import', args as string[], dir)).toThrow(message)
  })
})
