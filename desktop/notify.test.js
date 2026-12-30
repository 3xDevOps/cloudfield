'use strict'

const assert = require('node:assert/strict')
const fs = require('node:fs')
const Module = require('node:module')
const os = require('node:os')
const path = require('node:path')
const { test, beforeEach, after, mock } = require('node:test')

const shown = []
let badge = 0
let supported = true
let focused = null
const userData = fs.mkdtempSync(path.join(os.tmpdir(), 'cloudfield-notify-'))
after(() => fs.rmSync(userData, { recursive: true, force: true }))

class FakeNotification {
  static isSupported() {
    return supported
  }
  constructor(options) {
    this.options = options
    this.closed = false
    this.handlers = {}
  }
  on(name, handler) {
    this.handlers[name] = handler
  }
  show() {
    shown.push(this)
  }
  close() {
    this.closed = true
  }
}

const load = Module._load
Module._load = function (request, ...rest) {
  if (request === 'electron') {
    return {
      app: { setBadgeCount: (n) => { badge = n }, getPath: () => userData },
      BrowserWindow: { getFocusedWindow: () => focused },
      Notification: FakeNotification,
    }
  }
  return load.call(this, request, ...rest)
}
const notify = require('./notify')

let socket = null
globalThis.WebSocket = class {
  constructor() {
    socket = this
  }
  send() {}
  close() {}
}

const runs = new Map()
let readFails = false
const watches = new Map()
let cards = []
let mentions = []
let useAssistant = true
const decided = []
globalThis.fetch = async (url, init) => {
  if (url.endsWith('/server.info')) return { ok: true, json: async () => ({ member: { id: 'me' } }) }
  if (url.endsWith('/assistant.status')) return { ok: true, json: async () => ({ confirmations: cards, use_assistant: useAssistant }) }
  if (url.endsWith('/attention.list')) return { ok: true, json: async () => ({ items: [], mentions }) }
  if (url.endsWith('/member.list')) return { ok: true, json: async () => ({ members: [{ id: 'me', display_name: 'Me' }, { id: 'ada', display_name: '\u202eAda' }] }) }
  if (url.endsWith('/assistant.confirm')) {
    const params = JSON.parse(init.body)
    decided.push(params)
    const open = cards.some((c) => c.id === params.confirmation_id && c.state === 'pending')
    cards = cards.filter((c) => c.id !== params.confirmation_id)
    if (open) return { ok: true, json: async () => ({}) }
    return { ok: false, status: 404, json: async () => ({ error: { message: `assistant: no such pending confirmation: ${params.confirmation_id}` } }) }
  }
  if (url.endsWith('/watch.get')) {
    const got = watches.get(JSON.parse(init.body).watch_id)
    return { ok: Boolean(got), status: 404, json: async () => got }
  }
  const run = readFails ? undefined : runs.get(JSON.parse(init.body).run_id)
  return { ok: Boolean(run), status: 500, json: async () => ({ run }) }
}

let seq = 0

async function status(run, fields) {
  Object.assign(run, fields, { status_seq: ++seq })
  runs.set(run.id, { ...run })
  socket.onmessage({
    data: JSON.stringify({
      type: 'run.status',
      run_id: run.id,
      payload: {
        to: run.status,
        reason: run.reason,
        state: run.state,
        status_seq: run.status_seq,
        outcome_unseen: run.outcome_unseen,
        review: run.review,
      },
    }),
  })
  await new Promise((resolve) => setImmediate(resolve))
}

function lead(id) {
  return { id, member_id: 'me', title: `run ${id}`, status: 'running', state: 'working', reason: '', status_changed_at: '2026-10-16T00:00:00Z' }
}

let linked = []

beforeEach(() => {
  linked = []
  cards = []
  mentions = []
  useAssistant = true
  decided.length = 0
  watches.clear()
  shown.length = 0
  readFails = false
  supported = true
  focused = null
  notify.start('127.0.0.1:1', 'http://127.0.0.1:1/?token=t', () => {}, (link) => linked.push(link))
})

async function review(run, value) {
  Object.assign(run, { review: value, status_seq: ++seq })
  runs.set(run.id, { ...run })
  socket.onmessage({ data: JSON.stringify({ type: 'run.review', run_id: run.id, payload: { review: value, status_seq: run.status_seq } }) })
  await new Promise((resolve) => setImmediate(resolve))
}

test('waiting and working never notify', async () => {
  const run = lead('r1')
  await status(run, { status: 'needs-attention', state: 'idle', reason: 'agent idle' })
  await status(run, { state: 'waiting', reason: 'turn ended without a report' })
  await status(run, { state: 'waiting', reason: 'no update for 30m' })
  await status(run, { state: 'waiting-agents', reason: 'waiting on 3 child runs' })
  await status(run, { state: 'waiting-ci', reason: 'CI on PR 12' })
  await status(run, { status: 'running', state: 'waiting-tools', reason: '' })
  await status(run, { state: 'working' })
  assert.equal(shown.length, 0)
  assert.equal(badge, 0)
})

test('a need notifies once with the server reason, and clears when it ends', async () => {
  const run = lead('r2')
  await status(run, { status: 'needs-attention', state: 'needs-you', reason: 'blocked: no credentials for the registry' })
  assert.equal(shown.length, 1)
  assert.equal(shown[0].options.title, 'run r2')
  assert.equal(shown[0].options.body, 'Blocked: no credentials for the registry')
  assert.equal(badge, 1)

  await status(run, {})
  assert.equal(shown.length, 1, 'a status_seq bump on the same need stays quiet')

  await status(run, { status: 'running', state: 'working', reason: '' })
  assert.ok(shown[0].closed)
  assert.equal(badge, 0)
})

test('the filtered Waiting count supersedes the live tail, including zero and after a socket gap', async () => {
  const run = lead('filtered')
  await status(run, { state: 'needs-you', reason: 'blocked: credentials' })
  notify.setNeedsYouCount(0)
  assert.equal(badge, 0)
  await status(lead('other'), { state: 'disconnected' })
  assert.equal(badge, 0)
  notify.setNeedsYouCount(3)
  mentions = [mention('already-counted')]
  await mentionsChanged()
  assert.equal(badge, 3, 'the dashboard already counted this mention')
  for (const value of [-1, 1.2, '2', Number.MAX_SAFE_INTEGER]) notify.setNeedsYouCount(value)
  await status(run, { state: 'working' })
  assert.equal(badge, 3)
  socket.onclose()
  assert.equal(badge, 3)
  notify.stop()
  assert.equal(badge, 0)
})

test('Ignore survives a new process and port, not a different server or member, and Restore removes it', () => {
  const identity = 'http://127.0.0.1:1\0host\0me'
  const keys = [JSON.stringify(['run', 'blocked', null, null, '2026-10-16T00:00:00.456Z']), 'merge:one']
  notify.saveIgnored(identity, keys)
  notify.saveIgnored(identity, [{ summary: 'not a key' }])
  notify.saveIgnored(identity, ['x'.repeat(1025)])
  notify.saveIgnored(identity, Array(4097).fill('merge:two'))
  notify.stop()
  delete require.cache[require.resolve('./notify')]
  const next = require('./notify')
  next.start('127.0.0.1:2', 'http://127.0.0.1:2/?token=t', () => {}, () => {})
  try {
    next.saveIgnored(identity, [])
    assert.equal(next.readIgnored(identity), undefined)
    assert.deepEqual(next.readIgnored('http://127.0.0.1:2\0host\0another'), [])
    assert.deepEqual(next.readIgnored('http://127.0.0.1:2\0another\0me'), [])
    const current = 'http://127.0.0.1:2\0host\0me'
    assert.deepEqual(next.readIgnored(current), keys)
    next.saveIgnored(current, [])
    assert.deepEqual(next.readIgnored(current), [])
  } finally {
    next.stop()
    notify.saveIgnored(identity, [])
  }
})

test('a repeated ignored status stays quiet after launch, not a new blocker in the same second', async (t) => {
  const run = lead('ignored-status')
  const identity = 'http://127.0.0.1:1\0\0me'
  let since = '2026-10-16T00:00:00.123456789Z'
  notify.saveIgnored(identity, [JSON.stringify([run.id, 'blocked', null, null, since])])
  t.after(() => notify.saveIgnored('http://127.0.0.1:2\0\0me', []))
  const fetch = globalThis.fetch
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    if (!url.endsWith('/attention.list')) return fetch(url, init)
    const item = { run_id: run.id, kind: 'blocked', status_seq: run.status_seq, since }
    return { ok: true, json: async () => ({ items: [item] }) }
  })
  notify.start('127.0.0.1:2', 'http://127.0.0.1:2/?token=t', () => {}, () => {})
  await status(run, { state: 'needs-you', reason: 'blocked: credentials' })
  assert.equal(shown.length, 0)
  since = '2026-10-16T00:00:00.987654321Z'
  await status(run, {})
  assert.equal(shown.length, 1)
  const current = 'http://127.0.0.1:2\0\0me'
  notify.saveIgnored(current, [...notify.readIgnored(current), JSON.stringify([run.id, 'blocked', null, null, since])])
  await new Promise((resolve) => setImmediate(resolve))
  assert.ok(shown[0].closed)
})

test('a held start uses the real failure time, not the unchanged first hold time', async (t) => {
  const run = lead('held-start')
  const identity = 'http://127.0.0.1:1\0\0me'
  const since = '2026-10-15T00:00:00Z'
  let changed = '2026-10-16T00:00:00.123Z'
  const fetch = globalThis.fetch
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    if (!url.endsWith('/attention.list')) return fetch(url, init)
    const item = { run_id: run.id, kind: 'needs-input', status_seq: run.status_seq, since, status_changed_at: changed }
    return { ok: true, json: async () => ({ items: [item] }) }
  })
  notify.saveIgnored(identity, [JSON.stringify([run.id, 'needs-input', null, null, changed])])
  t.after(() => notify.saveIgnored(identity, []))
  await status(run, { state: 'needs-you', reason: 'sandbox did not start: first' })
  assert.equal(shown.length, 0)
  changed = '2026-10-16T00:00:00.456Z'
  await status(run, { reason: 'sandbox did not start: second' })
  assert.deepEqual(shown.map((n) => n.options.body), ['Sandbox did not start: second'])
})

for (const kind of ['permission', 'question', 'ask']) {
  test(`Ignore closes a ${kind} and silences repeats across launch, not a new decision`, async (t) => {
    const run = lead(`ignored-${kind}`)
    const identity = 'http://127.0.0.1:1\0\0me'
    const since = '2026-10-16T00:00:00.123Z'
    const decision = kind === 'ask' ? { question: { id: 'q1', version: 1 } } : { request: { id: 'q1' } }
    const items = [{ run_id: run.id, kind, since, ...decision }]
    const fetch = globalThis.fetch
    const calls = []
    t.mock.method(globalThis, 'fetch', async (url, init) => {
      calls.push(url.split('/').at(-1))
      if (!url.endsWith('/attention.list')) return fetch(url, init)
      return { ok: true, json: async () => ({ items }) }
    })
    await status(run, { state: 'needs-you', reason: 'waiting for input' })
    assert.equal(shown.length, 1)
    notify.saveIgnored(identity, [JSON.stringify([run.id, kind, 'q1', decision.question?.version, since])])
    t.after(() => notify.saveIgnored(identity, []))
    await new Promise((resolve) => setImmediate(resolve))
    assert.ok(shown[0].closed)
    await status(run, { reason: 'stalled: no output or file changes for 30m' })
    assert.equal(badge, 0)
    notify.start('127.0.0.1:1', 'http://127.0.0.1:1/?token=t', () => {}, () => {})
    await status(run, {})
    assert.equal(shown.length, 1)
    assert.ok(calls.every((method) => ['run.get', 'server.info', 'attention.list'].includes(method)))
    if (kind === 'ask') decision.question.version++
    else if (kind === 'permission') items.push({ run_id: run.id, kind, since, request: { id: 'q2' } })
    else items[0].since = '2026-10-16T00:00:00.456Z'
    await status(run, {})
    assert.equal(shown.length, 2)
    assert.equal(badge, 1)
  })
}

test('a paused run never notifies', async () => {
  const paused = lead('r3')
  paused.paused = true
  await status(paused, { status: 'needs-attention', state: 'needs-you', reason: 'needs input: pick a database' })
  assert.equal(shown.length, 0)
})

test('interrupted and cancelled turns stay quiet; hard stops and stalls need a person', async () => {
  const cancelled = lead('r10')
  await status(cancelled, { status: 'needs-attention', state: 'idle', reason: 'turn cancelled' })
  assert.equal(shown.length, 0)

  const interrupted = lead('r11')
  await status(interrupted, { status: 'needs-attention', state: 'needs-you', reason: 'turn interrupted' })
  const stopped = lead('r12')
  await status(stopped, { status: 'needs-attention', state: 'needs-you', reason: 'turn ended: max_tokens' })
  const refused = lead('r15')
  await status(refused, { status: 'needs-attention', state: 'needs-you', reason: 'turn ended: refusal' })
  const refusing = lead('r16')
  await status(refusing, { status: 'needs-attention', state: 'needs-you', reason: 'The model provider refused 3 turns in a row' })
  const stranded = lead('r13')
  await status(stranded, { status: 'needs-attention', state: 'needs-you', cause: 'wait-fault', reason: 'wait broken: run:run-1:finished resolved, but the agent was not woken' })
  await status(lead('r14'), { status: 'needs-attention', state: 'needs-you', cause: 'stall', reason: 'wait broken: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress: interrupt the turn, or wait for it' })
  assert.deepEqual(shown.map((n) => n.options.body), [
    'Turn ended (max_tokens), send a message to continue',
    'Turn ended (refusal), send a message to continue',
    'The model provider refused 3 turns in a row',
    'Wait broken, send a message to continue: run:run-1:finished resolved, but the agent was not woken',
    'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress: interrupt the turn, or wait for it',
  ])
})

test('an unseen failure needs you until the owner sees it', async () => {
  const run = lead('r5')
  await status(run, { status: 'needs-attention', state: 'failed', reason: 'agent reported failure', outcome_unseen: true })
  assert.equal(shown.length, 1)
  assert.equal(badge, 1)
  socket.onmessage({ data: JSON.stringify({ type: 'run.outcome_seen', run_id: 'r5', payload: {} }) })
  assert.ok(shown[0].closed)
  assert.equal(badge, 0)
})

test('a success ready for review clears the previous blocker without a replacement', async () => {
  const run = lead('r6')
  await status(run, { status: 'needs-attention', state: 'needs-you', reason: 'blocked: credentials' })
  await status(run, { state: 'finished', reason: 'agent reported success', outcome_unseen: true, review: 'ready' })
  assert.equal(shown.length, 1)
  assert.ok(shown[0].closed)
  assert.equal(badge, 0)
})

test('a run waiting on subsessions, CI or a process never notifies or counts', async () => {
  const run = { ...lead('r20'), acp: true }
  await status(run, { status: 'needs-attention', state: 'waiting-agents', reason: 'waiting on 2 subsessions' })
  await status(run, { state: 'waiting-ci', reason: 'CI on PR 12' })
  await status(run, { state: 'waiting-tools', reason: 'release build' })
  const child = { ...lead('r21'), acp: true, parent_run_id: 'r20' }
  await status(child, { status: 'needs-attention', state: 'waiting-ci', reason: 'CI on PR 13' })
  assert.equal(shown.length, 0)
  assert.equal(badge, 0)
})

test('terminal results stay quiet even if unseen', async () => {
  await status(lead('r9'), { status: 'completed', state: '', reason: 'agent reported success', outcome_unseen: true, review: 'ready' })
  await status(lead('r10'), { status: 'failed', state: 'failed', reason: 'agent failed', outcome_unseen: true })
  await status(lead('r11'), { status: 'interrupted', state: 'needs-you', reason: 'server restarted', outcome_unseen: true })
  assert.equal(shown.length, 0)
  assert.equal(badge, 0)
})

test("another member's run never notifies or counts", async () => {
  const run = { ...lead('r7'), member_id: 'someone-else' }
  await status(run, { status: 'needs-attention', state: 'needs-you', reason: 'blocked: no credentials for the registry' })
  await status(run, { state: 'finished', reason: 'agent reported success', outcome_unseen: true, review: 'ready' })
  assert.equal(shown.length, 0)
  assert.equal(badge, 0)
})

test('a failed read announces nothing, and the next read announces the need once', async () => {
  const run = lead('r8')
  readFails = true
  await status(run, { status: 'needs-attention', state: 'needs-you', reason: 'needs input: pick a database' })
  assert.equal(shown.length, 0)
  assert.equal(badge, 0)

  readFails = false
  await status(run, {})
  assert.equal(shown.length, 1)
  assert.equal(shown[0].options.body, 'pick a database')
  assert.equal(badge, 1)
  await status(run, {})
  assert.equal(shown.length, 1)
})

test('an update notifies once per key, across a sidecar respawn', () => {
  let clicks = 0
  const update = { key: 'cli:v1.2.0', title: 'Cloudfield 1.2.0 is available', body: 'Run cloudfield update' }
  notify.showUpdate(update, () => clicks++)
  assert.equal(shown.length, 1)
  assert.equal(shown[0].options.title, 'Cloudfield 1.2.0 is available')
  assert.equal(shown[0].options.body, 'Run cloudfield update')
  shown[0].handlers.click()
  assert.equal(clicks, 1)

  notify.start('127.0.0.1:1', 'http://127.0.0.1:1/?token=t', () => {}, () => {})
  notify.showUpdate(update, () => {})
  assert.equal(shown.length, 1)
  notify.showUpdate({ ...update, key: 'server:v1.2.0' }, () => {})
  assert.equal(shown.length, 2)
  notify.showUpdate({ ...update, key: 'cli:v1.3.0' }, () => {})
  assert.equal(shown.length, 3)
  assert.deepEqual(JSON.parse(fs.readFileSync(path.join(userData, 'announced-updates.json'), 'utf8')), [
    'cli:v1.2.0',
    'server:v1.2.0',
    'cli:v1.3.0',
  ])
})

test('a focused window gets no update notification, and a later unfocused call still does', () => {
  const update = { key: 'cli:v2.0.0', title: 'Cloudfield 2.0.0 is available', body: '' }
  focused = {}
  notify.showUpdate(update, () => {})
  assert.equal(shown.length, 0)
  focused = null
  notify.showUpdate(update, () => {})
  assert.equal(shown.length, 1)
})

test('no update notification where notifications are unsupported', () => {
  supported = false
  notify.showUpdate({ key: 'cli:v3.0.0', title: 'Cloudfield 3.0.0 is available', body: '' }, () => {})
  assert.equal(shown.length, 0)
})

async function watchChanged(payload) {
  socket.onmessage({ data: JSON.stringify({ type: 'watch.changed', payload }) })
  await new Promise((resolve) => setImmediate(resolve))
  await new Promise((resolve) => setImmediate(resolve))
}

function watchWith(id, target, notice) {
  watches.set(id, {
    watch: { id, target, link: '/?page=settings&id=watches&watch=' + id },
    notifications: [{ id: 'not-1', watch_id: id, title: 'PR #12 merged on GitHub', body: 'acme/app', link: 'https://github.com/acme/app/pull/12', ...notice }],
  })
}

test("a watch notice shows natively and opens its link; another member's never does", async () => {
  watchWith('wat-1', { kind: 'pr', repo: 'acme/app', number: 12 }, { condition: 'merged' })
  await watchChanged({ watch_id: 'wat-1', member_id: 'me', notification_id: 'not-1' })
  assert.equal(shown.length, 1)
  assert.equal(shown[0].options.title, 'PR #12 merged on GitHub')
  assert.equal(shown[0].options.body, 'acme/app')
  shown[0].handlers.click()
  assert.deepEqual(linked, ['https://github.com/acme/app/pull/12'])

  await watchChanged({ watch_id: 'wat-1', member_id: 'someone-else', notification_id: 'not-1' })
  await watchChanged({ watch_id: 'wat-1', member_id: 'me' })
  assert.equal(shown.length, 1, 'only a new notice for this member shows')
})

test('Ignore covers watch and assistant alerts for the same request, not another account or a new blocker', async (t) => {
  const run = lead('watched-request')
  const identity = 'http://127.0.0.1:1\0\0me'
  const since = '2026-10-16T00:00:00Z'
  const items = [{ run_id: run.id, kind: 'permission', request: { id: 'p1' }, since }]
  const keys = [JSON.stringify([run.id, 'permission', 'p1', null, since])]
  const fetch = globalThis.fetch
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    if (!url.endsWith('/attention.list')) return fetch(url, init)
    return { ok: true, json: async () => ({ items }) }
  })
  const other = 'http://127.0.0.1:1\0\0other'
  notify.saveIgnored(other, keys)
  t.after(() => {
    notify.saveIgnored(identity, [])
    notify.saveIgnored(other, [])
  })
  await status(run, { state: 'needs-you' })
  assert.equal(shown.length, 1)
  notify.saveIgnored(identity, keys)
  await new Promise((resolve) => setImmediate(resolve))
  watchWith('wat-request', { kind: 'run', run_id: run.id }, { condition: 'needs_you' })
  await watchChanged({ watch_id: 'wat-request', member_id: 'me', notification_id: 'not-1' })
  socket.onmessage({ data: JSON.stringify({ type: 'assistant.notice', payload: { kind: 'needs_attention', run_id: run.id, member_id: 'me' } }) })
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(shown.length, 1)
  items.push({ run_id: run.id, kind: 'blocked', since })
  await status(run, { reason: 'blocked: credentials' })
  assert.deepEqual(shown.map((n) => n.options.body), ['Waiting for your reply', 'Blocked: credentials'])
})

test('a watched need and the same run.status need show once', async () => {
  const run = lead('r9')
  watchWith('wat-2', { kind: 'run', run_id: 'r9' }, { condition: 'needs_you', title: 'run r9 needs you', link: '/?run=r9' })
  await status(run, { status: 'needs-attention', state: 'needs-you', reason: 'needs input: pick a database' })
  await watchChanged({ watch_id: 'wat-2', member_id: 'me', notification_id: 'not-1' })
  assert.equal(shown.length, 1)
})

test('a live failure and its watched need show once, in either order', async () => {
  const first = lead('r17')
  watchWith('wat-7', { kind: 'run', run_id: 'r17' }, { condition: 'needs_you', title: 'run r17 failed', link: '/?run=r17' })
  await status(first, { status: 'needs-attention', state: 'failed', reason: 'agent reported failure', outcome_unseen: true })
  await watchChanged({ watch_id: 'wat-7', member_id: 'me', notification_id: 'not-1' })
  assert.equal(shown.length, 1)

  const second = lead('r18')
  watchWith('wat-8', { kind: 'run', run_id: 'r18' }, { condition: 'needs_you', title: 'run r18 failed', link: '/?run=r18' })
  await watchChanged({ watch_id: 'wat-8', member_id: 'me', notification_id: 'not-1' })
  await status(second, { status: 'needs-attention', state: 'failed', reason: 'agent reported failure', outcome_unseen: true })
  assert.equal(shown.length, 2)
})

test('a success ready for review and its watched finish show once, in either order', async () => {
  const first = lead('r13')
  watchWith('wat-3', { kind: 'run', run_id: 'r13' }, { condition: 'finished', title: 'Agent reported done', link: '/?run=r13' })
  await status(first, { status: 'needs-attention', state: 'finished', reason: 'agent reported success', outcome_unseen: true, review: 'ready' })
  await watchChanged({ watch_id: 'wat-3', member_id: 'me', notification_id: 'not-1' })
  assert.equal(shown.length, 1)

  const second = lead('r16')
  watchWith('wat-6', { kind: 'run', run_id: 'r16' }, { condition: 'finished', title: 'Agent reported done', link: '/?run=r16' })
  await watchChanged({ watch_id: 'wat-6', member_id: 'me', notification_id: 'not-1' })
  await status(second, { status: 'needs-attention', state: 'finished', reason: 'agent reported success', outcome_unseen: true, review: 'ready' })
  assert.equal(shown.length, 2)
  assert.equal(shown[1].options.title, 'Agent reported done')
})

test('a watched need shown before its run.status closes when the need is answered', async () => {
  const run = lead('r14')
  watchWith('wat-4', { kind: 'run', run_id: 'r14' }, { condition: 'needs_you', title: 'run r14 needs you', link: '/?run=r14' })
  await watchChanged({ watch_id: 'wat-4', member_id: 'me', notification_id: 'not-1' })
  await status(run, { status: 'needs-attention', state: 'needs-you', reason: 'needs input: pick a database' })
  assert.equal(shown.length, 1)
  assert.equal(badge, 1)

  await status(run, { status: 'running', state: 'working', reason: '' })
  assert.ok(shown[0].closed)
  assert.equal(badge, 0)
})

test('a watched need shown after its run.status closes with it', async () => {
  const run = lead('r15')
  await status(run, { status: 'needs-attention', state: 'needs-you', reason: 'needs input: pick a database' })
  watchWith('wat-5', { kind: 'run', run_id: 'r15' }, { condition: 'needs_you', title: 'run r15 needs you', link: '/?run=r15' })
  const now = Date.now()
  mock.method(Date, 'now', () => now + 6000)
  await watchChanged({ watch_id: 'wat-5', member_id: 'me', notification_id: 'not-1' })
  assert.equal(shown.length, 2)

  await status(run, { status: 'running', state: 'working', reason: '' })
  assert.ok(shown.every((n) => n.closed))
  mock.restoreAll()
})

test('a finish right after a need still shows, and stays until its outcome is seen', async () => {
  const run = lead('r17')
  await status(run, { status: 'needs-attention', state: 'needs-you', reason: 'needs input: pick a database' })
  watchWith('wat-7', { kind: 'run', run_id: 'r17' }, { condition: 'finished', title: 'Stopped', link: '/?run=r17' })
  await watchChanged({ watch_id: 'wat-7', member_id: 'me', notification_id: 'not-1' })
  assert.equal(shown.length, 2)
  await status(run, { status: 'killed', state: 'finished', reason: 'killed' })
  assert.ok(shown[0].closed, 'the need ended')
  assert.ok(!shown[1].closed, 'the finish stays')
  socket.onmessage({ data: JSON.stringify({ type: 'run.outcome_seen', run_id: 'r17', payload: {} }) })
  assert.ok(shown[1].closed)
})

test('a watched finish shown before its run.status closes when the success is put off', async () => {
  const run = lead('r18')
  watchWith('wat-8', { kind: 'run', run_id: 'r18' }, { condition: 'finished', title: 'Agent reported done', link: '/?run=r18' })
  await watchChanged({ watch_id: 'wat-8', member_id: 'me', notification_id: 'not-1' })
  await status(run, { status: 'needs-attention', state: 'finished', reason: 'agent reported success', outcome_unseen: true, review: 'ready' })
  assert.equal(shown.length, 1)
  await review(run, 'later')
  assert.ok(shown[0].closed)
})

test("an assistant-made watch's notice is left to its assistant.notice", async () => {
  watches.set('wat-9', {
    watch: { id: 'wat-9', source: 'assistant', target: { kind: 'run', run_id: 'r19' }, link: '/?run=r19' },
    notifications: [{ id: 'not-1', watch_id: 'wat-9', condition: 'finished', title: 'Agent reported done', body: '', link: '/?run=r19' }],
  })
  await watchChanged({ watch_id: 'wat-9', member_id: 'me', notification_id: 'not-1' })
  assert.equal(shown.length, 0)
})

test('an assistant watch the member asked for too shows natively while the assistant is off', async () => {
  const notifications = [{ id: 'not-1', watch_id: 'wat-9', condition: 'ci', title: 'CI failed', body: '', link: '/?run=r19' }]
  watches.set('wat-9', { watch: { id: 'wat-9', source: 'assistant', adopted: true, target: { kind: 'run', run_id: 'r19' }, link: '/?run=r19' }, notifications })
  await watchChanged({ watch_id: 'wat-9', member_id: 'me', notification_id: 'not-1' })
  assert.equal(shown.length, 0)
  useAssistant = false
  await watchChanged({ watch_id: 'wat-9', member_id: 'me', notification_id: 'not-1' })
  assert.equal(shown.length, 1)
  watches.set('wat-9', { watch: { id: 'wat-9', source: 'assistant', target: { kind: 'run', run_id: 'r19' }, link: '/?run=r19' }, notifications })
  await watchChanged({ watch_id: 'wat-9', member_id: 'me', notification_id: 'not-1' })
  assert.equal(shown.length, 1)
})

test('a lost connection or a stop closes the watch notices it can no longer end', async () => {
  watchWith('wat-10', { kind: 'run', run_id: 'r20' }, { condition: 'needs_you', title: 'run r20 needs you', link: '/?run=r20' })
  await watchChanged({ watch_id: 'wat-10', member_id: 'me', notification_id: 'not-1' })
  watchWith('wat-11', { kind: 'run', run_id: 'r21' }, { condition: 'finished', title: 'Agent reported done', link: '/?run=r21' })
  await watchChanged({ watch_id: 'wat-11', member_id: 'me', notification_id: 'not-1' })
  assert.equal(shown.length, 2)
  socket.onclose()
  assert.ok(shown.every((n) => n.closed))

  notify.start('127.0.0.1:1', 'http://127.0.0.1:1/?token=t', () => {}, () => {})
  watchWith('wat-12', { kind: 'run', run_id: 'r22' }, { condition: 'needs_you', title: 'run r22 needs you', link: '/?run=r22' })
  await watchChanged({ watch_id: 'wat-12', member_id: 'me', notification_id: 'not-1' })
  notify.stop()
  assert.ok(shown[2].closed)
})

test('a watched need or finish that ends while its watch is read never shows', async () => {
  const fetched = globalThis.fetch
  let release
  const held = new Promise((resolve) => { release = resolve })
  globalThis.fetch = async (url, init) => {
    if (url.endsWith('/watch.get')) await held
    return fetched(url, init)
  }
  try {
    const run = lead('r23')
    await status(run, { status: 'needs-attention', state: 'needs-you', reason: 'needs input: pick a database' })
    watchWith('wat-13', { kind: 'run', run_id: 'r23' }, { condition: 'needs_you', title: 'run r23 needs you', link: '/?run=r23' })
    watchWith('wat-14', { kind: 'run', run_id: 'r24' }, { condition: 'finished', title: 'Agent reported done', link: '/?run=r24' })
    const now = Date.now()
    mock.method(Date, 'now', () => now + 6000)
    const pending = Promise.all([
      watchChanged({ watch_id: 'wat-13', member_id: 'me', notification_id: 'not-1' }),
      watchChanged({ watch_id: 'wat-14', member_id: 'me', notification_id: 'not-1' }),
    ])
    await status(run, { status: 'running', state: 'working', reason: '' })
    socket.onmessage({ data: JSON.stringify({ type: 'run.outcome_seen', run_id: 'r24', payload: {} }) })
    release()
    await pending
    await new Promise((resolve) => setImmediate(resolve))
    assert.equal(shown.length, 1, 'only the run.status need showed')
  } finally {
    globalThis.fetch = fetched
    mock.restoreAll()
  }
})

test('a watch notice read when the connection drops never shows', async () => {
  const fetched = globalThis.fetch
  let release
  const held = new Promise((resolve) => { release = resolve })
  globalThis.fetch = async (url, init) => {
    if (url.endsWith('/watch.get')) await held
    return fetched(url, init)
  }
  try {
    watchWith('wat-15', { kind: 'pr', repo: 'acme/app', number: 12 }, { condition: 'merged' })
    const pending = watchChanged({ watch_id: 'wat-15', member_id: 'me', notification_id: 'not-1' })
    socket.onclose()
    release()
    await pending
    await new Promise((resolve) => setImmediate(resolve))
    assert.equal(shown.length, 0)
  } finally {
    globalThis.fetch = fetched
  }
})

test("a subsession's outcome never notifies or counts, whatever its parent does", async () => {
  const parent = { ...lead('r22'), acp: true }
  await status(parent, { status: 'needs-attention', state: 'waiting-agents', reason: 'waiting for 1 subsession' })
  const child = { ...lead('r23'), acp: true, parent_run_id: 'r22' }
  await status(child, { status: 'needs-attention', state: 'failed', reason: 'agent reported failure', outcome_unseen: true })
  await status(parent, { state: 'waiting', reason: 'turn ended without a report' })
  await status(child, { state: 'finished', reason: 'agent reported success', outcome_unseen: false, review: 'ready' })
  await status(parent, { status: 'completed', state: '' })
  await status(child, { status: 'completed', state: '', review: 'ready' })
  assert.equal(shown.length, 0)
  assert.equal(badge, 0)

  const asks = { ...lead('r25'), acp: true, parent_run_id: 'r22' }
  await status(asks, { status: 'needs-attention', state: 'needs-you', reason: 'blocked: no credentials for the registry' })
  assert.equal(shown.length, 1, "a subsession's request of a person still notifies")
  assert.equal(badge, 1)
})

test('a detached subsession notifies like any session', async () => {
  const run = { ...lead('r26'), parent_run_id: 'r22', detached: true }
  await status(run, { status: 'needs-attention', state: 'failed', reason: 'agent reported failure', outcome_unseen: true })
  assert.equal(shown.length, 1)
  assert.equal(badge, 1)
})

test("a follow-up leaves a requested watch's finish visible", async () => {
  const run = lead('r28')
  watchWith('wat-28', { kind: 'run', run_id: 'r28' }, { condition: 'finished', title: 'Agent reported done', link: '/?run=r28' })
  await watchChanged({ watch_id: 'wat-28', member_id: 'me', notification_id: 'not-1' })
  const now = Date.now()
  mock.method(Date, 'now', () => now + 6000)
  await status(run, { status: 'needs-attention', state: 'finished', reason: 'agent reported success', review: 'ready' })
  assert.equal(shown.length, 1)
  await status(run, { status: 'running', state: 'working', reason: '', review: '' })
  assert.ok(!shown[0].closed, "the watch's notice stays")
  mock.restoreAll()
})

test('a disconnect after a success still needs a person', async () => {
  const run = { ...lead('r29'), acp: true }
  await status(run, { status: 'needs-attention', state: 'finished', reason: 'agent reported success', review: 'ready' })
  await status(run, { state: 'disconnected', reason: 'enhanced session ended: exit code 1' })
  assert.equal(shown.length, 1)
  assert.equal(shown[0].options.body, 'Agent disconnected: exit code 1')
  assert.equal(badge, 1)
})

test("a handoff closes the former owner's need", async () => {
  const run = { ...lead('r30'), acp: true }
  await status(run, { status: 'needs-attention', state: 'needs-you', reason: 'blocked: no credentials' })
  assert.equal(shown.length, 1)
  run.member_id = 'someone-else'
  await status(run, { state: 'disconnected', reason: 'enhanced session ended: exit code 1' })
  assert.ok(shown[0].closed)
  assert.equal(shown.length, 1)
})

async function cardsChanged(member = 'me') {
  socket.onmessage({ data: JSON.stringify({ type: 'assistant.cards', payload: { member_id: member } }) })
  for (let i = 0; i < 5; i++) await new Promise((resolve) => setImmediate(resolve))
}

test('an assistant card offers Review, which opens it, and Decline, which decides it once through the gateway', async () => {
  cards = [{ id: 'c1', state: 'pending', summary: 'Launch claude in api: "Write the docs"' }, { id: 'c2', state: 'running', summary: 'Already approved' }]
  await cardsChanged()
  assert.equal(shown.length, 1)
  assert.equal(shown[0].options.body, 'Launch claude in api: "Write the docs"')
  assert.deepEqual(shown[0].options.actions.map((a) => a.text), ['Review…', 'Decline'])
  shown[0].handlers.click()
  shown[0].handlers.action({}, 0)
  assert.deepEqual(linked, ['/?assistant=1&card=c1', '/?assistant=1&card=c1'])
  assert.equal(decided.length, 0, 'nothing approves from the notification')

  await cardsChanged()
  assert.equal(shown.length, 1, 'a card already shown is not shown again')

  shown[0].handlers.action({}, 1)
  for (let i = 0; i < 5; i++) await new Promise((resolve) => setImmediate(resolve))
  assert.deepEqual(decided, [{ confirmation_id: 'c1', approve: false }])
  assert.ok(shown[0].closed)
  assert.equal(shown[1].options.body, 'Declined here: Launch claude in api: "Write the docs"')

  // A replayed action on a card decided elsewhere shows the server's refusal, and stays.
  shown[0].handlers.action({}, 1)
  for (let i = 0; i < 5; i++) await new Promise((resolve) => setImmediate(resolve))
  assert.equal(decided.length, 2)
  assert.equal(shown[2].options.body, 'Not decided: assistant: no such pending confirmation: c1')
  assert.equal(shown[2].options.timeoutType, 'never')
})

test('a preference card or one too long to show whole opens the card instead of deciding', async () => {
  cards = [
    { id: 'c4', state: 'pending', method: 'assistant.forget', private: true, summary: 'Forget "I prefer tabs"' },
    { id: 'c5', state: 'pending', method: 'run.launch', summary: 'word '.repeat(60) },
    { id: 'c7', state: 'pending', method: 'run.launch', private: true, summary: 'Launch claude in api: "always use tabs"' },
  ]
  await cardsChanged()
  assert.equal(shown.length, 3)
  assert.equal(shown[0].options.body, 'Forget a saved preference. Open to review.')
  assert.equal(shown[0].options.actions, undefined)
  assert.equal(shown[1].options.actions, undefined)
  assert.equal(shown[1].handlers.action, undefined)
  assert.ok(shown[1].options.body.endsWith('… Open to read the rest.'))
  assert.equal(shown[2].options.body, 'An action that uses a saved preference. Open to review.')
  assert.equal(shown[2].options.actions, undefined)
})

test('an ignored pending card closes and does not replay on the next launch', async (t) => {
  cards = [{ id: 'ignored-card', state: 'pending', summary: 'First' }]
  await cardsChanged()
  const identity = 'http://127.0.0.1:1\0\0me'
  notify.saveIgnored(identity, [JSON.stringify(['', 'assistant_card', 'ignored-card', null, '2026-10-16T00:00:00Z'])])
  t.after(() => notify.saveIgnored(identity, []))
  assert.ok(shown[0].closed)
  cards.push({ id: 'next-card', state: 'pending', summary: 'Second' })
  notify.start('127.0.0.1:1', 'http://127.0.0.1:1/?token=t', () => {}, () => {})
  socket.onmessage({ data: JSON.stringify({ ok: true }) })
  await cardsChanged()
  assert.deepEqual(shown.map((n) => n.options.body), ['First', 'Second'])
})

test('cards pending when the app connects show once', async () => {
  cards = [{ id: 'c6', state: 'pending', summary: 'Stop run-8x2' }]
  socket.onmessage({ data: JSON.stringify({ ok: true }) })
  await cardsChanged()
  assert.equal(shown.length, 1)
})

test('a card decided on another device closes here, and another member’s cards never show', async () => {
  cards = [{ id: 'c3', state: 'pending', summary: 'Stop run-8x2' }]
  await cardsChanged('someone-else')
  assert.equal(shown.length, 0)
  await cardsChanged()
  assert.equal(shown.length, 1)
  cards = []
  await cardsChanged()
  assert.ok(shown[0].closed)
})

function mention(id, fields) {
  return { message_id: id, kind: 'comment', run_id: 'run-1', workspace_id: 'ws', title: 'Fix the login redirect', from: 'ada', body: 'Me is this\nthe right table?', ...fields }
}

async function mentionsChanged(member = 'me') {
  socket.onmessage({ data: JSON.stringify({ type: 'room.mention', payload: { member_id: member } }) })
  for (let i = 0; i < 8; i++) await new Promise((resolve) => setImmediate(resolve))
}

test('a mention shows once, opens the session at its message, and closes when it is seen anywhere', async () => {
  mentions = [mention('m1')]
  await mentionsChanged('someone-else')
  assert.equal(shown.length, 0, "another member's mention never shows")
  await mentionsChanged()
  assert.deepEqual(shown[0].options, { title: 'Ada mentioned you', body: 'Fix the login redirect: Me is this the right table?' })
  assert.equal(badge, 1)
  mentions = [...mentions, mention('m2', { kind: 'steer_request', from: 'gone' })]
  await mentionsChanged()
  assert.equal(shown.length, 2, 'one already shown is not shown again')
  assert.equal(shown[1].options.title, 'A teammate mentioned you')
  assert.equal(badge, 2)
  shown[0].handlers.click()
  shown[1].handlers.click()
  assert.deepEqual(linked, ['/?run=run-1&message=m1&kind=comment', '/?run=run-1&message=m2&kind=steer_request&view=session'])

  mentions = [mentions[1]]
  await mentionsChanged()
  assert.ok(shown[0].closed)
  assert.ok(!shown[1].closed)
  assert.equal(badge, 1)
})

test('a mention made while the app was away shows when it connects, and a reconnect does not alert again', async () => {
  mentions = [mention('m1'), mention('m2', { body: 'Me too' })]
  const connected = async () => {
    socket.onmessage({ data: JSON.stringify({ ok: true }) })
    await mentionsChanged()
  }
  await connected()
  assert.equal(shown.length, 2)

  socket.onclose()
  assert.ok(!shown[0].closed)
  mentions = [mentions[1]]
  await connected()
  assert.equal(shown.length, 2)
  assert.ok(shown[0].closed, 'one seen meanwhile closes')
  assert.ok(!shown[1].closed)

  notify.stop()
  assert.ok(shown[1].closed)
  assert.equal(badge, 0)
})

for (const [name, event] of Object.entries({
  'its session is archived': { type: 'run.archived', run_id: 'run-1', payload: { archived_at: '2026-12-23T00:00:00Z' } },
  'its session is deleted': { type: 'run.deleted', run_id: 'run-1', payload: {} },
  'the member loses access': { type: 'member.access', payload: { member_id: 'me', workspace_id: 'ws', action: 'revoked' } },
})) {
  test(`a mention closes and leaves the badge when ${name}`, async () => {
    mentions = [mention('m1')]
    await mentionsChanged()
    assert.equal(badge, 1)
    mentions = []
    socket.onmessage({ data: JSON.stringify(event) })
    for (let i = 0; i < 12; i++) await new Promise((resolve) => setImmediate(resolve))
    assert.ok(shown[0].closed)
    assert.equal(badge, 0)
  })
}

test('a message sent again after it failed alerts once, and the same words in a new note alert again', async () => {
  mentions = [mention('m1', { kind: 'steer_request' })]
  await mentionsChanged()
  mentions = [mention('m2', { kind: 'steer_request', first_message_id: 'm1' })]
  await mentionsChanged()
  assert.equal(shown.length, 1)
  assert.ok(!shown[0].closed)
  shown[0].handlers.click()
  assert.deepEqual(linked, ['/?run=run-1&message=m2&kind=steer_request&view=session'])

  mentions = [mention('m3')]
  await mentionsChanged()
  assert.ok(shown[0].closed)
  assert.equal(shown.length, 2)
  mentions = [...mentions, mention('m4')]
  await mentionsChanged()
  assert.equal(shown.length, 3)
})

test('a mention older than a full list stays, and does not alert again when it is back in it', async () => {
  const at = (i) => new Date(Date.UTC(2026, 11, 23, 0, 0, i)).toISOString()
  const oldest = mention('m0', { since: at(0) })
  mentions = [oldest]
  await mentionsChanged()
  const newer = Array.from({ length: 100 }, (_, i) => mention(`m${i + 1}`, { since: at(i + 1) }))
  mentions = newer
  await mentionsChanged()
  assert.equal(shown.length, 101)
  assert.ok(!shown[0].closed)
  assert.equal(badge, 101)
  mentions = [oldest, ...newer.slice(1)]
  await mentionsChanged()
  assert.equal(shown.length, 101)
  mentions = newer.slice(1)
  await mentionsChanged()
  assert.ok(shown[0].closed)
  assert.equal(badge, 99)
})

test('a fresh gateway syncs cards and mentions despite stalled reads on the previous gateway', async (t) => {
  const signals = []
  const stale = socket
  const held = Promise.withResolvers()
  const fetch = t.mock.method(globalThis, 'fetch', async (_, init) => {
    signals.push(init.signal)
    return held.promise
  })
  stale.onmessage({ data: JSON.stringify({ ok: true }) })
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(signals.length, 2)
  stale.onmessage({ data: JSON.stringify({ ok: true }) })
  fetch.mock.restore()
  notify.start('127.0.0.1:2', 'http://127.0.0.1:2/?token=t', () => {}, () => {})
  cards = [{ id: 'new', state: 'pending', summary: 'Current card' }]
  mentions = [mention('new')]
  socket.onmessage({ data: JSON.stringify({ ok: true }) })
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(shown.length, 2)
  assert.ok(signals.every((signal) => signal.aborted))
  stale.onclose()
  held.resolve({ ok: true, json: async () => ({ confirmations: [], mentions: [] }) })
  await new Promise((resolve) => setImmediate(resolve))
  assert.ok(shown.every((notification) => !notification.closed))
})
