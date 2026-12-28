// What held a session's VM back, in its details, against a real server and
// gateway. No test can make a VM wait for CPU, so the session and run.held
// are answered in the browser: what is under test is the row, its polling
// and its error.

import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const savedEarlier = "This session's VM was saved to disk for memory for 10 min, until 2 min ago."
const frozen = "This session's VM has been frozen for 12 min: the server was running out of memory. It carries on by itself once memory is free again."

type Held = { lines: string[] } | { error: string }

async function plant(page: Page, workspace: string, member: string) {
  const at = new Date(Date.now() - 5 * 60_000).toISOString()
  const session = {
    id: 'run-held', workspace_id: workspace, member_id: member, account_member_id: member, launched_by: member,
    task: 'Run the test suite', harness: 'claude', mode: 'acp', acp: true, permission: 'root',
    status: 'running', state: 'working', status_seq: 1, branch: 'cloudfield/run-held',
    created_at: at, started_at: at, finished_at: null,
  }
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs: [session] } }))
  await page.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run: session } }))
  await page.route('**/api/v1/run.room.list', (route) => route.fulfill({ json: { messages: [] } }))
  await page.route('**/api/v1/run.room.status', (route) => route.fulfill({ json: { workspace_id: workspace, run_id: session.id, protected: false, watchers: [], queued_steers: 0 } }))
  await page.route('**/api/v1/run.children', (route) => route.fulfill({ json: {
    root_run_id: session.id, children: [], limits: { max_live: 4 },
    usage: { runs: 1, metered_runs: 0, unmetered_runs: 1, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
  } }))
  await page.routeWebSocket(/\/ws\/acp\/run-held/, (ws) => {
    let opened = false
    ws.onMessage(() => {
      if (opened) return
      opened = true
      ws.send(JSON.stringify({
        ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: true, control_generation: 1,
        state: { turn_in_flight: false, queued: 0, pending: [], last_activity: at, prompt_images: false },
      }))
    })
  })
  const held = { answer: { lines: [] } as Held, calls: 0 }
  await page.route('**/api/v1/run.held', (route) => {
    held.calls++
    const { answer } = held
    if ('error' in answer) return route.fulfill({ status: 503, json: { error: { code: -32004, message: answer.error } } })
    return route.fulfill({ json: answer })
  })
  return held
}

test('a session\'s details show what held its VM back, re-read every 10 s, and the real error', async ({ page, cloudfield }, testInfo) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const held = await plant(page, workspaces[0].id, await memberID(alice))
  await page.goto(`${alice.url}&run=run-held&view=session`)

  const facts = page.locator('#details-people')
  if (testInfo.project.name === 'phone') {
    await page.getByRole('button', { name: 'More', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Session details' }).click()
  }
  await expect(facts.getByText('Sandbox', { exact: true })).toBeVisible()
  await facts.getByText('Sandbox', { exact: true }).scrollIntoViewIfNeeded()
  await testInfo.attach('details-quiet', { body: await page.screenshot(), contentType: 'image/png' })
  await expect.poll(() => held.calls).toBeGreaterThan(0)
  await expect(facts.getByText('Held back', { exact: true })).toHaveCount(0)

  held.answer = { lines: [frozen, savedEarlier] }
  await expect(facts.getByText(frozen, { exact: true })).toBeVisible({ timeout: 15_000 })
  await expect(facts.getByText(savedEarlier, { exact: true })).toBeVisible()
  await expect(facts.getByText('Held back', { exact: true })).toBeVisible()
  await facts.getByText('Held back', { exact: true }).scrollIntoViewIfNeeded()
  await testInfo.attach('details-held', { body: await page.screenshot(), contentType: 'image/png' })

  held.answer = { error: 'run.held: the server was not started with a scheduler' }
  await expect(facts.getByText('Could not refresh: run.held: the server was not started with a scheduler', { exact: true })).toBeVisible({ timeout: 15_000 })
  await expect(facts.getByText(frozen, { exact: true })).toBeVisible()
  await testInfo.attach('details-error', { body: await page.screenshot(), contentType: 'image/png' })

  held.answer = { lines: [] }
  await expect(facts.getByText('Held back', { exact: true })).toHaveCount(0, { timeout: 15_000 })

  held.answer = { error: 'run.held: the server was not started with a scheduler' }
  await expect(facts.getByText('run.held: the server was not started with a scheduler', { exact: true })).toBeVisible({ timeout: 15_000 })
  await expect(facts.locator('dt', { hasText: 'Held back' }).locator('svg')).toHaveCount(0)
  await testInfo.attach('details-error-only', { body: await page.screenshot(), contentType: 'image/png' })
})
