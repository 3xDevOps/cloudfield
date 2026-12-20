// Sessions whose branch Cloudfield did not publish, against a real server and
// gateway. A publish refused at the workspace's bound needs a session's
// commits over it, and a checkout the server keeps needs work in it that a
// commit cannot carry, so each session's record, with the server's
// publish_refusals, is answered here; what is under test is what the page
// shows under the session's header and what its buttons send.

import type { Page } from '@playwright/test'
import { type Aether, expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const command = 'sudo git -C /var/lib/aether/repos/ws-example.git config receive.maxInputSize 612368384'

const branch = 'cloudfield/run-export-retry-1'

/** The session `run-export-retry-1` with `refusals`, opened in its Session view; returns what the page sent beyond reads. */
async function plant(page: Page, aether: Aether, refusals: Record<string, unknown>[], change: Record<string, unknown> = {}): Promise<string[]> {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const owner = await memberID(alice)
  const at = new Date(Date.now() - 20 * 60_000).toISOString()
  const run = {
    id: 'run-export-retry-1', workspace_id: workspaces[0].id, member_id: owner, account_member_id: owner,
    task: 'Add retry to the nightly export job', title: 'Add retry to the nightly export job', harness: 'claude', mode: 'tui',
    status: 'abandoned', reason: 'closed by member', status_seq: 5, branch, last_commit: '5f3e2a1c9b',
    created_at: at, started_at: at, finished_at: at, status_changed_at: at, sandbox: { state: 'none' },
    publish_refusals: refusals, ...change,
  }
  const sent: string[] = []
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs: [run] } }))
  await page.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run } }))
  await page.route('**/api/v1/run.room.list', (route) => route.fulfill({ json: { messages: [] } }))
  await page.route('**/api/v1/run.room.status', (route) => route.fulfill({ json: { workspace_id: run.workspace_id, run_id: run.id, protected: false, watchers: [], queued_steers: 0 } }))
  await page.route('**/api/v1/run.children', (route) => route.fulfill({ json: {
    root_run_id: run.id, children: [], limits: { max_live: 4 },
    usage: { runs: 1, metered_runs: 0, unmetered_runs: 1, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
  } }))
  await page.route('**/api/v1/run.resume', (route) => {
    sent.push(`run.resume ${route.request().postData()}`)
    return route.fulfill({ json: { run } })
  })
  await page.route('**/api/v1/run.discard', (route) => {
    sent.push(`run.discard ${route.request().postData()}`)
    run.publish_refusals = []
    return route.fulfill({ json: {} })
  })
  await page.goto(`${alice.url}&run=${run.id}&view=session`)
  return sent
}

const shown = (page: Page, title = 'Branch not published') => page.getByRole('status').filter({ hasText: title })

test('an ended session shows the branch Cloudfield did not publish under its header', async ({ page, aether }) => {
  await plant(page, aether, [{
    branch, outcome: 'refused', head: '5f3e2a1c9b', size: 612368384, whole: true, bound: 536870912,
    command, note: `Cloudfield did not publish branch ${branch}`,
  }])

  await expect(shown(page)).toBeVisible()
  const summary = shown(page).getByRole('button', { name: /Branch not published.*over 512 MiB limit/ })
  await expect(summary).toHaveAttribute('aria-expanded', 'false')
  await expect(shown(page).locator('pre')).toBeHidden()
  await summary.click()
  await expect(shown(page)).toContainText('its new commits are 584 MiB (612368384 bytes), over this workspace\'s 512 MiB bound.')
  await expect(shown(page).locator('pre')).toHaveText(command)
  await expect(shown(page).getByRole('button', { name: 'Copy command' })).toBeVisible()
  await expect(shown(page).getByRole('button', { name: 'Discard…' })).toHaveCount(0)
  await expect(page.getByText('could not be read')).toHaveCount(0)
})

const stash = `gitengine: keep the checkout of session run-export-retry-1, which holds work its branch lacks: it holds work a commit cannot carry: a stash ("stash@{0}: On ${branch}: retry policy draft")`

test('a checkout disclosure in the other tile opens on the first click and keeps one pair of actions', async ({ page, aether }) => {
  await page.setViewportSize({ width: 1920, height: 1100 })
  await plant(page, aether, [{ branch, outcome: 'checkout-kept', kept: true, error: stash }], { status: 'merged' })
  const main = page.getByRole('main')
  await expect(shown(page, 'Checkout kept')).toBeVisible()
  const area = (await main.getByRole('region', { name: /tile 1 of 1$/ }).boundingBox())!
  const changes = (await main.getByRole('button', { name: 'Changes', exact: true }).boundingBox())!
  await page.mouse.move(changes.x + changes.width / 2, changes.y + changes.height / 2)
  await page.mouse.down()
  await page.mouse.move(area.x + area.width * 0.95, area.y + area.height / 2, { steps: 12 })
  await page.mouse.up()
  const first = main.getByRole('region', { name: /tile 1 of 2$/ })
  const second = main.getByRole('region', { name: /tile 2 of 2$/ })
  await expect(second.getByRole('button', { name: 'Discard…' })).toBeVisible()
  await first.getByText('Checkout kept', { exact: true }).click()
  await expect(first.getByRole('button', { name: 'Copy error' })).toBeVisible()
  await expect(first.getByRole('button', { name: 'Discard…' })).toBeVisible()
  await expect(main.getByRole('button', { name: 'Discard…' })).toHaveCount(1)
  await expect(main.getByRole('button', { name: 'Resume', exact: true })).toHaveCount(1)
})

for (const open of [false, true]) {
  test(`a checkout the server keeps for ${open ? 'an open session with no sandbox' : 'an ended session'} offers Resume and Discard, and Discard lists the kept work before it deletes it`, async ({ page, aether }) => {
    const sent = await plant(page, aether, [{
      branch, outcome: 'checkout-kept', head: '5f3e2a1c9b', error: stash, kept: true, retry: false,
      retry_reason: 'Cloudfield keeps the session\'s checkout for what it holds, and publishing again does not change that. Resume the session to work in the checkout, or discard it.',
    }], open ? { status: 'needs-attention', reason: 'agent exited', finished_at: null } : { status: 'merged' })

    const box = shown(page, 'Checkout kept')
    const session = page.getByRole('main')
    await expect(session.getByRole('button', { name: 'Resume', exact: true })).toHaveCount(1)
    await expect(session.getByRole('button', { name: 'Discard…', exact: true })).toHaveCount(1)
    if (!open) {
      await expect(page.locator('[data-slot="pane-header"]').getByRole('status').filter({ hasText: /^Merged$/ })).toBeAttached()
      const toggle = page.getByRole('button', { name: /^(Show|Hide) details$/ })
      if (await toggle.getAttribute('aria-expanded') === 'false') await toggle.click()
      await expect(page.getByRole('region', { name: 'Branch and pull requests' })).toBeVisible()
      await expect(page.getByRole('region', { name: 'Needs you' })).toHaveCount(0)
    }
    const details = box.getByRole('button', { name: /Checkout kept.*local stash/ })
    await expect(details).toHaveAttribute('aria-expanded', 'false')
    await expect(box.locator('pre')).toBeHidden()
    await details.click()
    await expect(box).toContainText(`Backup: ${branch}`)
    await expect(box.locator('pre')).toHaveText(stash)
    await expect(box.getByRole('button', { name: 'Copy error' })).toBeVisible()
    await details.click()
    await expect(box.getByRole('button', { name: 'Publish again' })).toHaveCount(0)
    await session.getByRole('button', { name: 'Resume', exact: true }).click()
    await expect.poll(() => sent).toEqual(['run.resume {"run_id":"run-export-retry-1"}'])

    await box.getByRole('button', { name: 'Discard…' }).click()
    const dialog = page.getByRole('alertdialog', { name: 'Discard this session’s kept checkout?' })
    const listed = dialog.getByRole('list', { name: 'What discarding deletes' })
    await expect(listed).toContainText(`In the checkout of ${branch}:it holds work a commit cannot carry`)
    await expect(listed).toContainText('a stash ("stash@{0}:')
    await dialog.getByRole('button', { name: 'Discard', exact: true }).click()
    await expect(dialog).toHaveCount(0)
    await expect(box).toHaveCount(0)
    expect(sent).toEqual(['run.resume {"run_id":"run-export-retry-1"}', 'run.discard {"run_id":"run-export-retry-1"}'])
  })
}
