// Lanes under a real pointer, against a real server and gateway. The
// sessions and their mail are answered in the browser: what is under test is
// how the view follows the pointer, not how sessions start, and a lane
// layout needs sessions in known states at known times.

import type { Page, WebSocketRoute } from '@playwright/test'
import { type Cloudfield, expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const minute = 60_000

/**
 * Alice's workspace with three working sessions, Lead, Reviewer and Tester,
 * newest first, and one message from Lead to Tester. `between` sessions go
 * between Reviewer and Tester, to push Tester below the fold.
 */
/** Each page's events socket and Lead's run, so a test can deliver a live event the way the server would. */
const live = new WeakMap<Page, { socket: WebSocketRoute; lead: Record<string, unknown> }>()
let liveSeq = 1_000_000

/** Session `id` changes status live; one the view has not seen starts now, read with `run.get` first. */
async function liveStatus(page: Page, id: string, to: string, task = id) {
  const { socket, lead } = live.get(page)!
  const run = { ...lead, id, task, created_at: new Date().toISOString(), started_at: new Date().toISOString() }
  await page.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run } }))
  socket.send(JSON.stringify({
    id: `evt-live-${liveSeq}`, seq: liveSeq++, time: new Date().toISOString(), workspace_id: lead.workspace_id, run_id: id, actor_id: '',
    type: 'run.status', payload: { to, status_seq: 1 },
  }))
}

async function setUp(page: Page, cloudfield: Cloudfield, between = 0) {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0].id
  const member = await memberID(alice)
  const now = Date.now()
  const iso = (minutesAgo: number) => new Date(now - minutesAgo * minute).toISOString()
  const run = (id: string, task: string, minutesAgo: number) => ({
    id, workspace_id: workspace, member_id: member, account_member_id: member, task, harness: 'claude', mode: 'tui',
    status: 'running', state: 'working', status_seq: 0, branch: `cloudfield/${id}`, created_at: iso(minutesAgo), started_at: iso(minutesAgo), finished_at: null,
  })
  const runs = [
    run('run-lanes-lead', 'Lead the checkout rewrite', 20),
    run('run-lanes-reviewer', 'Review the checkout rewrite', 30),
    ...Array.from({ length: between }, (_, i) => run(`run-lanes-helper-${i}`, `Helper ${i + 1}`, 31 + i)),
    run('run-lanes-tester', 'Test the checkout rewrite', 40 + between),
  ]
  const mail = {
    id: 'evt-lanes-mail', seq: 1, time: iso(10), workspace_id: workspace, run_id: 'run-lanes-lead', actor_id: '', type: 'coord.message',
    payload: { message_id: 'msg-lanes-1', workspace_id: workspace, from_run_id: 'run-lanes-lead', to_run_id: 'run-lanes-tester', kind: 'message' },
  }
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs } }))
  await page.route('**/api/v1/workspace.timeline', (route) => route.fulfill({ json: { events: [mail], next_seq: 2, more: false } }))
  await page.routeWebSocket(/\/ws\/events/, (socket) => {
    socket.connectToServer()
    live.set(page, { socket, lead: runs[0] })
  })
  await page.goto(alice.url)
  // The view choice is kept per workspace; a click before the workspace settles can be undone.
  const tree = page.getByRole('tree', { name: 'Session lanes' })
  await expect(async () => {
    await page.getByRole('tab', { name: 'Lanes' }).click()
    await expect(tree.getByRole('treeitem').first()).toBeVisible({ timeout: 2000 })
  }).toPass()
  return tree
}

test('a lane popover keeps its lane while the pointer travels to it and rests on it', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const tree = await setUp(page, cloudfield)

  const lead = tree.getByRole('treeitem', { name: /^Lead the checkout rewrite/ })
  const links = page.locator('[data-lane-edges] [data-edge="message"]')
  await expect(lead).toBeVisible()
  await expect(links).toHaveCount(0)

  const box = (await lead.boundingBox())!
  const start = { x: box.x + 400, y: box.y + box.height / 2 }
  await page.mouse.move(start.x, start.y)
  await expect(links).toHaveCount(1)
  await page.mouse.click(start.x, start.y)
  const card = page.getByRole('dialog', { name: /^Lead the checkout rewrite/ })
  await expect(card).toBeVisible()

  // The card opens below Lead, over Reviewer, which has no mail: Reviewer
  // taking the focus would take Lead's link away.
  const target = (await card.boundingBox())!
  const reviewerLane = tree.getByRole('treeitem', { name: /^Review the checkout rewrite/ })
  const reviewer = (await reviewerLane.boundingBox())!
  expect(target.y).toBeLessThan(reviewer.y + reviewer.height)
  await page.mouse.move(target.x + 40, reviewer.y + reviewer.height / 2, { steps: 12 })
  await expect(links).toHaveCount(1)
  await page.mouse.move(target.x + 40, target.y + target.height / 2, { steps: 12 })
  await expect(card).toBeVisible()
  await expect(lead).toHaveAttribute('aria-selected', 'true')
  await expect(links).toHaveCount(1)
  const band = page.locator('[data-lane-highlight="hover"]')
  await expect(band).toHaveCount(0)

  // Off the card, the lane under the pointer shows its hover band; the card keeps Lead's link.
  await page.mouse.move(reviewer.x + 100, reviewer.y + reviewer.height / 2, { steps: 4 })
  await expect(band).toHaveCount(1)
  await expect(links).toHaveCount(1)

  // Closed by Escape with the pointer outside the lanes, focus is back on
  // Lead and nothing else holds the hover: the keyboard moves the focus.
  await page.mouse.move(5, 795, { steps: 4 })
  await page.keyboard.press('Escape')
  await expect(card).toBeHidden()
  await expect(lead).toBeFocused()
  await page.keyboard.press('ArrowDown')
  await expect(reviewerLane).toBeFocused()
  await expect(band).toHaveCount(1)
  await expect(links).toHaveCount(0)

  // Closed with the pointer on Reviewer, Reviewer takes the hover at once.
  await page.mouse.click(start.x, start.y)
  await expect(card).toBeVisible()
  await page.mouse.move(reviewer.x + 100, reviewer.y + reviewer.height / 2, { steps: 4 })
  await page.keyboard.press('Escape')
  await expect(card).toBeHidden()
  await expect(band).toHaveCount(1)
  await expect(links).toHaveCount(0)
})

test('one click on another lane moves its card there', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const tree = await setUp(page, cloudfield)
  const lead = tree.getByRole('treeitem', { name: /^Lead the checkout rewrite/ })
  await expect(lead).toBeVisible()
  const box = (await lead.boundingBox())!
  await page.mouse.click(box.x + 120, box.y + box.height / 2)
  await expect(page.getByRole('dialog', { name: /^Lead the checkout rewrite/ })).toBeVisible()
  const reviewer = (await tree.getByRole('treeitem', { name: /^Review the checkout rewrite/ }).boundingBox())!
  await page.mouse.click(reviewer.x + 120, reviewer.y + reviewer.height / 2)
  await expect(page.getByRole('dialog', { name: /^Review the checkout rewrite/ })).toBeVisible()
  await expect(page.getByRole('dialog')).toHaveCount(1)
})

// The hover waits on a timer while the pointer heads for a pinned button,
// so these cases hold the page's clock: nothing hands over between steps.
async function holdClock(page: Page) {
  await page.clock.pauseAt(await page.evaluate(() => Date.now() + 1000))
}

test("a lane's pinned button stays while the pointer crosses other lanes to reach it", async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1280, height: 600 })
  await page.clock.install()
  const tree = await setUp(page, cloudfield, 16)
  const lead = tree.getByRole('treeitem', { name: /^Lead the checkout rewrite/ })
  await expect(lead).toBeVisible()
  const box = (await lead.boundingBox())!
  await page.mouse.move(box.x + 300, box.y + box.height / 2)
  const pinned = page.locator('[data-mail-pinned]')
  await expect(pinned).toHaveText(/Test the checkout rewrite/)

  // A straight path from Lead down to the button, over a dozen lanes with no mail.
  await holdClock(page)
  const button = (await pinned.boundingBox())!
  await page.mouse.move(button.x + button.width / 2, button.y + button.height / 2, { steps: 20 })
  await expect(pinned).toHaveText(/Test the checkout rewrite/)
  await page.mouse.down()
  await page.mouse.up()
  await page.clock.resume()
  await expect(tree.getByRole('treeitem', { name: /^Test the checkout rewrite/ })).toBeFocused()
})

test('a lane the pointer rests on takes the hover even on the way to a pinned button', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1280, height: 600 })
  await page.clock.install()
  const tree = await setUp(page, cloudfield, 16)
  const lead = tree.getByRole('treeitem', { name: /^Lead the checkout rewrite/ })
  await expect(lead).toBeVisible()
  const box = (await lead.boundingBox())!
  await page.mouse.move(box.x + 300, box.y + box.height / 2)
  const pinned = page.locator('[data-mail-pinned]')
  await expect(pinned).toBeVisible()
  const button = (await pinned.boundingBox())!
  const helper = (await tree.getByRole('treeitem', { name: /^Helper 3,/ }).boundingBox())!
  const x = box.x + 300 + ((button.x - box.x - 300) * (helper.y - box.y)) / (button.y - box.y)
  await holdClock(page)
  await page.mouse.move(x, helper.y + helper.height / 2, { steps: 10 })
  const band = page.locator('[data-lane-highlight="hover"]')
  await expect(pinned).toBeVisible()
  expect((await band.boundingBox())?.y).toBe(box.y)
  await page.clock.runFor(200)
  await expect(pinned).toBeHidden()
  expect((await band.boundingBox())?.y).toBe(helper.y)
})

test('a pinned button moves to its lane and closes the open card', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1280, height: 600 })
  const tree = await setUp(page, cloudfield, 16)
  const lead = tree.getByRole('treeitem', { name: /^Lead the checkout rewrite/ })
  await expect(lead).toBeVisible()
  const box = (await lead.boundingBox())!
  await page.mouse.click(box.x + 300, box.y + box.height / 2)
  await expect(page.getByRole('dialog', { name: /^Lead the checkout rewrite/ })).toBeVisible()
  await page.locator('[data-mail-pinned]').click()
  await expect(tree.getByRole('treeitem', { name: /^Test the checkout rewrite/ })).toBeFocused()
  await expect(page.getByRole('dialog')).toHaveCount(0)
})

test('dragging the track pans and closes the open card', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const tree = await setUp(page, cloudfield)
  const lead = tree.getByRole('treeitem', { name: /^Lead the checkout rewrite/ })
  await expect(lead).toBeVisible()
  const box = (await lead.boundingBox())!
  await page.mouse.click(box.x + 600, box.y + box.height / 2)
  await expect(page.getByRole('dialog')).toHaveCount(1)
  await page.mouse.move(box.x + 600, box.y + box.height / 2)
  await page.mouse.down()
  await page.mouse.move(box.x + 800, box.y + box.height / 2, { steps: 8 })
  await page.mouse.up()
  await expect(page.getByRole('button', { name: 'Now', exact: true })).toBeVisible()
  await expect(page.getByRole('dialog')).toHaveCount(0)
})

test('the view, a card and the hover stay on their lanes as a session above them leaves', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1280, height: 600 })
  const tree = await setUp(page, cloudfield, 16)
  const helper = tree.getByRole('treeitem', { name: /^Helper 8,/ })
  await helper.scrollIntoViewIfNeeded()
  const before = (await helper.boundingBox())!
  await page.mouse.click(before.x + 300, before.y + before.height / 2)
  const card = page.getByRole('dialog', { name: /^Helper 8,/ })
  await expect(card).toBeVisible()
  const gap = (await card.boundingBox())!.y - before.y
  const resting = (await tree.getByRole('treeitem', { name: /^Helper 7,/ }).boundingBox())!
  await page.mouse.move(resting.x + 120, resting.y + resting.height / 2)

  // Helper 1, above the view, finishes and folds into Finished below.
  await liveStatus(page, 'run-lanes-helper-0', 'completed')
  await expect(tree.getByRole('treeitem', { name: /^Helper 1,/ })).toHaveCount(0)
  await page.waitForTimeout(300)
  expect((await helper.boundingBox())!.y).toBe(before.y)
  await expect.poll(async () => (await card.boundingBox())!.y - before.y).toBe(gap)
  expect((await page.locator('[data-lane-highlight="hover"]').boundingBox())!.y).toBe(resting.y)
})

test('an open card follows its lane when the lanes above it change', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const tree = await setUp(page, cloudfield)
  const tester = tree.getByRole('treeitem', { name: /^Test the checkout rewrite/ })
  const before = (await tester.boundingBox())!
  await page.mouse.click(before.x + 300, before.y + before.height / 2)
  const card = page.getByRole('dialog', { name: /^Test the checkout rewrite/ })
  await expect(card).toBeVisible()
  const gap = (await card.boundingBox())!.y - before.y
  await liveStatus(page, 'run-lanes-new', 'running', 'A session that just started')
  await expect(tree.getByRole('treeitem', { name: /^A session that just started/ })).toBeAttached()
  await expect.poll(async () => (await tester.boundingBox())!.y).toBe(before.y + before.height)
  await expect.poll(async () => (await card.boundingBox())!.y - before.y - before.height).toBe(gap)
})

test('a resting pointer hovers the lane that moves under it, but keeps a pinned button', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1280, height: 600 })
  const tree = await setUp(page, cloudfield, 16)
  const reviewer = tree.getByRole('treeitem', { name: /^Review the checkout rewrite/ })
  const box = (await reviewer.boundingBox())!
  await page.mouse.move(box.x + 120, box.y + box.height / 2)
  const band = page.locator('[data-lane-highlight="hover"]')
  await expect.poll(async () => (await band.boundingBox())?.y).toBe(box.y)
  await liveStatus(page, 'run-lanes-new', 'running', 'A session that just started')
  await expect.poll(async () => (await reviewer.boundingBox())!.y).toBe(box.y + box.height)
  // Lead moved down under the pointer: it takes the hover.
  await expect.poll(async () => (await band.boundingBox())?.y).toBe(box.y)

  const lead = (await tree.getByRole('treeitem', { name: /^Lead the checkout rewrite/ }).boundingBox())!
  await page.mouse.move(lead.x + 300, lead.y + lead.height / 2)
  const pinned = page.locator('[data-mail-pinned]')
  await expect(pinned).toBeVisible()
  await pinned.hover()
  await liveStatus(page, 'run-lanes-newer', 'running', 'Another session that just started')
  await expect(tree.getByRole('treeitem', { name: /^Another session that just started/ })).toBeAttached()
  await page.waitForTimeout(300)
  await expect(pinned).toBeVisible()
})

test('keyboard focus moves to the lane that draws a session whose own lane leaves', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const tree = await setUp(page, cloudfield)
  const reviewer = tree.getByRole('treeitem', { name: /^Review the checkout rewrite/ })
  await reviewer.focus()
  await expect(reviewer).toBeFocused()
  await liveStatus(page, 'run-lanes-reviewer', 'completed')
  await expect(reviewer).toHaveCount(0)
  await expect(tree.getByRole('treeitem', { name: /^1 finished/ })).toBeFocused()
  await page.keyboard.press('ArrowUp')
  await expect(page.locator('[role=treeitem]:focus')).toHaveCount(1)
})

test.describe('a request opened in a running turn', () => {
  test.use({ timezoneId: 'UTC' })
  const at = (hhmm: string) => `2026-12-03T${hhmm}:00.000Z`

  for (const [created, started] of [['10:00', '10:00'], ['09:50', '09:51']]) {
    test(`dates its Needs you segment from the request, the turn started ${started}`, async ({ page, cloudfield }) => {
      await page.setViewportSize({ width: 1280, height: 800 })
      const alice = await cloudfield.member('alice')
      await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
      const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
      const member = await memberID(alice)
      const run = {
        id: 'run-turn', workspace_id: workspaces[0].id, member_id: member, account_member_id: member, task: 'Long turn', harness: 'claude', mode: 'acp', acp: true,
        status: 'running', state: 'working', status_seq: 1, branch: 'cloudfield/run-turn', created_at: at(created), started_at: at(started), finished_at: null,
        status_changed_at: at('10:00'), pending_inputs: [{ id: 'req-1', session_id: 'run-turn', kind: 'permission' }], needs_you_since: at('11:59'),
      }
      await page.clock.setFixedTime(new Date(at('12:00')))
      await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs: [run] } }))
      await page.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run } }))
      await page.route('**/api/v1/workspace.timeline', (route) => route.fulfill({ json: { events: [], next_seq: 1, more: false } }))
      await page.goto(alice.url)
      const tree = page.getByRole('tree', { name: 'Session lanes' })
      await expect(async () => {
        await page.getByRole('tab', { name: 'Lanes' }).click()
        await expect(tree.getByRole('treeitem').first()).toBeVisible({ timeout: 2000 })
      }).toPass()
      await page.getByRole('radiogroup', { name: 'Time window' }).getByRole('radio', { name: '1h' }).click()

      // The track's right edge is now: 30 seconds before it falls inside the open request, the middle at 11:30.
      const track = (await tree.getByRole('treeitem', { name: /^Long turn/ }).locator('[data-lane-track]').boundingBox())!
      const card = page.getByRole('dialog', { name: /^Long turn/ })
      await page.mouse.click(track.x + track.width * (1 - 0.5 / 60), track.y + track.height / 2)
      await expect(card).toContainText('Needs you 11:59 AM–12:00 PM')
      await page.keyboard.press('Escape')
      await expect(card).toBeHidden()
      await page.mouse.click(track.x + track.width / 2, track.y + track.height / 2)
      await expect(card).toContainText(`Working ${started} AM–11:59 AM`)
    })
  }
})
