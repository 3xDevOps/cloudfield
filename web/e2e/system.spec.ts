// Insights › System reads the real server's /proc counters and a real run
// container's Docker stats, so only a live server with a Docker daemon can
// show a measured run in the list.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'the session container System measures needs a reachable Docker daemon')

test('Insights › System measures a running run and opens it from the list', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const task = 'hold the system fixture'
  // The fake agent of an interactive run waits for input, so its container stays up.
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id,
    harness: 'fake',
    mode: 'tui',
    task,
  })
  await expect
    .poll(async () => (await alice.api.rpc<{ run: { status: string } }>('run.get', { run_id: run.id })).run.status, {
      timeout: 180_000,
      intervals: [250, 500, 1_000, 2_000],
    })
    .toBe('running')

  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Insights', exact: true }).click()
  await page.getByRole('tab', { name: 'System', exact: true }).click()

  await expect(page.getByRole('group', { name: 'CPU', exact: true })).toContainText(/\d%/, { timeout: 30_000 })
  await expect(page.getByRole('group', { name: 'Memory', exact: true })).toContainText(/ of /)
  const row = page.getByRole('list', { name: 'Sandboxes by usage' }).getByRole('button', { name: new RegExp(task) })
  await expect(row).toContainText(/cores \/ .*% of host/, { timeout: 30_000 })

  await row.click()
  await expect(page.getByRole('heading', { name: task, exact: true })).toBeVisible()
  expect(errors).toEqual([])
})
