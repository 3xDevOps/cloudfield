'use strict'

const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { test } = require('node:test')

const { boundCli } = require('./cli-binding')

function resources(t, contents) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'cloudfield-binding-'))
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }))
  if (contents !== undefined) fs.writeFileSync(path.join(dir, 'cloudfield-cli.json'), contents)
  return dir
}

const cli = path.resolve('/opt/cloudfield/bin/cloudfield')

test('macOS uses the path stamped into the bundle', (t) => {
  const dir = resources(t)
  assert.equal(boundCli(dir, { cloudfieldCliPath: cli }, 'darwin'), cli)
  t.mock.method(os, 'homedir', () => dir)
  assert.equal(boundCli(dir, {}, 'darwin'), '')
  const external = path.join(dir, 'Library', 'Application Support', 'Cloudfield')
  fs.mkdirSync(external, { recursive: true })
  fs.writeFileSync(path.join(external, 'cloudfield-cli.json'), JSON.stringify({ path: cli }))
  assert.equal(boundCli(dir, {}, 'darwin'), cli)
})

test('Linux and Windows use only the installing CLI binding', (t) => {
  const dir = resources(t, JSON.stringify({ path: cli }))
  const unbound = resources(t)
  const manifest = { cloudfieldCliPath: path.resolve('/build/cloudfield') }
  for (const platform of ['linux', 'win32']) {
    assert.equal(boundCli(dir, manifest, platform), cli)
    assert.equal(boundCli(unbound, manifest, platform), '')
  }
})

test('a binding file without an absolute path is an error, not a fallback', (t) => {
  assert.throws(() => boundCli(resources(t, '{"path":"cloudfield"}'), { cloudfieldCliPath: cli }, 'linux'), /absolute path/)
  assert.throws(() => boundCli(resources(t, 'not json'), {}, 'win32'), /cloudfield-cli\.json: Unexpected token/)
})
