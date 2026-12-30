'use strict'

const assert = require('node:assert/strict')
const { EventEmitter } = require('node:events')
const { test } = require('node:test')
const vm = require('node:vm')
const { previews } = require('./preview')

const gateway = 'http://127.0.0.1:8001/?token=test'
const session = 'preview-7137d693-102f-40f7-89af-8fab18df3832'
const site = { target: 'run:one', scheme: 'http', port: 3000, local_port: 4200 }
const initial = { operation: 'open', page_revision: 1, session_id: session, page_id: 'tab', url: 'http://localhost:3000/start?x=1#top' }

function fixture() {
  const host = Object.assign(new EventEmitter(), { getURL: () => gateway })
  const hooks = {}
  const ses = Object.assign(new EventEmitter(), {
    webRequest: Object.fromEntries(['onBeforeRequest', 'onBeforeSendHeaders', 'onHeadersReceived', 'onCompleted', 'onErrorOccurred'].map((name) =>
      [name, (fn) => { hooks[name] = fn }])),
    setPermissionCheckHandler(fn) { hooks.permission = fn },
    setPermissionRequestHandler(fn) { hooks.request = fn },
    setDevicePermissionHandler(fn) { hooks.device = fn },
    async clearStorageData() { hooks.cleared = true },
  })
  const state = { gateway, forwards: [site, { ...site, target: 'run:other', port: 3001, local_port: 4201 },
    { ...site, port: 3002, local_port: 4202, scheme: '' }, { ...site, port: 3003, local_port: 8001 }] }
  const api = previews({ fromPartition: () => ses }, () => state.gateway, () => import('../images/browser/inspect.mjs'), async () => state.forwards)
  api.install(host)
  function attach(attributes = {}) {
    let denied = false
    const prefs = { preload: '/injected', nodeIntegration: true, additionalArguments: ['--bad'] }
    host.emit('will-attach-webview', { preventDefault() { denied = true } }, prefs,
      { src: 'about:blank', partition: session, ...attributes })
    return denied ? null : prefs
  }
  function tab(id) {
    const calls = []
    const world = vm.createContext({ document: {}, devicePixelRatio: 1 })
    const guest = Object.assign(new EventEmitter(), {
      id, hostWebContents: host, session: ses, url: 'about:blank', getURL() { return this.url }, getTitle: () => 'App',
      async loadURL(address) { this.url = address; this.emit('did-frame-navigate') },
      setWindowOpenHandler(fn) { this.popup = fn }, setWebRTCIPHandlingPolicy() {}, setIgnoreMenuShortcuts() {},
      async executeJavaScript(code) { return vm.runInContext(code, world) },
      async executeJavaScriptInIsolatedWorld(id, [{ code }]) {
        assert.notEqual(id, 0)
        return vm.runInContext(code, world)
      },
      debugger: Object.assign(new EventEmitter(), {
        attach() {},
        async sendCommand(method, params) {
          calls.push({ method, ...params })
          if (method === 'Page.addScriptToEvaluateOnNewDocument') return { identifier: String(calls.length) }
          if (method === 'Page.getLayoutMetrics') return { cssVisualViewport: { pageX: 4, pageY: 9 }, cssContentSize: { width: 1000, height: 2000 } }
          if (method === 'Page.captureScreenshot') return { data: 'AQID' }
        },
      }),
    })
    host.emit('did-attach-webview', {}, guest)
    const command = (request) => api.command(host, id, 'one', request)
    return { guest, world, calls, command }
  }
  return { attach, tab, host, api, hooks, state }
}

test('only blank ephemeral guests attach, without privileges, permissions, downloads or popups', () => {
  const { attach, hooks, tab } = fixture()
  for (const attributes of [{ partition: '' }, { partition: `persist:${session}` }, { src: gateway }, { src: 'file:///tmp' },
    { preload: 'file:///tmp/index.js' }, { webpreferences: 'webSecurity=no' }, { allowpopups: true }]) assert.equal(attach(attributes), null)
  const prefs = attach()
  assert.equal(prefs.partition, session)
  assert.equal(prefs.preload, undefined)
  assert.equal(prefs.additionalArguments, undefined)
  assert.ok(prefs.sandbox && prefs.contextIsolation && prefs.webSecurity && !prefs.nodeIntegration && !prefs.webviewTag)
  const { guest } = tab(10)
  assert.equal(guest.popup({ url: gateway }).action, 'deny')
  assert.equal(hooks.permission(guest, 'clipboard-read'), false)
  assert.equal(hooks.device({}), false)
  let allowed = true
  hooks.request(guest, 'media', (ok) => { allowed = ok })
  assert.equal(allowed, false)
  let download = true
  guest.session.emit('will-download', { preventDefault() { download = false } })
  assert.equal(download, false)
})

test('maps only run web forwards; redirects, subresources and reused ports stay fenced', async () => {
  const { attach, tab, hooks, state } = fixture()
  attach()
  const { guest, command } = tab(10)
  const { result: { page } } = await command(initial)
  assert.equal(guest.url, 'http://127.0.0.1:4200/start?x=1#top')
  assert.equal(page.url, initial.url)
  assert.equal(page.scroll_y, 9)
  hooks.onCompleted({ webContentsId: 10, url: guest.url, error: 'net::OK', statusCode: 200, method: 'GET' })
  hooks.onErrorOccurred({ webContentsId: 10, url: 'ws://127.0.0.1:4200/hmr', error: 'net::ERR_WS_UPGRADE', statusCode: 101, method: 'GET' })
  hooks.onCompleted({ webContentsId: 10, url: guest.url, error: 'net::OK', statusCode: 404, method: 'GET' })
  const { result: { logs } } = await command({ ...page, operation: 'network' })
  assert.deepEqual(logs.map(({ status, text }) => [status, text]), [[404, undefined]])
  const network = (url, webContentsId = 10) => new Promise((resolve) => hooks.onBeforeRequest({ url, webContentsId }, resolve))
  assert.equal((await network(guest.url)).cancel, false)
  assert.equal((await network('ws://127.0.0.1:4200/hmr')).cancel, false)
  assert.equal((await network(guest.url, 2)).cancel, true)
  for (const url of [gateway, 'http://127.0.0.1:4201', 'http://localhost:3001', 'http://localhost:3002', 'http://localhost:3003',
    'http://example.com:3000/', 'http://localhost:3000@evil.org/', 'javascript:alert(1)', 'file:///etc/hosts', 'data:text/html,test']) {
    assert.ok((await command({ ...page, operation: 'navigate', url })).error, url)
    assert.equal((await network(url)).cancel, true)
    for (const event of ['will-frame-navigate', 'will-redirect']) {
      let blocked = false
      guest.emit(event, { url, preventDefault() { blocked = true } })
      assert.equal(blocked, true, url)
    }
  }
  state.forwards = [{ ...site, target: 'run:other' }]
  assert.equal((await network(guest.url)).cancel, true)
})

test('loopback application URLs resolve to this run even when another run owns the host ports', async () => {
  const { attach, tab, hooks, state } = fixture()
  state.forwards = [
    { ...site, port: 5173, local_port: 45173 }, { ...site, port: 8000, local_port: 48000 },
    { ...site, target: 'run:two', port: 8000, local_port: 8000 },
  ]
  attach()
  const { guest, command, calls } = tab(10)
  const { result: { page } } = await command({ ...initial, url: 'http://localhost:5173/' })
  assert.equal(page.url, 'http://localhost:5173/')
  const network = (url) => new Promise((resolve) => hooks.onBeforeRequest({ url, webContentsId: 10 }, resolve))
  const source = calls.filter(({ method }) => method === 'Page.addScriptToEvaluateOnNewDocument').at(-1).source
  const world = vm.createContext({ URL, Request, fetch: (url) => url, WebSocket: class { constructor(url) { this.url = url } },
    XMLHttpRequest: class { open(_method, url) { return url } } })
  world.window = world
  vm.runInContext(source, world)
  for (const hostname of ['localhost', '127.0.0.1']) {
    const url = `http://${hostname}:8000/data?q=foo`
    const mapped = 'http://127.0.0.1:48000/data?q=foo'
    assert.equal(world.fetch(url), mapped)
    assert.equal(world.fetch(new Request(url)).url, mapped)
    assert.equal(new world.XMLHttpRequest().open('POST', url), mapped)
    assert.deepEqual(await network(url), { redirectURL: mapped })
    assert.equal((await network(mapped)).cancel, false)
    let blocked = false
    guest.emit('will-redirect', { url, preventDefault() { blocked = true } })
    assert.equal(blocked, false)
    const socket = new world.WebSocket(`ws://${hostname}:8000/stream`)
    assert.equal(socket.url, 'ws://127.0.0.1:48000/stream')
    assert.equal((await network(socket.url)).cancel, false)
    assert.equal((await network(`ws://${hostname}:8000/stream`)).cancel, true)
  }
  const headers = (id, responseHeaders) => new Promise((reply) => hooks.onHeadersReceived({ id, responseHeaders }, reply))
  const before = (id, origin) => new Promise((reply) => hooks.onBeforeSendHeaders({ id, url: 'http://127.0.0.1:48000/api',
    requestHeaders: { Origin: origin, Referer: `${origin}/path` } }, reply))
  const actual = 'http://127.0.0.1:45173'
  const remote = 'http://localhost:5173'
  assert.deepEqual((await before(1, actual)).requestHeaders, { Origin: remote, Referer: `${remote}/path` })
  const allow = 'Access-Control-Allow-Origin'
  assert.deepEqual((await headers(1, { [allow]: [remote] })).responseHeaders[allow], [actual])
  await before(2, actual)
  assert.deepEqual((await headers(2, { [allow]: ['https://other.example'] })).responseHeaders[allow], ['https://other.example'])
  assert.deepEqual(await before(3, 'http://127.0.0.1:8000'), {})
  assert.deepEqual((await headers(3, { [allow]: [remote] })).responseHeaders[allow], [remote])
  state.forwards = state.forwards.filter((entry) => entry.local_port !== 48000)
  assert.equal((await network(world.fetch('http://localhost:8000/private'))).cancel, true)
  assert.equal((await network('http://127.0.0.1:8000/private')).cancel, true)
  assert.equal((await network(new world.WebSocket('ws://localhost:8000/stream').url)).cancel, true)
})

test('a stopped forward retains its logical address and reload resolves the new listener', async () => {
  const { attach, tab, state, hooks } = fixture()
  attach()
  const { guest, command } = tab(10)
  const { result: { page } } = await command(initial)
  const old = guest.url
  state.forwards = [{ ...site, port: 9999 }, { ...site, port: site.local_port, local_port: 4500 }]
  const request = (url) => new Promise((reply) => hooks.onBeforeRequest({ webContentsId: 10, url }, reply))
  assert.equal((await request(old)).cancel, true)
  assert.equal((await command({ ...page, operation: 'pages' })).result.page.url, initial.url)
  assert.equal((await command({ ...page, operation: 'reload' })).error.code, 'unavailable')
  state.forwards.push({ ...site, local_port: 4312 })
  const refreshed = await command({ ...page, operation: 'reload' })
  assert.equal(refreshed.result.page.url, initial.url)
  assert.equal(guest.url, 'http://127.0.0.1:4312/start?x=1#top')
  assert.equal((await request(old)).cancel, true)
  assert.equal((await request(guest.url)).cancel, false)
})

test('navigation timeout stops the pending load without destroying the guest', async (t) => {
  const { attach, tab } = fixture()
  attach()
  const { guest, command } = tab(10)
  const { result: { page } } = await command(initial)
  let expired, started, cancel
  let closed = false
  const loading = new Promise((resolve) => { started = resolve })
  guest.loadURL = () => new Promise((_, reject) => { cancel = reject; started() })
  guest.isDestroyed = () => closed
  guest.close = () => { closed = true }
  guest.stop = t.mock.fn(() => cancel(new Error('load stopped')))
  const timer = t.mock.method(globalThis, 'setTimeout', (callback) => { expired = callback })
  const pending = command({ ...page, operation: 'navigate', url: 'http://localhost:3000/slow' })
  await loading
  expired()
  timer.mock.restore()
  assert.equal((await pending).error.code, 'timeout')
  assert.equal(guest.stop.mock.callCount(), 1)
  assert.equal(closed, false)
  assert.equal((await command({ ...page, operation: 'pages' })).result.page.url, initial.url)
})

test('fences guest, run, page and viewport across navigation and teardown', async () => {
  const { attach, tab, host, api, state } = fixture()
  attach()
  const { guest, command } = tab(10)
  const { result: { page } } = await command(initial)
  const click = { ...page, operation: 'pointer', action: 'click', x: 2, y: 5 }
  for (const [sender, id, run, request] of [[guest, 10, 'one', click], [host, 999, 'one', click], [host, 10, 'two', click],
    [host, 10, 'one', { ...click, page_id: 'wrong' }], [host, 10, 'one', { ...click, session_id: 'wrong' }]]) {
    assert.equal((await api.command(sender, id, run, request)).error.code, 'stale_target')
  }
  attach()
  tab(11)
  assert.ok((await api.command(host, 11, 'two', { ...initial, page_id: 'second' })).error)
  assert.ok((await api.command(host, 11, 'one', initial)).error)
  guest.emit('did-navigate-in-page')
  assert.equal((await command(click)).error.code, 'stale_target')
  const current = (await command({ ...page, operation: 'pages' })).result.page
  assert.ok(current.page_revision > page.page_revision)
  assert.notEqual(current.viewport_id, page.viewport_id)
  assert.equal((await command({ ...click, page_revision: current.page_revision })).error.code, 'stale_viewport')
  state.gateway = 'http://127.0.0.1:8999/'
  assert.equal((await command({ ...current, operation: 'pages' })).error.code, 'stale_target')
  state.gateway = gateway
  guest.emit('destroyed')
  assert.equal((await command({ ...current, operation: 'pages' })).error.code, 'stale_target')
})

test('typed input cannot inject code, CDP options or clipboard shortcuts; release lifts held input', async () => {
  const { attach, tab } = fixture()
  attach()
  const { command, calls } = tab(10)
  const { result: { page } } = await command(initial)
  const send = (operation, fields = {}) => command({ ...page, operation, ...fields })
  calls.length = 0
  for (const fields of [{ operation: 'Runtime.evaluate' }, { operation: 'constructor' },
    { operation: 'pointer', action: 'click', x: '1);alert(1)', y: 1 }, { operation: 'inspect', x: [1], y: 0 },
    { operation: 'scroll', x: 1, y: 1, delta_x: Infinity, delta_y: 0 }, { operation: 'key', key: 'Control+V' },
    { operation: 'key', key: 'v', modifiers: ['Meta'] }, { operation: 'key', key: 'Insert', modifiers: ['Shift'] }]) {
    assert.equal((await command({ ...page, ...fields })).error.code, 'invalid_request')
  }
  assert.equal(calls.length, 0)
  await send('key', { key: 'Control', action: 'down' })
  assert.equal((await send('key', { key: 'v' })).error.code, 'invalid_request')
  await send('pointer', { x: 10, y: 20, action: 'down', type: 'mouseReleased', commands: ['paste'] })
  await send('touch', { x: 10, y: 20, action: 'start' })
  await send('release-input')
  const events = calls.filter(({ method }) => method.startsWith('Input.'))
  assert.deepEqual(events.map(({ type }) => type), ['rawKeyDown', 'mouseMoved', 'mousePressed', 'touchStart', 'keyUp', 'mouseReleased', 'touchCancel'])
  assert.equal(events[2].commands, undefined)
  assert.equal(events[2].modifiers, 2)
})

test('names the first outside host a document was refused, from a request or the added policy, until it navigates', async () => {
  const { attach, tab, hooks } = fixture()
  attach()
  const { command, guest } = tab(10)
  const { result: { page } } = await command(initial)
  const host = async () => (await command({ ...page, operation: 'pages' })).result.page.blocked_host
  guest.emit('console-message', {}, 3, 'an app error about https://noise.example')
  // The site's own policy holds in the server browser too.
  guest.emit('console-message', {}, 3, `Connecting to 'http://127.0.0.1:4200/api' violates the following Content Security Policy directive: "connect-src 'none'". The action has been blocked.`)
  assert.equal(await host(), undefined)
  guest.emit('console-message', {}, 3, `Connecting to 'https://api.example.com/items' violates the following Content Security Policy directive: "connect-src 'self' http://localhost:3000 ws://localhost:3000". The action has been blocked.`)
  hooks.onBeforeRequest({ url: 'https://fonts.example.com/a.css', webContentsId: 10 }, () => {})
  assert.equal(await host(), 'api.example.com')
  guest.emit('did-navigate')
  assert.equal(await host(), undefined)
  hooks.onBeforeRequest({ url: 'https://fonts.example.com/a.css', webContentsId: 10 }, () => {})
  assert.equal(await host(), 'fonts.example.com')
})

test('fill treats strings as data, holds actual snapshot nodes and rejects detached references', async () => {
  const { attach, tab } = fixture()
  attach()
  const { command, world } = tab(10)
  const { result: { page } } = await command(initial)
  const field = { localName: 'input', type: 'password', value: 'private', isConnected: true, getClientRects: () => [1],
    getAttribute: () => null, focus() {}, dispatchEvent() {} }
  Object.assign(world, { NodeFilter: { SHOW_ELEMENT: 1 }, getComputedStyle: () => ({}), Event,
    document: { createTreeWalker() { let el = field; return { nextNode() { const result = el; el = null; return result } } } } })
  field.ownerDocument = Object.assign(world.document, { URL: initial.url })
  const snapshot = (await command({ ...page, operation: 'snapshot' })).result.snapshot
  assert.equal(snapshot.nodes[0].value, undefined)
  const fill = { ...page, operation: 'fill', node_id: snapshot.nodes[0].node_id, text: '"});globalThis.injected=true;//' }
  assert.ok((await command(fill)).result)
  assert.equal(field.value, fill.text)
  assert.equal(world.injected, undefined)
  field.isConnected = false
  assert.equal((await command(fill)).error.code, 'stale_target')
})

test('point inspection returns the React component and redacts form values without input', async () => {
  const { attach, tab } = fixture()
  attach()
  const { command, calls, world } = tab(10)
  const { result: { page } } = await command(initial)
  const field = { localName: 'input', id: 'pin', type: 'password', value: 'private', ownerDocument: world.document,
    attributes: [{ name: 'value', value: 'private' }], getRootNode: () => ({ querySelectorAll: () => [field] }),
    hasAttribute: () => false, getAttribute: () => null, getBoundingClientRect: () => ({ x: 1, y: 2, width: 40, height: 20 }),
    nodeType: 1, __reactFiber$test: { type: { displayName: 'LoginForm' } } }
  Object.assign(world.document, { elementFromPoint: (x, y) => x === 9 && y === 7 ? field : null,
    createTreeWalker: () => ({ nextNode: () => null }) })
  Object.assign(world, { CSS: { escape: (s) => s }, NodeFilter: { SHOW_TEXT: 4 }, Node: { ELEMENT_NODE: 1, TEXT_NODE: 3 },
    getComputedStyle: () => ({ getPropertyValue: () => '' }), scrollX: 4, scrollY: 9 })
  const { result: { element } } = await command({ ...page, operation: 'inspect', x: 9, y: 7 })
  assert.equal(element.selector, 'input#pin')
  assert.equal(element.component, 'LoginForm')
  assert.equal(element.scroll_y, 9)
  assert.ok(!JSON.stringify(element).includes('private'))
  assert.ok(!calls.some(({ method }) => method.startsWith('Input.')))
})

test('capture uses measured full-page bounds and a viewport-scoped JPEG for live frames', async () => {
  const { attach, tab } = fixture()
  attach()
  const { command, calls, guest } = tab(10)
  const { result: { page } } = await command(initial)
  const capture = await command({ ...page, operation: 'capture', full_page: true })
  assert.deepEqual(calls.find(({ method }) => method === 'Page.captureScreenshot').clip,
    { x: 0, y: 0, width: 1000, height: 2000, scale: 1 })
  assert.equal(capture.metadata.content_type, 'image/png')
  assert.equal(capture.metadata.viewport_id, '')
  assert.equal(capture.metadata.height, 2000)
  const frame = await command({ ...page, operation: 'frame' })
  assert.equal(frame.metadata.content_type, 'image/jpeg')
  assert.equal(frame.metadata.viewport_id, page.viewport_id)
  assert.equal(frame.metadata.width, page.width)
  guest.emit('did-navigate-in-page')
  assert.equal((await command({ ...page, operation: 'capture' })).error.code, 'stale_target')
  const next = await command({ ...page, operation: 'frame' })
  assert.notEqual(next.metadata.viewport_id, frame.metadata.viewport_id)
  assert.ok(next.metadata.sequence > frame.metadata.sequence)
})
