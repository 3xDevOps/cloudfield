'use strict'

const assert = require('node:assert/strict')
const fs = require('node:fs')
const Module = require('node:module')
const { test } = require('node:test')

function start(t, { backend = 'x11', nvidia = false, switches = [] } = {}) {
  const calls = []
  const exists = fs.existsSync
  t.mock.method(fs, 'existsSync', file => file === '/sys/module/nvidia_drm' ? nvidia : exists(file))
  const electron = {
    app: {
      commandLine: {
        getSwitchValue: key => key === 'ozone-platform' ? backend : '',
        hasSwitch: key => switches.includes(key),
        appendSwitch: key => switches.push(key),
      },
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
  delete require.cache[require.resolve('./main')]
  require('./main')
  return { calls, switches }
}

test('the shell locks its default data directory and registers only cloudfield links', (t) => {
  assert.deepEqual(start(t).calls, ['lock', 'cloudfield'])
})

for (const [backend, nvidia, flags, expected] of [
  ['wayland', true, [], ['disable-gpu-rasterization']],
  ['wayland', false, [], []],
  ['x11', true, [], []],
  ['wayland', true, ['enable-gpu-rasterization'], ['enable-gpu-rasterization']],
  ['wayland', true, ['disable-gpu-rasterization'], ['disable-gpu-rasterization']],
]) {
  test(`rasterization on ${backend}, NVIDIA=${nvidia}, flags=${flags}`, { skip: process.platform !== 'linux' }, (t) => {
    assert.deepEqual(start(t, { backend, nvidia, switches: [...flags] }).switches, expected)
  })
}
