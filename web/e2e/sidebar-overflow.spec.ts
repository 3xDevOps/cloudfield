// A session title longer than the sidebar is cut off with an ellipsis, and
// nothing in its row - including the screen-reader timestamp positioned
// after the title, or a finished row's Resume on hover - widens the session list.
// Only layout in a real browser shows the list's scroll width.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

const task = 'Investigate why the session list scrolls sideways when a title is far longer than the sidebar can show'

const minimumTitle = 40

test('a long session title does not let the session list scroll sideways', async ({ page, cloudfield }) => {
  test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  await alice.api.rpc('run.launch', { workspace_id: workspaces[0].id, harness: 'fake', task, mode: 'headless' })

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(alice.url)
  const sessions = page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('region', { name: 'Sessions' })
  await expect(sessions.getByRole('button', { name: new RegExp(task) })).toBeVisible({ timeout: 30_000 })

  const { scrollWidth, clientWidth } = await sessions.evaluate((el) => ({ scrollWidth: el.scrollWidth, clientWidth: el.clientWidth }))
  expect(scrollWidth).toBeLessThanOrEqual(clientWidth)
})

test('a finished row keeps its title at rest and shows Resume on hover at the narrowest sidebar', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const owner = await memberID(alice)
  const at = (minutesAgo: number) => new Date(Date.now() - minutesAgo * 60_000).toISOString()
  const base = { workspace_id: workspaces[0].id, member_id: owner, account_member_id: owner, harness: 'claude', mode: 'tui', status_seq: 1, created_at: at(90), started_at: at(90) }
  // A subsession still working keeps the ended parent's fold on its row.
  const runs = [
    { ...base, id: 'run-parent', task, title: task, branch: 'cloudfield/run-parent', status: 'completed', state: 'completed', finished_at: at(10), sandbox: { state: 'none' } },
    { ...base, id: 'run-child', task: 'Measure the row heights', title: 'Measure the row heights', branch: 'cloudfield/run-child', status: 'running', state: 'working', finished_at: null, parent_run_id: 'run-parent' },
  ]
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs } }))
  await page.route('**/api/v1/run.get', (route) => {
    const { run_id } = route.request().postDataJSON() as { run_id: string }
    return route.fulfill({ json: { run: runs.find((run) => run.id === run_id) } })
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(alice.url)

  const sessions = page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('region', { name: 'Sessions' })
  const row = sessions.locator('[data-slot="list-row"]').filter({ has: page.locator('[data-run-row="run-parent"]') })
  const resume = row.getByRole('button', { name: 'Resume', exact: true })
  const child = sessions.locator('[data-run-row="run-child"]')
  await expect(child).toBeVisible()

  const separator = page.getByRole('separator', { name: 'Resize sidebar' })
  await separator.focus()
  await page.keyboard.press('Home')
  await expect(separator).toHaveAttribute('aria-valuenow', (await separator.getAttribute('aria-valuemin'))!)
  const titleBox = async () => (await row.locator('[data-run-row] > .truncate').boundingBox())!
  expect((await titleBox()).width).toBeGreaterThanOrEqual(minimumTitle)

  await row.hover()
  await expect(resume).toBeVisible()
  const title = await titleBox()
  const button = (await resume.boundingBox())!
  const sidebar = (await page.locator('#sidebar').boundingBox())!
  expect(title.x + title.width).toBeLessThanOrEqual(button.x)
  expect(button.x + button.width).toBeLessThanOrEqual(sidebar.x + sidebar.width)
  const { scrollWidth, clientWidth } = await sessions.evaluate((el) => ({ scrollWidth: el.scrollWidth, clientWidth: el.clientWidth }))
  expect(scrollWidth).toBeLessThanOrEqual(clientWidth)

  const fold = row.getByRole('button', { name: 'Collapse 1 subsession' })
  await fold.click()
  await expect(row.getByRole('button', { name: 'Expand 1 subsession' })).toHaveAttribute('aria-expanded', 'false')
  await expect(child).toBeHidden()
})
