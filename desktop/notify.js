// Desktop notifications for runs that need the member, fed by the gateway's
// /ws/events stream. Uses the WHATWG WebSocket that newer Electron main
// processes expose; where it is absent we skip notifications rather than
// pull in a dependency - the window itself still shows everything.

'use strict'

const fs = require('node:fs')
const path = require('node:path')
const { app, BrowserWindow, Notification } = require('electron')

// Older dashboards leave the badge to the live tail. Once the dashboard
// reports the actual Waiting count, socket events must not overwrite it.
let dashboardCount = null
const standing = new Map()
// Watch and assistant notices for a run's need, with when, so resolve() closes them
// with the need whichever path announced it first.
const watchShown = new Map()
// Watch finished notices per run, closed once the member sees the outcome or
// puts it off.
const finishedShown = new Map()
// The need key last announced per run. It outlives a reconnect, so a need
// already announced stays quiet when its run's next event arrives.
const announced = new Map()
// The highest status_seq seen per run; an event at or below it is stale.
const seqs = new Map()
// The run.get read in flight per run; a newer event supersedes it.
const reading = new Map()
// When each run's need, or under `<run> done` its finish, last ended, on
// the `ends` count; a watch notice read from before then is stale.
const ended = new Map()
let ends = 0
// The `ends` count when the socket last closed; no read from before then shows.
let cleared = 0

let socket = null
let stopped = false
let attempt = 0
let reconnectTimer = null
let gateway = { origin: '', token: '' }
let openRun = () => {}
let openLink = () => {}
let selfID = null
let selfIdentity = null

// Assistant cards shown, by id, so one decided anywhere closes here, and
// the sync of them in flight.
const cardsShown = new Map()
// Incremented whenever the gateway generation stops or starts, so queued
// work from an old sidecar is ignored and its hung request cannot block a
// new one.
let generation = 0
let cardsSync = Promise.resolve()
// The loopback gateway bounds its own calls at 60 seconds; this covers a
// gateway that stops answering HTTP altogether.
const requestTimeoutMs = 65_000

function request(url, init) {
  return fetch(url, { ...init, signal: AbortSignal.timeout(requestTimeoutMs) })
}
// What a private card that saves or forgets a preference shows in its
// place; internal/assistant uses the same words.
const preferenceCards = { 'assistant.remember': 'Save a preference', 'assistant.forget': 'Forget a saved preference' }

// The member's unseen mentions, by the message each was made in, with its
// notification and its attention.list entry, and the sync of them in flight.
const mentionsShown = new Map()
// attention.list holds the newest mentionsMax alone, AttentionMaxMentions in
// internal/protocol.
const mentionsMax = 100
let mentionsSync = Promise.resolve()

// When each run last raised a needs-you notification, by any path, and
// under `<run> done` a finished one. The same transition can reach us as
// run.status, as assistant.notice kind needs_attention and as a watch
// notice; other notice kinds are different events.
const lastShown = new Map()
const duplicateWindowMs = 5000

const cardTitle = 'Assistant asks for approval'
// Opens the dashboard with the assistant panel, where the card is.
const cardLink = '/?assistant=1'

function recentlyShown(slot) {
  const duplicate = Date.now() - (lastShown.get(slot) || 0) < duplicateWindowMs
  lastShown.set(slot, Date.now())
  return duplicate
}

/**
 * Start streaming events from the gateway.
 * @param {string} addr    host:port of the loopback gateway
 * @param {string} url     the full gateway URL; its ?token= query is the auth
 * @param {(runId: string) => void} onOpen  open a run when its notification is clicked
 * @param {(link: string) => void} onLink  open a watch notice's link when it is clicked
 */
function start(addr, url, onOpen, onLink) {
  stop() // a sidecar respawn hands us a fresh addr and token
  stopped = false
  attempt = 0
  openRun = onOpen
  openLink = onLink
  selfID = null
  selfIdentity = null
  lastShown.clear()
  announced.clear()
  seqs.clear()
  cardsSync = Promise.resolve()
  mentionsSync = Promise.resolve()

  const parsed = new URL(url)
  gateway = { origin: parsed.origin, token: parsed.searchParams.get('token') || '' }
  if (typeof globalThis.WebSocket !== 'function') {
    // Older Electron main processes have no WHATWG WebSocket, and adding an
    // npm dependency just for notifications is not worth it.
    console.log('notify: no WebSocket in this Electron; desktop notifications disabled')
    return
  }

  const scheme = url.startsWith('https:') ? 'wss' : 'ws'
  connect(`${scheme}://${addr}/ws/events?token=${gateway.token}`)
}

function connect(wsURL) {
  if (stopped) return
  const ws = new globalThis.WebSocket(wsURL)
  socket = ws

  ws.onopen = () => {
    // Live tail only: the SPA owns replay, we only care about transitions
    // that happen while the app is open. Note: attempt is NOT reset here -
    // an open-then-immediate-close storm (e.g. a refused token) must keep
    // backing off; the reset waits for the subscribe ack.
    ws.send(JSON.stringify({ replay: false }))
  }

  ws.onmessage = (msg) => {
    let ev
    try {
      ev = JSON.parse(msg.data)
    } catch {
      return
    }
    if (ev.ok === true) {
      // Subscribe ack: the gateway accepted us, so the backoff can reset.
      attempt = 0
      // Cards raised and mentions made while the app was away show now.
      queueCards()
      queueMentions()
      return
    }
    if (ev.type === 'assistant.notice') {
      void showNotice(ev.payload || {})
      return
    }
    if (ev.type === 'watch.changed') {
      void showWatchNotice(ev.payload || {})
      return
    }
    if (ev.type === 'assistant.cards' || ev.type === 'room.mention' || ev.type === 'member.access') {
      const queue = ev.type === 'assistant.cards' ? queueCards : queueMentions
      void (async () => {
        try {
          if ((ev.payload || {}).member_id === (await memberID())) queue()
        } catch (err) {
          console.log(`notify: cannot tell who this member is: ${err.message}`)
        }
      })()
      return
    }
    if (!ev.run_id) return
    if (ev.type === 'run.status') onStatus(ev.run_id, ev.payload || {})
    else if (ev.type === 'run.outcome_seen') onOutcomeSeen(ev.run_id)
    else if (ev.type === 'run.review') onReview(ev.run_id, ev.payload || {})
    else if (ev.type === 'run.archived' || ev.type === 'run.deleted') recheckMentions()
  }

  ws.onclose = () => {
    if (socket === ws) socket = null
    // With replay:false the set only reflects what this socket observed; a
    // gap makes it a lie, and the SPA is the source of truth for standing
    // attention. Drop everything and start clean on the next connection.
    if (standing.size > 0) {
      standing.clear()
      updateBadge()
    }
    closeShown()
    reading.clear()
    scheduleReconnect(wsURL)
  }
  ws.onerror = () => {
    // onclose follows and handles the reconnect.
  }
}

function scheduleReconnect(wsURL) {
  if (stopped || reconnectTimer) return
  // 1s, 2s, 4s, ... capped at 30s.
  const delay = Math.min(1000 * 2 ** attempt, 30000)
  attempt += 1
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null
    connect(wsURL)
  }, delay)
}

async function memberID() {
  if (selfID) return selfID
  const current = gateway
  const res = await request(`${gateway.origin}/api/v1/server.info`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', authorization: `Bearer ${gateway.token}` },
    body: '{}',
  })
  if (!res.ok) throw new Error(`server.info: ${res.status}`)
  const info = await res.json()
  if (current !== gateway) return null
  selfID = info.member.id
  selfIdentity = `${info.tailnet_hostname || ''}\0${selfID}`
  return selfID
}

// assistant.notice goes to every subscriber; only the member it names reacts.
async function showNotice(p) {
  if (!Notification.isSupported() || !p.run_id) return
  try {
    if (p.member_id !== (await memberID())) return
  } catch (err) {
    console.log(`notify: cannot tell who this member is: ${err.message}`)
    return
  }
  const need = p.kind === 'needs_attention'
  if (need && hasIgnoredNeed(p.run_id)) {
    const since = ends
    if (await ignoredNeed(p.run_id) || cleared > since || (ended.get(p.run_id) || 0) > since) return
  }
  if (need && recentlyShown(p.run_id)) return
  const notification = new Notification({ title: p.title || p.run_id, body: p.body || '' })
  notification.on('click', () => openRun(p.run_id))
  notification.show()
  if (need) watchShown.set(p.run_id, [...(watchShown.get(p.run_id) || []), { notification, at: Date.now() }])
}

// watch.changed names a new notice by id; only its owner hears it. A run's
// needs-you notice shares the run's duplicate window, so the same need
// reaching us by run.status as well shows once. A need
// closes when it is answered, a finish when its outcome is seen or put off.
async function showWatchNotice(p) {
  if (!p.notification_id || !Notification.isSupported()) return
  const since = ends
  try {
    if (p.member_id !== (await memberID())) return
  } catch (err) {
    console.log(`notify: cannot tell who this member is: ${err.message}`)
    return
  }
  const got = await readWatch(p.watch_id)
  const notice = got && (got.notifications || []).find((n) => n.id === p.notification_id)
  // The assistant's own watches notify through assistant.notice, which is not
  // sent while the member has the assistant off; one they asked for too
  // (adopted) still notifies then, so it shows here.
  if (!notice || (got.watch.source === 'assistant' && !(got.watch.adopted && (await assistantOff())))) return
  const target = got.watch.target || {}
  const runId = target.kind === 'run' ? target.run_id : ''
  const need = runId && notice.condition === 'needs_you'
  const finished = runId && notice.condition === 'finished'
  if (need && hasIgnoredNeed(runId) && await ignoredNeed(runId)) return
  if (cleared > since || (need && (ended.get(runId) || 0) > since) || (finished && (ended.get(`${runId} done`) || 0) > since)) return
  if ((need && recentlyShown(runId)) || (finished && recentlyShown(`${runId} done`))) return
  const notification = new Notification({ title: clip(notice.title || 'Watch', 120), body: clip(notice.body || '', 240) })
  notification.on('click', () => openLink(notice.link || got.watch.link || ''))
  notification.show()
  if (need) watchShown.set(runId, [...(watchShown.get(runId) || []), { notification, at: Date.now() }])
  if (finished) finishedShown.set(runId, [...(finishedShown.get(runId) || []), notification])
}

function closeFinished(runId) {
  ended.set(`${runId} done`, ++ends)
  for (const notification of finishedShown.get(runId) || []) notification.close()
  finishedShown.delete(runId)
}

// Without the socket nothing tells us when these notices' needs and
// finishes end, so they close now rather than outlive them.
function closeShown() {
  cleared = ++ends
  for (const notification of cardsShown.values()) notification.close()
  cardsShown.clear()
  for (const list of watchShown.values()) for (const { notification } of list) notification.close()
  for (const list of finishedShown.values()) for (const notification of list) notification.close()
  watchShown.clear()
  finishedShown.clear()
}

async function gatewayCall(method, params) {
  const res = await request(`${gateway.origin}/api/v1/${method}`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', authorization: `Bearer ${gateway.token}` },
    body: JSON.stringify(params),
  })
  const body = await res.json().catch(() => null)
  if (!res.ok) throw new Error(body?.error?.message || `${method}: ${res.status}`)
  return body
}

// queueCards syncs the member's cards after any sync already running, so
// an older read never lands over a newer one. Each queued call remembers
// the gateway generation it was queued for.
function queueCards() {
  const gen = generation
  cardsSync = cardsSync.then(() => syncCards(gen), () => syncCards(gen))
}

// syncCards shows each pending card with Review, which opens it, and
// Decline, and closes one no longer pending; macOS shows the buttons,
// elsewhere a click opens the card. A card the server marks private (it
// saves, forgets or sends a saved preference), or one too long to show
// whole, shows no buttons.
async function syncCards(gen = generation) {
  if (stopped || gen !== generation || !Notification.isSupported()) return
  const since = cleared
  let status
  try {
    status = await gatewayCall('assistant.status', {})
    // Pending cards replay on connect, even before the dashboard loads.
    if (status.confirmations?.length) await memberID()
  } catch (err) {
    console.log(`notify: assistant cards: ${err.message}`)
    return
  }
  // A read the connection dropped behind would show cards it closed, and
  // one from a previous sidecar must not land in this one.
  if (stopped || gen !== generation || cleared !== since) return
  const pending = (status.confirmations || []).filter((c) => c.state === 'pending')
  for (const [id, notification] of cardsShown) {
    if (pending.some((c) => c.id === id)) continue
    notification.close()
    cardsShown.delete(id)
  }
  const ignoredCards = loadIgnored().get(selfIdentity)?.cards
  for (const card of pending) {
    if (cardsShown.has(card.id) || ignoredCards?.has(card.id)) continue
    const summary = card.summary || ''
    const whole = !card.private && [...summary].length <= 240
    const link = cardLinkOf(card.id)
    const notification = new Notification({
      title: cardTitle,
      body: cardBody(card),
      ...(whole ? { actions: [{ type: 'button', text: 'Review…' }, { type: 'button', text: 'Decline' }] } : {}),
    })
    notification.on('click', () => openLink(link))
    if (whole) notification.on('action', (_event, index) => (index === 0 ? openLink(link) : void decline(card)))
    cardsShown.set(card.id, notification)
    notification.show()
  }
}

// cardBody is what a card's notification says: a private one only what
// kind of action it is, a long one cut at a word with a pointer to the rest.
function cardBody(card) {
  if (card.private) return `${preferenceCards[card.method] || 'An action that uses a saved preference'}. Open to review.`
  const summary = card.summary || ''
  if ([...summary].length <= 240) return summary
  const rest = '… Open to read the rest.'
  const cut = [...summary].slice(0, 240 - rest.length).join('')
  const space = cut.lastIndexOf(' ')
  return (space > 0 ? cut.slice(0, space).replace(/[ ,;:]+$/, '') : cut) + rest
}

function cardLinkOf(id) {
  return `${cardLink}&card=${encodeURIComponent(id)}`
}

// decline declines card through this app's gateway. Approving is done on
// the card itself, which shows every parameter the call sends.
async function decline(card) {
  let body = `Declined here: ${card.private ? preferenceCards[card.method] || 'An action that uses a saved preference' : card.summary}`
  let failed = false
  try {
    await gatewayCall('assistant.confirm', { confirmation_id: card.id, approve: false })
  } catch (err) {
    body = `Not decided: ${err.message}`
    failed = true
  }
  cardsShown.get(card.id)?.close()
  cardsShown.delete(card.id)
  // An error stays until it is read.
  const notification = new Notification({ title: 'Assistant card', body: clip(body, 240), silent: true, ...(failed ? { timeoutType: 'never' } : {}) })
  notification.on('click', () => openLink(cardLinkOf(card.id)))
  notification.show()
}

function queueMentions() {
  const gen = generation
  mentionsSync = mentionsSync.then(() => syncMentions(gen), () => syncMentions(gen))
}

// recheckMentions reads the mentions again after any read already running, if
// one is shown then: its session may be archived or gone.
function recheckMentions() {
  const check = () => {
    if (mentionsShown.size > 0) queueMentions()
  }
  void mentionsSync.then(check, check)
}

// syncMentions shows each message that mentions the member and that they have
// not seen, worded as internal/push/mentions.go does, and closes one seen
// anywhere. They stay while the socket is down, so a reconnect does not alert
// again: the read after it closes those seen meanwhile.
async function syncMentions(gen = generation) {
  if (stopped || gen !== generation || !Notification.isSupported()) return
  const from = gateway
  let mentions
  let members = []
  try {
    mentions = (await gatewayCall('attention.list', {})).mentions || []
    if (mentions.some((m) => !mentionsShown.has(mentionKey(m)))) members = (await gatewayCall('member.list', {})).members
  } catch (err) {
    console.log(`notify: mentions: ${err.message}`)
    return
  }
  if (stopped || gen !== generation || gateway !== from) return
  // One older than a full list may still wait.
  const past = (m) => mentions.length >= mentionsMax && Date.parse(m.since) <= Date.parse(mentions[0].since)
  for (const [key, { mention, notification }] of mentionsShown) {
    if (past(mention) || mentions.some((m) => mentionKey(m) === key)) continue
    notification.close()
    mentionsShown.delete(key)
  }
  for (const mention of mentions) {
    const shown = mentionsShown.get(mentionKey(mention))
    if (shown) {
      shown.mention = mention
      continue
    }
    const sender = members.find((m) => m.id === mention.from)?.display_name || 'A teammate'
    const notification = new Notification({
      title: clip(`${plain(sender)} mentioned you`, 120),
      body: clip(`${clip(plain(mention.title), 40)}: ${plain(mention.body)}`, 240),
    })
    const entry = { mention, notification }
    notification.on('click', () => openLink(mentionLink(entry.mention)))
    mentionsShown.set(mentionKey(mention), entry)
    notification.show()
  }
  updateBadge()
}

// mentionKey stays when a message sent again takes over the mention of one
// that was not sent.
const mentionKey = (mention) => mention.first_message_id || mention.message_id

function mentionLink({ run_id, message_id, kind }) {
  const query = new URLSearchParams({ run: run_id, message: message_id, kind, ...(kind === 'steer_request' ? { view: 'session' } : {}) })
  return `/?${query}`
}

// assistantOff is whether the member has the assistant off. A failed read
// counts as off, so an adopted watch's notice shows rather than vanishes.
async function assistantOff() {
  try {
    const res = await request(`${gateway.origin}/api/v1/assistant.status`, {
      method: 'POST',
      headers: { 'content-type': 'application/json', authorization: `Bearer ${gateway.token}` },
      body: '{}',
    })
    if (res.ok) return (await res.json()).use_assistant === false
    console.log(`notify: assistant.status: ${res.status}`)
  } catch (err) {
    console.log(`notify: assistant.status: ${err.message}`)
  }
  return true
}

async function readWatch(watchId) {
  try {
    const res = await request(`${gateway.origin}/api/v1/watch.get`, {
      method: 'POST',
      headers: { 'content-type': 'application/json', authorization: `Bearer ${gateway.token}` },
      body: JSON.stringify({ watch_id: watchId }),
    })
    if (res.ok) return await res.json()
    console.log(`notify: watch.get ${watchId}: ${res.status}`)
  } catch (err) {
    console.log(`notify: watch.get ${watchId}: ${err.message}`)
  }
  return null
}

function onStatus(runId, p) {
  if (p.status_seq > 0 && p.status_seq <= (seqs.get(runId) || 0)) return
  if (p.status_seq > 0) seqs.set(runId, p.status_seq)
  const seen = { status: p.to, reason: p.reason || '', state: p.state || '', outcome_unseen: p.outcome_unseen === true }
  // The event does not carry paused, so a need it shows is checked on run.get.
  if (!needsAttention(seen)) {
    resolve(runId)
    return
  }
  const token = {}
  reading.set(runId, token)
  void Promise.all([readRun(runId), memberID().catch(() => null)]).then(async ([run, self]) => {
    if (reading.get(runId) !== token) return
    // /ws/events carries every run in the workspace; like push, only the
    // run's owner hears about it. Without the run or the member there is no
    // owner to check, so nothing is announced.
    if (!run || !self) {
      reading.delete(runId)
      return
    }
    if (run.member_id !== self || !needsAttention(run)) return resolve(runId)
    if (hasIgnoredNeed(runId)) {
      const hidden = await ignoredNeed(runId, run)
      if (reading.get(runId) !== token) return
      if (hidden) return hideNeed(runId)
    }
    reading.delete(runId)
    announce(runId, run)
  })
}

function hasIgnoredNeed(runId) {
  return loadIgnored().get(selfIdentity)?.needs.has(runId)
}

// Match the dashboard's noticeKey. Only status rows carry status_seq;
// requests keep their own occurrence even as the run changes state.
function noticeKey(it) {
  const id = it.question?.id ?? it.request?.id ?? it.message?.id ?? it.card?.id
  return JSON.stringify([it.run_id, it.kind, id, it.question?.version, it.status_changed_at ?? it.since])
}

// A run-level alert stays quiet only when every current decision is hidden.
// run.get alone lacks the request ids and rounds timestamps to seconds.
async function ignoredNeed(runId, run) {
  const identity = selfIdentity
  try {
    run ??= await readRun(runId)
    if (!run || identity !== selfIdentity) return false
    const { items } = await gatewayCall('attention.list', { workspace_id: run.workspace_id })
    const keys = loadIgnored().get(identity)?.needs.get(runId)
    if (!keys) return false
    let matched = false
    for (const it of items) {
      if (it.run_id !== runId) continue
      if (it.status_seq != null && it.status_seq !== run.status_seq) return false
      if (!keys.has(noticeKey(it))) return false
      matched = true
    }
    return matched
  } catch (err) {
    console.log(`notify: check ignored need: ${err.message}`)
    return false
  }
}

function hideNeed(runId) {
  // The next request can have the same run reason and rounded timestamp.
  announced.delete(runId)
  lastShown.delete(runId)
  resolve(runId)
}

function onOutcomeSeen(runId) {
  closeFinished(runId)
  const entry = standing.get(runId)
  if (entry && !needsAttention({ ...entry.run, outcome_unseen: false })) resolve(runId)
}

function onReview(runId, p) {
  if (p.status_seq > 0 && p.status_seq <= (seqs.get(runId) || 0)) return
  if (p.status_seq > 0) seqs.set(runId, p.status_seq)
  if (p.review !== 'ready') closeFinished(runId)
}

async function readRun(runId) {
  try {
    const res = await request(`${gateway.origin}/api/v1/run.get`, {
      method: 'POST',
      headers: { 'content-type': 'application/json', authorization: `Bearer ${gateway.token}` },
      body: JSON.stringify({ run_id: runId }),
    })
    if (res.ok) return (await res.json()).run
    console.log(`notify: run.get ${runId}: ${res.status}`)
  } catch (err) {
    console.log(`notify: run.get ${runId}: ${err.message}`)
  }
  return null
}

function announce(runId, run) {
  const key = needKey(run)
  let entry = standing.get(runId)
  if (entry && entry.key !== key) {
    // A watch notice for the new need can arrive before this event does.
    resolve(runId, Date.now() - duplicateWindowMs)
    entry = undefined
  }
  if (!entry) {
    entry = { key, run, notification: null }
    standing.set(runId, entry)
    updateBadge()
  } else entry.run = run
  if (announced.get(runId) === key) return
  announced.set(runId, key)
  if (recentlyShown(runId) || !Notification.isSupported()) return
  const notification = new Notification({ title: titleOf(run), body: clip(statusBody(run), 240) })
  notification.on('click', () => openRun(runId))
  notification.show()
  entry.notification = notification
}

// resolve ends runId's need and closes its watch notices shown before `before`.
function resolve(runId, before = Infinity) {
  reading.delete(runId)
  if (before === Infinity) ended.set(runId, ++ends)
  const kept = (watchShown.get(runId) || []).filter(({ notification, at }) => {
    if (at < before) notification.close()
    return at >= before
  })
  if (kept.length > 0) watchShown.set(runId, kept)
  else watchShown.delete(runId)
  const entry = standing.get(runId)
  if (!entry) return
  entry.notification?.close()
  standing.delete(runId)
  updateBadge()
}

// needsAttention, outcomeHeld and needKey are domain.Run.NeedsAttention, OutcomeHeld and
// NeedKey in internal/domain/domain.go; titleOf and statusBody are RunTitle and
// statusBody of internal/push/need.go. A desktop notification fires and
// reads like the one a phone gets for the same run.

const isLive = (run) => run.status === 'running' || run.status === 'needs-attention'

function needsAttention(run) {
  if (run.paused || !isLive(run)) return false
  if (run.state === 'needs-you') return run.reason !== 'turn interrupted'
  if (run.state === 'disconnected') return true
  if (agentStopped(run)) return true
  return !outcomeHeld(run) && run.state === 'failed' && run.outcome_unseen === true
}

function agentStopped(run) {
  return run.status === 'needs-attention' && !['waiting-agents', 'waiting-ci', 'waiting-tools', 'answered'].includes(run.state) &&
    run.reason?.startsWith('agent not running: ')
}

// A subsession's outcome is for its parent agent only; a detached one is a session of its own.
const outcomeHeld = (run) => Boolean(run.parent_run_id) && run.detached !== true

function needKey(run) {
  const key = [run.status, run.state || '', run.reason || '', run.status_changed_at || '']
  if (run.review === 'ready' && run.review_changed_at) key.push(run.review_changed_at)
  return key.join('|')
}

function titleOf(run) {
  const title = (run.title || '').trim()
  if (title) return clip(title, 120)
  const line = (run.task || '').split('\n').map((l) => l.trim()).find(Boolean)
  return line ? clip(line, 120) : 'Untitled session'
}

function clip(text, limit) {
  const chars = Array.from(text)
  return chars.length <= limit ? text : chars.slice(0, limit).join('').trimEnd() + '…'
}

// plain is text on one line, without control or format characters.
function plain(text) {
  return text.replace(/\p{Cf}/gu, '').split(/[\s\p{Cc}]+/u).filter(Boolean).join(' ')
}

const disconnects = [
  ['enhanced session failed: ', 'Enhanced could not start: '],
  ['enhanced session ended: ', 'Agent disconnected: '],
]

function statusBody(run) {
  const reason = run.reason || ''
  if (agentStopped(run)) return 'Agent not running: ' + reason.slice('agent not running: '.length)
  if (reason.startsWith('sandbox did not start: ')) return 'Sandbox did not start: ' + reason.slice('sandbox did not start: '.length)
  if (reason.startsWith('VM stopped: ')) return reason
  if (run.state === 'needs-you') {
    if (reason.startsWith('blocked: ')) return 'Blocked: ' + reason.slice('blocked: '.length)
    if (reason.startsWith('needs input: ')) return reason.slice('needs input: '.length)
    if (reason.startsWith('Usage limit reached on ') || reason.startsWith('The model provider refused ')) return reason
    if (reason.startsWith('turn ended: ')) return `Turn ended (${reason.slice('turn ended: '.length)}), send a message to continue`
    if (reason.startsWith('Stalled: ') && reason.endsWith('. Interrupt the turn, or wait for it.')) return reason
    if (reason.startsWith('wait broken: ')) {
      const rest = reason.slice('wait broken: '.length)
      if (rest.endsWith(': interrupt the turn, or wait for it') || rest.endsWith(': merge or queue it')) return 'Stalled: ' + rest
      return 'Wait broken, send a message to continue: ' + rest
    }
    return 'Waiting for your reply'
  }
  if (run.state === 'disconnected') {
    const match = disconnects.find(([prefix]) => reason.startsWith(prefix))
    return match ? match[1] + reason.slice(match[0].length) : 'Agent disconnected'
  }
  if (reason.startsWith('enhanced turn failed: ')) return 'Turn failed: ' + reason.slice('enhanced turn failed: '.length)
  return reason === 'agent reported failure' ? 'Agent reported failure, review the result' : 'Agent failed'
}

function setNeedsYouCount(count) {
  if (!Number.isInteger(count) || count < 0 || count > 0x7fffffff) return
  dashboardCount = count
  updateBadge()
}

function updateBadge() {
  // No-op where the platform has no badge (Windows, some Linux DEs).
  try {
    app.setBadgeCount(dashboardCount ?? standing.size + mentionsShown.size)
  } catch {
    // unsupported; ignore
  }
}

// The store identity is origin, tailnet hostname and member id. Only the
// gateway's ephemeral origin changes between launches (web/src/store/sync.ts).
function ignoredIdentity(identity) {
  if (typeof identity !== 'string' || identity.length > 1024 || !identity.startsWith(gateway.origin + '\0')) return
  const stable = identity.slice(gateway.origin.length + 1)
  if (/^[^\0]*\0[^\0]+$/.test(stable)) return stable
}

// Only noticeKey tuples and merge ids cross the bridge, never card bodies.
function ignoredNotices(keys) {
  if (!Array.isArray(keys) || keys.length > 4096) return
  const cards = new Set()
  const needs = new Map()
  for (const key of keys) {
    if (typeof key !== 'string' || key.length > 1024) return
    if (/^merge:\S+$/.test(key)) continue
    let item
    try {
      item = JSON.parse(key)
    } catch {
      return
    }
    if (!Array.isArray(item) || item.length !== 5) return
    const [run, kind, id, version, since] = item
    if (typeof run !== 'string' || typeof kind !== 'string' || (id !== null && typeof id !== 'string') ||
        (version !== null && !Number.isInteger(version)) || (since !== null && typeof since !== 'string')) return
    if (kind === 'assistant_card') cards.add(id)
    else if (run) {
      if (!needs.has(run)) needs.set(run, new Set())
      needs.get(run).add(key)
    }
  }
  return { keys, cards, needs }
}

let ignored = null
const ignoredFile = () => path.join(app.getPath('userData'), 'ignored-notices.json')

function loadIgnored() {
  if (ignored) return ignored
  ignored = new Map()
  try {
    const saved = JSON.parse(fs.readFileSync(ignoredFile(), 'utf8'))
    for (const [identity, keys] of saved) {
      const notices = ignoredNotices(keys)
      if (typeof identity === 'string' && notices) ignored.set(identity, notices)
    }
  } catch (err) {
    if (err.code !== 'ENOENT') console.log(`notify: read ${ignoredFile()}: ${err.message}`)
  }
  return ignored
}

function readIgnored(identity) {
  const stable = ignoredIdentity(identity)
  if (stable) return loadIgnored().get(stable)?.keys ?? []
}

function hasNewKey(keys, previous) {
  for (const key of keys) if (!previous.has(key)) return true
  return false
}

function saveIgnored(identity, keys) {
  const stable = ignoredIdentity(identity)
  if (!stable) return
  const notices = ignoredNotices(keys)
  if (!notices) return
  const saved = loadIgnored()
  const previous = saved.get(stable)
  saved.delete(stable)
  if (keys.length) saved.set(stable, notices)
  if (saved.size > 20) saved.delete(saved.keys().next().value)
  if (stable === selfIdentity) {
    for (const id of notices.cards) {
      if (!previous?.cards.has(id)) cardsShown.get(id)?.close()
    }
    for (const [id, needs] of notices.needs) {
      const run = standing.get(id)?.run
      const shown = watchShown.get(id)
      if (!run && !shown) continue
      const old = previous?.needs.get(id)
      if (old && !hasNewKey(needs, old)) continue
      void ignoredNeed(id, run).then((hidden) => {
        if (hidden && standing.get(id)?.run === run && watchShown.get(id) === shown && !reading.has(id)) hideNeed(id)
      })
    }
  }
  try {
    fs.writeFileSync(ignoredFile(), JSON.stringify(Array.from(saved, ([id, entry]) => [id, entry.keys])), { mode: 0o600 })
  } catch (err) {
    console.log(`notify: write ${ignoredFile()}: ${err.message}`)
  }
}

// Updates already announced, as `server:<tag>` or `cli:<tag>`. Kept on disk
// because the gateway listens on a new port every launch, so the page's own
// per-origin record starts empty each time; a sidecar respawn must not
// announce the same update again either.
const announcedKeep = 20
let announcedUpdates = null

function announcedFile() {
  return path.join(app.getPath('userData'), 'announced-updates.json')
}

function loadAnnounced() {
  if (announcedUpdates) return announcedUpdates
  announcedUpdates = []
  try {
    const saved = JSON.parse(fs.readFileSync(announcedFile(), 'utf8'))
    if (Array.isArray(saved)) announcedUpdates = saved.filter((key) => typeof key === 'string')
  } catch (err) {
    if (err.code !== 'ENOENT') console.log(`notify: read ${announcedFile()}: ${err.message}`)
  }
  return announcedUpdates
}

function saveAnnounced(key) {
  announcedUpdates = [...loadAnnounced(), key].slice(-announcedKeep)
  try {
    fs.writeFileSync(announcedFile(), JSON.stringify(announcedUpdates))
  } catch (err) {
    console.log(`notify: write ${announcedFile()}: ${err.message}`)
  }
}

/**
 * Announce an available update, once per key, when no app window has
 * focus; a focused window already shows it in the dashboard.
 * @param {{ key: string, title: string, body: string }} update
 * @param {() => void} onClick
 */
function showUpdate({ key, title, body }, onClick) {
  if (loadAnnounced().includes(key) || BrowserWindow.getFocusedWindow() !== null) return
  if (!Notification.isSupported()) return
  saveAnnounced(key)
  const notification = new Notification({ title: clip(title, 120), body: clip(body, 240) })
  notification.on('click', onClick)
  notification.show()
}

function stop() {
  stopped = true
  generation++
  cardsSync = Promise.resolve()
  mentionsSync = Promise.resolve()
  if (reconnectTimer) {
    clearTimeout(reconnectTimer)
    reconnectTimer = null
  }
  if (socket) {
    try {
      socket.close()
    } catch {
      // already dead
    }
    socket = null
  }
  standing.clear()
  closeShown()
  for (const { notification } of mentionsShown.values()) notification.close()
  mentionsShown.clear()
  reading.clear()
  dashboardCount = null
  updateBadge()
}

module.exports = { start, stop, showUpdate, readIgnored, saveIgnored, setNeedsYouCount }
