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

test('a run deep link routes an open window in place without reloading it', async (t) => {
  const { EventEmitter } = require('node:events')
  const fs = require('node:fs')
  const os = require('node:os')
  const path = require('node:path')
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'cloudfield-main-'))
  const bin = path.join(dir, 'cloudfield')
  fs.writeFileSync(bin, '#!/bin/sh\n', { mode: 0o755 })
  const explicit = process.env.CLOUDFIELD_BIN
  process.env.CLOUDFIELD_BIN = bin
  t.after(() => {
    if (explicit === undefined) delete process.env.CLOUDFIELD_BIN
    else process.env.CLOUDFIELD_BIN = explicit
    fs.rmSync(dir, { recursive: true, force: true })
    delete require.cache[require.resolve('./main')]
  })

  const handlers = {}
  const loaded = []
  const executed = []
  const respawns = []
  let openRun = () => {}
  let focused = 0
  let pageURL = ''
  let loading = false
  const realSetTimeout = globalThis.setTimeout
  t.mock.method(globalThis, 'setTimeout', (fn, ms, ...args) => {
    if (ms === 1000) {
      respawns.push(fn)
      return 0
    }
    return realSetTimeout(fn, ms, ...args)
  })
  const webContents = {
    setWindowOpenHandler() {},
    on() {},
    send() {},
    getURL: () => pageURL,
    isLoading: () => loading,
    executeJavaScript(code) { executed.push(code); return Promise.resolve(null) },
    isDestroyed: () => false,
  }
  const win = {
    webContents,
    loadURL(url) { loaded.push(url); pageURL = url; loading = false },
    isDestroyed: () => false,
    isMinimized: () => false,
    restore() {},
    show() { focused++ },
    focus() { focused++ },
    on() {},
  }
  const electron = {
    app: {
      requestSingleInstanceLock: () => true,
      setAsDefaultProtocolClient() {},
      on(event, fn) { handlers[event] = fn },
      whenReady: () => Promise.resolve(),
      getPath: () => dir,
      quit() {},
      exit() {},
      relaunch() {},
    },
    BrowserWindow: function BrowserWindow() { return win },
    dialog: { showErrorBox() {} },
    ipcMain: { handle() {}, on() {} },
    Menu: { setApplicationMenu() {}, buildFromTemplate: () => ({}) },
    session: { defaultSession: { clearStorageData: async () => {} } },
    shell: { openExternal() {} },
    screen: { getDisplayMatching: () => ({ workArea: { x: 0, y: 0, width: 1280, height: 840 } }) },
  }
  let rl
  const child = new EventEmitter()
  child.stdout = new EventEmitter()
  child.stderr = new EventEmitter()
  child.kill = () => {}
  const load = Module._load
  t.mock.method(Module, '_load', function (request, ...rest) {
    switch (request) {
      case 'electron': return electron
      case 'node:child_process': return { spawn: () => child }
      case 'node:readline': return { createInterface: () => (rl = new EventEmitter()) }
      case './preview': return { previews: () => ({ install() {}, command: async () => ({}) }) }
      case './notify':
        return { start(_addr, _url, onOpen) { openRun = onOpen }, stop() {}, showUpdate() {}, readIgnored() {}, saveIgnored() {}, setNeedsYouCount() {} }
      default: return load.call(this, request, ...rest)
    }
  })
  delete require.cache[require.resolve('./main')]
  require('./main')
  const flush = () => new Promise((resolve) => setImmediate(resolve))
  for (let i = 0; i < 10 && !rl; i++) await flush()
  assert.ok(rl, 'main did not start the sidecar')
  rl.emit('line', JSON.stringify({ url: 'http://127.0.0.1:8123/?token=tok', addr: '127.0.0.1:8123' }))
  await flush()
  assert.deepEqual(loaded, ['http://127.0.0.1:8123/?token=tok'])

  handlers['second-instance']({}, ['cloudfield', 'cloudfield://run/run-7k2m9q4xbd'])
  await flush()
  assert.deepEqual(loaded, ['http://127.0.0.1:8123/?token=tok'], 'the deep link reloaded the window')
  assert.ok(executed.some((code) => code.includes('?run=run-7k2m9q4xbd')), `executed scripts: ${executed}`)
  assert.ok(focused > 0, 'the window was not focused')

  // A link that arrives while the window is loading another page must be
  // loaded on that navigation, not routed into the outgoing document.
  loading = true
  const scripts = executed.length
  handlers['second-instance']({}, ['cloudfield', 'cloudfield://run/run-8m3n4p5q6r'])
  await flush()
  assert.equal(executed.length, scripts, 'the deep link ran in the outgoing page')
  assert.equal(loaded.at(-1), 'http://127.0.0.1:8123/?token=tok&run=run-8m3n4p5q6r')

  // A notification clicked while the sidecar is down must not load an
  // invalid relative URL; it queues the route for the respawned gateway.
  const beforeExit = loaded.length
  child.emit('exit', 0, null)
  openRun('run-9p8q7r6s5t')
  await flush()
  assert.equal(loaded.length, beforeExit, 'a notification loaded while the gateway was down')
  assert.equal(respawns.length, 1)
  respawns[0]()
  rl.emit('line', JSON.stringify({ url: 'http://127.0.0.1:8124/?token=tok2', addr: '127.0.0.1:8124' }))
  await flush()
  assert.equal(loaded.at(-1), 'http://127.0.0.1:8124/?token=tok2&run=run-9p8q7r6s5t')
})
