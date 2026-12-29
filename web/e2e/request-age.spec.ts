// A request asked late in a long turn is aged from when it was asked: the
// acpmock agent of one session asks permission, a second session asks, and
// the first, once answered, asks again in the same turn. Its row and card
// then show the second request's time and sort after the other session.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

interface Asking {
  pending_inputs?: { id: string }[]
  needs_you_since?: string
}

test('a request asked late in a turn shows its own age and sorts by it', async ({ page, cloudfield }) => {
  test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  await cloudfield.installACPMock(alice, await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const launch = async (task: string, prompt: string) => {
    const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'mock', mode: 'acp', task })
    await alice.api.rpc('run.inject', { run_id: run.id, message: prompt, idempotency_key: `${task} prompt` })
    return run.id
  }
  const get = async (id: string) => (await alice.api.rpc<{ run: Asking }>('run.get', { run_id: id })).run
  const asking = async (id: string) => {
    await expect.poll(async () => (await get(id)).pending_inputs?.length ?? 0, { timeout: 180_000 }).toBe(1)
    return get(id)
  }

  const late = await launch('Late request', 'ask permission twice')
  const first = await asking(late)
  const early = await launch('Early request', 'ask permission')
  const earlySince = (await asking(early)).needs_you_since!

  await page.goto(alice.url)
  const needsYou = page.locator('#sidebar-group-needs-you [data-run-row]')
  const order = () => needsYou.evaluateAll((rows) => rows.map((row) => row.getAttribute('aria-label') ?? ''))
  await expect.poll(async () => (await order()).length).toBe(2)

  await alice.api.rpc('run.input.respond', { run_id: late, request_id: first.pending_inputs![0].id, option_id: 'allow' })
  await expect.poll(async () => (await get(late)).pending_inputs?.[0]?.id ?? first.pending_inputs![0].id).not.toBe(first.pending_inputs![0].id)
  const lateSince = (await get(late)).needs_you_since!
  expect(Date.parse(lateSince)).toBeGreaterThan(Date.parse(earlySince))

  await expect.poll(async () => (await order()).map((label) => (label.includes('Late request') ? 'late' : 'early'))).toEqual(['early', 'late'])
  await expect(needsYou.filter({ hasText: 'Late request' }).locator('time')).toHaveAttribute('datetime', lateSince)
  await expect(page.locator(`main [data-run-id="${late}"] time`).first()).toHaveAttribute('datetime', lateSince)

  // A fresh read of the page ages it the same way.
  await page.reload()
  await expect.poll(async () => (await order()).map((label) => (label.includes('Late request') ? 'late' : 'early'))).toEqual(['early', 'late'])
  await expect(needsYou.filter({ hasText: 'Late request' }).locator('time')).toHaveAttribute('datetime', lateSince)
})

// Planted runs, so it runs without Docker: the parent asked permission at
// 11:59 and its subsession a question at 11:45. Each card is dated by the
// request whose words it shows; the family's oldest wait only orders it.
test('a card shows its own request age, not its subsession\'s', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const member = await memberID(alice)
  const at = (hhmm: string) => `2026-12-03T${hhmm}:00.000Z`
  const planted = (id: string, task: string, since: string, kind: string, extra: object = {}) => ({
    id, workspace_id: workspaces[0].id, member_id: member, account_member_id: member, task, harness: 'claude', mode: 'acp', acp: true,
    status: 'running', state: 'needs-you', status_seq: 1, branch: `cloudfield/${id}`, created_at: at('11:00'), started_at: at('11:00'), finished_at: null,
    status_changed_at: at(since), needs_you_since: at(since), pending_inputs: [{ id: `req-${id}`, session_id: id, kind }], ...extra,
  })
  const runs = [
    planted('run-parent', 'Parent task', '11:59', 'permission'),
    planted('run-child', 'Child task', '11:45', 'question', { parent_run_id: 'run-parent' }),
  ]
  await page.clock.install({ time: new Date(at('12:00')) })
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs } }))
  await page.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run: runs[0] } }))
  await page.route('**/api/v1/workspace.timeline', (route) => route.fulfill({ json: { events: [], next_seq: 1, more: false } }))
  await page.goto(alice.url)
  await page.clock.resume()

  const row = page.locator('#sidebar-group-needs-you [data-run-row]').first()
  await expect(row.locator('time')).toHaveAttribute('datetime', at('11:59'), { timeout: 30_000 })
  const card = page.locator('main [data-run-id="run-parent"]')
  await expect(card).toContainText('Permission requested')
  await expect(card.locator('time')).toHaveAttribute('datetime', at('11:59'))

  await page.getByRole('tab', { name: 'Map' }).click()
  await expect(page.locator('main [data-run-id="run-parent"] time')).toHaveAttribute('datetime', at('11:59'))
  await expect(page.locator('main [data-run-id="run-child"] time')).toHaveAttribute('datetime', at('11:45'))
})

// A working parent with two subsessions that need you: its card shows the
// first-listed child's request and is dated by that request, not by the
// sibling's older one.
test('a working parent card is dated by the subsession request it shows', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const member = await memberID(alice)
  const at = (hhmm: string) => `2026-12-03T${hhmm}:00.000Z`
  const planted = (id: string, task: string, state: string, since: string, kind: string | undefined, extra: object = {}) => ({
    id, workspace_id: workspaces[0].id, member_id: member, account_member_id: member, task, harness: 'claude', mode: 'acp', acp: true,
    status: 'running', state, status_seq: 1, branch: `cloudfield/${id}`, created_at: at('11:00'), started_at: at('11:00'), finished_at: null,
    status_changed_at: at(since), needs_you_since: kind ? at(since) : undefined, pending_inputs: kind ? [{ id: `req-${id}`, session_id: id, kind }] : [], ...extra,
  })
  const runs = [
    planted('run-parent', 'Parent task', 'working', '11:30', undefined),
    planted('run-first', 'First child', 'needs-you', '11:59', 'permission', { parent_run_id: 'run-parent' }),
    planted('run-sibling', 'Sibling child', 'needs-you', '11:45', 'question', { parent_run_id: 'run-parent' }),
  ]
  await page.clock.install({ time: new Date(at('12:00')) })
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs } }))
  await page.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run: runs[0] } }))
  await page.route('**/api/v1/workspace.timeline', (route) => route.fulfill({ json: { events: [], next_seq: 1, more: false } }))
  await page.goto(alice.url)
  await page.clock.resume()

  const card = page.locator('main [data-run-id="run-parent"]')
  await expect(card).toContainText('First child', { timeout: 30_000 })
  await expect(card.locator('time')).toHaveAttribute('datetime', at('11:59'))
})
