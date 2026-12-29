// Always allow on an Enhanced session's permission card, against a real
// server and gateway. The session, its agent stream and the calls that
// change it are answered in the browser: what is under test is the card and
// the session's state, not how an agent asks.

import type { Page, Route, WebSocketRoute } from '@playwright/test'
import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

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

async function plant(page: Page, workspace: string, member: string) {
  const at = new Date(Date.now() - 5 * 60_000).toISOString()
  const session = {
    id: 'run-always', workspace_id: workspace, member_id: member, account_member_id: member, launched_by: member,
    task: 'Run the test suite', harness: 'claude', mode: 'acp', acp: true, permission: 'root',
    status: 'running', state: 'needs-you', status_seq: 1, branch: 'cloudfield/run-always',
    created_at: at, started_at: at, finished_at: null,
    pending_inputs: [{ id: permission.id, session_id: 'run-always', kind: 'permission' }],
  }
  let current: Record<string, unknown> = session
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
        { seq: 3, epoch: 0, time: time(3), turn: 1, kind: 'request', request: permission },
      ]
      const head = {
        ok: true, seq: 3, replay: items.length, epoch: 0, live: true, has_control: true, control_generation: 1,
        state: { turn_in_flight: true, queued: 0, pending: [permission], last_activity: time(3), prompt_images: false },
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

test('Always allow in this session answers the card, shows on the session, and turns off', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const member = await memberID(alice)
  const { calls, answer } = await plant(page, workspaces[0].id, member)
  await page.goto(`${alice.url}&run=run-always&view=session`)

  const card = page.getByRole('group', { name: /wants to run a command make test/ }).first()
  const always = card.getByRole('group', { name: 'Always allow' })
  await expect(always.getByRole('button', { name: 'Always allow in this session' })).toBeVisible()
  await expect(always.getByRole('button', { name: 'Always allow in all my sessions' })).toBeVisible()
  await expect(card.getByText(/^Allows this and every later tool request in your \d+ running Enhanced sessions?, and in Enhanced sessions you launch from now on\./)).toBeVisible()
  await expect(card.getByText(/^Allows this and every later tool request in this session and its subsessions/)).toBeVisible()
  await expect(card.getByRole('button', { name: 'Yes' })).toHaveAttribute('aria-keyshortcuts', '1')
  await expect(always.getByRole('button', { name: 'Always allow in this session' })).not.toHaveAttribute('aria-keyshortcuts')

  await always.getByRole('button', { name: 'Always allow in this session' }).click()
  await expect.poll(() => calls.find((call) => call.method === 'run.input.answer')?.params).toMatchObject({
    run_id: 'run-always', request_id: 'req-1', option_id: 'allow', always: 'session', client: 'dashboard',
  })
  answer()
  await expect(page.getByRole('main').getByText('Always allow on', { exact: true }).first()).toBeVisible()
  const details = page.locator('#details-people')
  await expect(details.getByText(/set on this session \/ turned on by you/)).toBeVisible()

  await details.getByRole('button', { name: 'Turn off in this session' }).click()
  await expect.poll(() => calls.find((call) => call.method === 'run.auto_allow.set')?.params).toEqual({ run_id: 'run-always', state: 'off', was: 'on', client: 'dashboard' })
  await expect(details.getByText('Asks you')).toBeVisible()
  await expect(page.getByRole('main').getByText('Always allow on', { exact: true })).toHaveCount(0)
})
