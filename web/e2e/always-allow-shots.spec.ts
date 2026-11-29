// Untracked: dark-mode screenshots of Always allow for review.
import type { Page, Route, WebSocketRoute } from '@playwright/test'
import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const out = '/tmp/shots'
const widths = [1440, 430, 360]

const permission = {
  id: 'req-1',
  kind: 'permission',
  title: 'make test',
  tool_call_id: 'call-1',
  tool_kind: 'execute',
  status: 'pending',
  options: [
    { id: 'allow', name: 'Yes', kind: 'allow_once' },
    { id: 'reject', name: 'No', kind: 'reject_once' },
  ],
}

async function plant(page: Page, workspace: string, member: string, on = false) {
  const at = new Date(Date.now() - 5 * 60_000).toISOString()
  const session = {
    id: 'run-always', workspace_id: workspace, member_id: member, account_member_id: member, launched_by: member,
    task: 'Run the test suite', harness: 'claude', mode: 'acp', acp: true, permission: 'root',
    status: 'running', state: 'needs-you', status_seq: 1, branch: 'aether/run-always',
    created_at: at, started_at: at, finished_at: null,
    pending_inputs: [{ id: permission.id, session_id: 'run-always', kind: 'permission' }],
  }
  let current: Record<string, unknown> = on ? { ...session, state: 'working', pending_inputs: [], auto_allow: { from: 'session', set_by: member, set_at: new Date(Date.now() - 3 * 60_000).toISOString(), source: 'card', client: 'dashboard' } } : session
  const calls: { method: string; params: Record<string, unknown> }[] = []
  const body = (route: Route) => route.request().postDataJSON() as Record<string, unknown>
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs: [current] } }))
  await page.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run: current } }))
  await page.route('**/api/v1/run.input.answer', (route) => {
    const params = body(route)
    calls.push({ method: 'run.input.answer', params })
    if (params.always === 'session') {
      current = { ...current, auto_allow: { from: 'session', set_by: member, set_at: new Date().toISOString(), source: 'card', client: 'dashboard' } }
    }
    return route.fulfill({ json: {} })
  })
  await page.route('**/api/v1/run.auto_allow.set', (route) => {
    const params = body(route)
    calls.push({ method: 'run.auto_allow.set', params })
    const { auto_allow: _, ...off } = current
    current = off
    return route.fulfill({ json: { run: current } })
  })
  let agent: WebSocketRoute | undefined
  await page.routeWebSocket(/\/ws\/acp\/run-always/, (ws) => {
    agent = ws
    let opened = false
    ws.onMessage(() => {
      if (opened) return
      opened = true
      const time = (n: number) => new Date(Date.parse(at) + n * 1000).toISOString()
      const items = [
        { seq: 1, epoch: 0, time: time(1), turn: 1, kind: 'turn_start' },
        { seq: 2, epoch: 0, time: time(2), turn: 1, kind: 'tool_call', tool_call: { id: 'call-1', title: 'make test', tool_kind: 'execute', tool_name: 'Bash', status: 'pending', raw_input: { command: 'make test' } } },
        ...(on ? [] : [{ seq: 3, epoch: 0, time: time(3), turn: 1, kind: 'request', request: permission }]),
      ]
      const head = {
        ok: true, seq: items.length, replay: items.length, epoch: 0, live: true, has_control: true, control_generation: 1,
        state: { turn_in_flight: true, queued: 0, pending: on ? [] : [permission], last_activity: time(3), prompt_images: false },
      }
      ws.send([head, ...items.map((item) => ({ seq: item.seq, item }))].map((frame) => JSON.stringify(frame)).join('\n'))
    })
  })
  const answer = () => agent?.send(JSON.stringify({
    seq: 4,
    item: { seq: 4, epoch: 0, time: new Date().toISOString(), turn: 1, kind: 'request', request: { ...permission, status: 'answered', answer: 'allow' } },
  }))
  return { calls, answer }
}


async function setup(page: Page, aether: Parameters<Parameters<typeof test>[2]>[0]['aether'], on: boolean) {
  await page.emulateMedia({ colorScheme: 'dark', reducedMotion: 'reduce' })
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('shop'), 'shop')
  aether.installAgent(await memberID(alice), 'claude')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const member = await memberID(alice)
  await page.route('**/api/v1/launch.defaults.get', async (route) => {
    const response = await route.fetch()
    const json = await response.json()
    return route.fulfill({ json: { ...json, permission_prompts: { state: on ? 'allow' : 'ask', ...(on ? { set_at: new Date(Date.now() - 86_400_000).toISOString() } : {}), sessions: 4 } } })
  })
  await plant(page, workspaces[0].id, member, on)
  await page.route('**/api/v1/run.room.list', (route) => route.fulfill({ json: { messages: [] } }))
  await page.route('**/api/v1/run.room.status', (route) => route.fulfill({ json: { workspace_id: workspaces[0].id, run_id: 'run-always', protected: false, watchers: [member], queued_steers: 0, controller: { member_id: member, connected: true, acquired_at: new Date().toISOString() } } }))
  await page.route('**/api/v1/run.children', (route) => route.fulfill({ json: { root_run_id: 'run-always', children: [], limits: { max_live: 4 }, usage: { runs: 0, metered_runs: 0, unmetered_runs: 0, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] } } }))
  return alice
}

for (const width of widths) {
  test(`card at ${width}`, async ({ page, aether }) => {
    await page.setViewportSize({ width, height: 900 })
    const alice = await setup(page, aether, false)
    await page.goto(`${alice.url}&run=run-always&view=session`)
    const card = page.getByRole('group', { name: /wants to run a command make test/ }).first()
    await expect(card.getByText(/^Answers this and every later tool request/)).toBeVisible()
    await page.waitForTimeout(500)
    await page.screenshot({ path: `${out}/card-${width}.png` })
    await card.screenshot({ path: `${out}/card-only-${width}.png` })
  })

  test(`on state at ${width}`, async ({ page, aether }) => {
    await page.setViewportSize({ width, height: 900 })
    const alice = await setup(page, aether, true)
    await page.goto(`${alice.url}&run=run-always&view=session`)
    let details = page.locator('#details-people')
    if (width < 800 && !(await details.isVisible().catch(() => false))) {
      await page.getByRole('button', { name: 'More', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Session details' }).click()
      details = page.getByRole('dialog', { name: 'Session details' }).locator('#details-people')
    }
    await expect(details.getByText(/from this session · turned on by you/)).toBeVisible()
    await page.waitForTimeout(500)
    await page.screenshot({ path: `${out}/on-${width}.png` })
    await details.screenshot({ path: `${out}/on-details-${width}.png` })
  })

  test(`launch at ${width}`, async ({ page, aether }) => {
    await page.setViewportSize({ width, height: 900 })
    const alice = await setup(page, aether, false)
    await page.goto(alice.url)
    const phone = width < 800
    const button = phone
      ? page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'New session' })
      : page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' })
    await button.click()
    const dialog = page.getByRole('dialog', { name: 'New session' })
    await expect(dialog).toBeVisible()
    if (phone) await dialog.getByRole('button', { name: /^More options/ }).click().catch(() => {})
    const group = dialog.getByRole('radiogroup', { name: 'Permission prompts' })
    await group.scrollIntoViewIfNeeded()
    await expect(group).toBeVisible()
    await page.waitForTimeout(500)
    await page.screenshot({ path: `${out}/launch-${width}.png` })
    await group.locator('..').screenshot({ path: `${out}/launch-choice-${width}.png` })
  })

  test(`settings at ${width}`, async ({ page, aether }) => {
    await page.setViewportSize({ width, height: 900 })
    const alice = await setup(page, aether, true)
    await page.goto(`${alice.url}&page=settings&id=saved-launch-defaults`)
    const toggle = page.getByRole('switch', { name: 'Always allow in all my sessions' })
    await expect(toggle).toBeVisible()
    await toggle.scrollIntoViewIfNeeded()
    await page.waitForTimeout(500)
    await page.screenshot({ path: `${out}/settings-${width}.png` })
  })

  test(`needs you at ${width}`, async ({ page, aether }) => {
    await page.setViewportSize({ width, height: 900 })
    const alice = await setup(page, aether, false)
    await page.route('**/api/v1/attention.list', (route) => route.fulfill({ json: { items: [{
      kind: 'permission', run_id: 'run-always', workspace_id: '', title: 'Run the test suite', harness: 'claude', reason: 'Permission requested',
      since: new Date(Date.now() - 60_000).toISOString(),
      request: { id: 'req-1', kind: 'permission', title: 'make test', tool_kind: 'execute', options: [{ id: 'allow', label: 'Yes', kind: 'allow_once' }, { id: 'reject', label: 'No', kind: 'reject_once' }] },
    }] } }))
    await page.goto(`${alice.url}&page=needs-you`)
    const card = page.getByRole('group', { name: 'Run the test suite' }).first()
    await expect(card.getByRole('button', { name: 'Always allow in all my sessions' })).toBeVisible()
    await page.waitForTimeout(500)
    await page.screenshot({ path: `${out}/needs-you-${width}.png` })
    await card.screenshot({ path: `${out}/needs-you-card-${width}.png` })
  })
}
