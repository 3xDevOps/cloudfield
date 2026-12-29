'use strict'

const assert = require('node:assert/strict')
const Module = require('node:module')
const { test } = require('node:test')

test('the shell locks its default data directory and registers only cloudfield links', (t) => {
  const calls = []
  const electron = {
    app: {
      requestSingleInstanceLock() {
        calls.push('lock')
        return true
      },
      setAsDefaultProtocolClient(scheme) { calls.push(scheme) },
      on() {},
      whenReady: () => new Promise(() => {}),
    },
    ipcMain: { handle() {}, on() {} },
  }
  const load = Module._load
  t.mock.method(Module, '_load', function (request, ...rest) {
    return request === 'electron' ? electron : load.call(this, request, ...rest)
  })
  require('./main')
  assert.deepEqual(calls, ['lock', 'cloudfield'])
})
