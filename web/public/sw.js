// Shows push notifications, quietly replaces one whose need ended, and opens
// the page, run, or workspace budget one is about. There is no fetch
// handler: the dashboard is never served or cached from here.

self.addEventListener('install', () => {
  // The dashboard changes with the server binary, and so must this.
  self.skipWaiting()
})

// Pushes are shown in arrival order: a clear still reading the shown
// notification must not land over a newer need for the same run.
let shown = Promise.resolve()

self.addEventListener('push', (event) => {
  let message = {}
  try {
    message = event.data.json()
  } catch {
    // Safari drops a subscription whose push shows nothing, so a message
    // this worker cannot read still shows the fallback below.
  }
  const show = shown.then(() => display(message))
  shown = show.catch(() => {})
  event.waitUntil(show)
})

async function display(message) {
  const cleared = message.tag || message.run || message.url
  if (message.clear && cleared) {
    // The need of a watch, of the run, or of the page a need opens, ended. A push that shows nothing would cost the subscription on
    // Safari, so the notification is replaced quietly instead of closed.
    const [current] = await self.registration.getNotifications({ tag: cleared })
    // An assistant's newer notice about the run stays, shown again as it
    // was, as does the outcome this device decided a card with.
    const notice = current?.data?.notice === true || current?.data?.decided === true
    // An error a decision met stays until it is read.
    const persist = current?.data?.persist === true
    // A card's notification says how it ended under the server's title.
    const ended = !notice && String(cleared).startsWith('card:') ? message.title : undefined
    await self.registration.showNotification(ended || current?.title || message.title || 'Cloudfield', {
      body: notice ? current.body : message.body,
      tag: cleared,
      silent: true,
      ...(persist ? { requireInteraction: true } : {}),
      icon: '/icons/icon-192.png',
      data: notice ? current.data : { run: message.run, url: message.url },
    })
    return
  }
  await self.registration.showNotification(message.title || 'Cloudfield', {
    body: message.body || 'A session needs you.',
    // One notification per watch notice, run, workspace budget or page: a
    // newer one replaces the older and alerts again, but for a summary of
    // pushes that arrived within two minutes of it.
    tag: message.tag || message.run || (message.workspace ? `budget:${message.workspace}` : message.url || 'cloudfield'),
    ...(message.quiet ? { silent: true } : { renotify: true }),
    // A need the server keeps shows when it began, not when this push came.
    ...(message.since ? { timestamp: message.since } : {}),
    icon: '/icons/icon-192.png',
    // An assistant card's push carries only its id. Review opens the card,
    // the one place it is approved, since an action runs on a locked
    // phone; Decline is decided from here with this device's own sign-in.
    // Safari shows no actions, so a tap opens the card.
    ...(message.card ? { actions: [{ action: 'review', title: 'Review…' }, { action: 'decline', title: 'Decline' }] } : {}),
    // A request to start a carried session: only the server's own dashboard
    // takes a push, and it has no signed-in device to allow a start, so the
    // push offers its deny alone, answered from here; a tap opens it.
    ...(message.answer ? { actions: [{ action: 'deny-once', title: message.answer.deny }] } : {}),
    data: { run: message.run, workspace: message.workspace, notice: message.notice, url: message.url, card: message.card, answer: message.answer },
  })
}

// decline declines card through assistant.confirm.
function decline(notification, card) {
  return decide(notification, 'Assistant card', 'assistant.confirm', { confirmation_id: card, approve: false },
    `Declined here: ${notification.body}`, (data) => data?.card === card)
}

// deny answers a carried session's request with deny-once through
// run.input.respond.
function deny(notification, answer) {
  return decide(notification, notification.title, 'run.input.respond', { run_id: answer.run, request_id: answer.request, option_id: 'deny-once' },
    `${answer.deny}: ${notification.body}`, (data) => data?.answer?.request === answer.request)
}

// decide calls method with this device's sign-in, and puts body, or the
// server's own error, in place of the notification under title.
async function decide(notification, title, method, params, body, same) {
  let failed = false
  try {
    const res = await fetch(`/api/v1/${method}`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify(params),
    })
    if (!res.ok) {
      const refusal = await res.json().catch(() => null)
      body = `Not decided: ${refusal?.error?.message || `HTTP ${res.status}`}`
      failed = true
    }
  } catch (err) {
    body = `Not decided: ${err instanceof Error ? err.message : String(err)}`
    failed = true
  }
  // A summary of newer pushes may have taken the notification while the
  // request ran; the outcome then shows apart from it, never over it.
  const [current] = await self.registration.getNotifications({ tag: notification.tag })
  const tag = current && !same(current.data) ? `${notification.tag}:decided` : notification.tag
  await self.registration.showNotification(title, {
    body,
    tag,
    silent: true,
    // An error stays until it is read.
    requireInteraction: failed,
    icon: '/icons/icon-192.png',
    data: { url: notification.data?.url, decided: true, persist: failed },
  })
}

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  const { run, workspace, url, card, answer } = event.notification.data ?? {}
  if (card && event.action === 'decline') {
    event.waitUntil(decline(event.notification, card))
    return
  }
  if (answer && event.action === 'deny-once') {
    event.waitUntil(deny(event.notification, answer))
    return
  }
  event.waitUntil(
    (async () => {
      const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
      const open = windows.find((client) => client.focused) ?? windows[0]
      if (!open) {
        const path = url
          || (run ? `/?run=${encodeURIComponent(run)}`
            : workspace ? `/?page=workspace&id=${encodeURIComponent(workspace)}` : '/')
        await self.clients.openWindow(path)
        return
      }
      // The page routes itself: reloading it would lose its unsent drafts.
      // A url names the place the run's need is answered, such as Needs you at a question.
      if (run && !url) open.postMessage({ type: 'cloudfield:open-run', run })
      else if (workspace && !url) open.postMessage({ type: 'cloudfield:open-workspace', workspace })
      await open.focus()
      if (url && !(await acknowledged(open, { type: 'cloudfield:open-url', url }))) {
        await open.navigate(url).catch(() => self.clients.openWindow(url))
      }
    })(),
  )
})

// A dashboard built before cloudfield:open-url ignores it, so one that does not
// answer within a second is sent to the page instead.
function acknowledged(client, message) {
  const channel = new MessageChannel()
  return new Promise((resolve) => {
    const timer = setTimeout(() => resolve(false), 1000)
    channel.port1.onmessage = () => {
      clearTimeout(timer)
      resolve(true)
    }
    client.postMessage(message, [channel.port2])
  }).finally(() => channel.port1.close())
}
