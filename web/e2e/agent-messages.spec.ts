// Agent messages in a session's Details: newest first, and mail that arrives
// while the reader is down the list waits behind a cue instead of moving the
// rows under them. Only a real browser scrolls, sticks the cue and reports
// where the list's top is. Its section, like Notes, folds and stays folded on
// a reload, until a jump into it opens it again.
//
// The session and its mail are answered in the browser, as in lanes.spec.ts:
// what is under test is the list, not how a session starts or sends mail.

import type { Page, WebSocketRoute } from '@playwright/test'
import { type Cloudfield, expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const runID = 'run-mail-lead'
const peerID = 'run-mail-worker'

/** A session with `count` messages to and from one peer; the returned call delivers one more, live. */
async function setUp(page: Page, cloudfield: Cloudfield, count: number) {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0].id
  const member = await memberID(alice)
  const start = Date.now() - 60 * 60_000
  const at = (n: number) => new Date(start + n * 60_000).toISOString()
  const run = (id: string, task: string) => ({
    id, workspace_id: workspace, member_id: member, account_member_id: member, task, harness: 'claude', mode: 'tui',
    status: 'running', state: 'working', status_seq: 0, branch: `cloudfield/${id}`, created_at: at(0), started_at: at(0), finished_at: null,
  })
  const mail = (n: number) => ({
    id: `msg-${n}`, workspace_id: workspace, from_run_id: n % 2 ? peerID : runID, to_run_id: n % 2 ? runID : peerID, kind: 'message',
    body: `Mail ${n}: the parser change is ready.\nIt keeps the old error codes.\nTests pass.`, created_at: at(n),
  })
  const runs = [run(runID, 'Lead the parser rewrite'), run(peerID, 'Write the parser tests')]
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs } }))
  // The server lists newest first.
  await page.route('**/api/v1/coord.messages.list', (route) =>
    route.fulfill({ json: { messages: Array.from({ length: count }, (_, i) => mail(count - i)) } }))
  let socket!: WebSocketRoute
  await page.routeWebSocket(/\/ws\/events/, (ws) => {
    ws.connectToServer()
    socket = ws
  })
  await page.goto(`${alice.url}&run=${runID}`)
  // Sequence 0 leaves the page's event cursor alone, so the server's own later events are not taken for a restarted log.
  return () => {
    count++
    socket.send(JSON.stringify({
      id: `evt-mail-${count}`, seq: 0, time: at(count), workspace_id: workspace, run_id: runID, actor_id: '', type: 'coord.message',
      payload: { message_id: `msg-${count}`, workspace_id: workspace, from_run_id: mail(count).from_run_id, to_run_id: mail(count).to_run_id, kind: 'message' },
    }))
  }
}

async function openMessages(page: Page, phone = false) {
  if (phone) {
    await page.getByRole('button', { name: 'More' }).click()
    await page.getByRole('menuitem', { name: 'Session details' }).click()
  } else {
    const toggle = page.getByRole('group', { name: 'Panels' }).getByRole('button', { name: 'Details', exact: true })
    if ((await toggle.getAttribute('aria-pressed')) !== 'true') await toggle.click()
  }
  const section = page.locator('#run-details').getByRole('region', { name: 'Agent messages' })
  await expect(section.getByRole('article').first()).toBeVisible()
  return section
}

const numbers = async (rows: ReturnType<Page['getByRole']>) =>
  (await rows.allTextContents()).map((text) => Number(/Mail (\d+):/.exec(text)![1]))

for (const { where, width, height, phone } of [
  { where: 'the details panel', width: 1440, height: 700, phone: false },
  { where: 'the phone sheet', width: 412, height: 915, phone: true },
]) {
  test(`agent messages read newest first and new mail does not move a list scrolled down in ${where}`, async ({ page, cloudfield }) => {
    await page.setViewportSize({ width, height })
    const deliver = await setUp(page, cloudfield, 12)
    const section = await openMessages(page, phone)
    const rows = section.getByRole('article')
    const cue = section.getByRole('button', { name: /new messages?$/ })

    expect(await numbers(rows)).toEqual([12, 11, 10, 9, 8])
    await section.getByRole('button', { name: 'Show all' }).click()
    expect(await numbers(rows)).toEqual([12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1])

    const reading = section.getByRole('article', { name: 'Message msg-3' })
    await reading.scrollIntoViewIfNeeded()
    await expect(rows.first()).not.toBeInViewport()
    if (phone) {
      // The sheet's title and Close stay in place while Details scrolls under them.
      const sheet = page.getByRole('dialog', { name: 'Session details' })
      await expect(sheet.getByRole('heading', { name: 'Session details' })).toBeInViewport({ ratio: 1 })
      await expect(sheet.getByRole('button', { name: 'Close', exact: true })).toBeInViewport({ ratio: 1 })
      // A line under the title parts it from the rows scrolling under it.
      expect(await sheet.getByRole('heading', { name: 'Session details' }).evaluate((el) => getComputedStyle(el).borderBottomWidth)).toBe('1px')
    }
    const before = (await reading.boundingBox())!.y
    deliver()
    await expect(cue).toHaveText('1 new message')
    await expect(cue).toBeInViewport()
    expect((await reading.boundingBox())!.y).toBe(before)
    expect((await numbers(rows))[0]).toBe(12)

    await cue.click()
    await expect(cue).toHaveCount(0)
    expect((await numbers(rows)).slice(0, 2)).toEqual([13, 12])
    await expect(rows.first()).toBeInViewport({ ratio: 1 })
    await expect(section.getByRole('heading', { name: /Agent messages/ })).toBeInViewport({ ratio: 1 })
    // Only the list's own scroller moved: the page behind it is where it was. The open sheet hides that page from roles.
    // A phone's view tabs scroll sideways inside their strip, so the strip is what stays in view.
    await expect(page.locator(phone ? '[data-slot="fade-strip"]:has([role=tablist][aria-label="Session views"])' : '[role=tablist][aria-label="Main view"]')).toBeInViewport({ ratio: 1 })

    // Scrolling back up, not the cue, shows waiting mail too, in view rather than just above it.
    await reading.scrollIntoViewIfNeeded()
    await expect(rows.first()).not.toBeInViewport()
    deliver()
    await expect(cue).toHaveText('1 new message')
    // Stops where the list's top has just come back into view and the section heading has not.
    await section.getByRole('list').evaluate((list) => {
      let scroller = list.parentElement!
      while (getComputedStyle(scroller).overflowY !== 'auto' || scroller.scrollHeight <= scroller.clientHeight) scroller = scroller.parentElement!
      scroller.scrollTop += list.getBoundingClientRect().top - scroller.getBoundingClientRect().top - 4
    })
    await expect(cue).toHaveCount(0)
    await expect(rows.first()).toContainText('Mail 14:')
    await expect(rows.first()).toBeInViewport({ ratio: 1 })

    // At the top of the list, new mail shows at once.
    deliver()
    await expect(rows.first()).toContainText('Mail 15:')
    await expect(rows.first()).toBeInViewport({ ratio: 1 })
    await expect(cue).toHaveCount(0)
  })
}

test('folded sections of Details stay folded across a reload, and Leave a comment opens Notes for good', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1440, height: 700 })
  await setUp(page, cloudfield, 12)
  const messages = await openMessages(page)
  const notes = page.locator('#run-details').getByRole('region', { name: 'Notes', exact: true })
  const field = notes.getByRole('textbox', { name: 'Add a note' })
  await messages.getByRole('button', { name: 'Agent messages 12', exact: true }).click()
  await notes.getByRole('button', { name: /^Notes/ }).click()
  await expect(messages.getByRole('article')).toHaveCount(0)
  await expect(field).toHaveCount(0)

  await page.reload()
  await expect(messages.getByRole('button', { name: 'Agent messages 12', exact: true, expanded: false })).toBeVisible()
  await expect(messages.getByRole('article')).toHaveCount(0)
  await expect(notes.getByRole('button', { name: /^Notes/, expanded: false })).toBeVisible()

  await page.getByRole('button', { name: 'More', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Leave a comment…' }).click()
  await expect(field).toBeFocused()
  await expect(messages.getByRole('article')).toHaveCount(0)

  await page.reload()
  await expect(field).toBeVisible()
  await expect(messages.getByRole('article')).toHaveCount(0)

  // Opened at the bottom of the panel, the section scrolls up to show what it opened.
  await messages.getByRole('button', { name: 'Agent messages 12', exact: true }).click()
  await expect(messages.getByRole('article').first()).toBeInViewport({ ratio: 1 })
})
