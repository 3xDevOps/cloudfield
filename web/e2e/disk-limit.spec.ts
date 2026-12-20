// A session's sandbox disk against a real server and gateway; e2e/ended-session.ts
// plants the session. Filling a sandbox past its limit takes minutes of
// writes and the server's slower Docker measure, so the measure and the
// removal the server reports are answered here; what is under test is what
// a person sees and does: the size against the limit in Details and in
// Insights › Storage, and a session removed at its limit that waits in Needs
// you until Resume.

import type { Page } from '@playwright/test'
import { plantEnded } from './ended-session'
import { expect, test } from './fixtures'
import { GatewayClient } from './harness/client'

const GiB = 1024 ** 3
const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString()
const reached = '33.1 GB of 32.0 GB'
const overflowX = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)

test.use({ colorScheme: 'dark' })

test('a session removed at its disk limit says so, waits in Needs you, and starts again only on Resume, at desktop and phone width', async ({ page, aether }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const { url, planted } = await plantEnded(page, aether, true, {
    status: 'needs-attention', state: 'needs-you', reason: `disk limit: ${reached}`, finished_at: null, finish_unopened: false,
    status_changed_at: ago(10), sandbox: { state: 'none', released_for: 'disk', error: reached, released_at: ago(10) },
  })
  const gateway = new URL(url)
  const { workspaces } = await new GatewayClient(gateway.host, gateway.searchParams.get('token')!).rpc<{ workspaces: { id: string }[] }>('workspace.list')
  // The server's Needs you item for a session parked at its disk limit.
  await page.route('**/api/v1/attention.list', (route) => route.fulfill({ json: { items: [{
    kind: 'needs-input', run_id: 'run-ended-1', workspace_id: workspaces[0].id, title: 'Add retry to the nightly export job', harness: 'claude',
    since: ago(10), reason: `Sandbox removed at its disk limit: ${reached}`,
  }] } }))
  await page.goto(`${url}&page=needs-you`)
  const card = page.getByRole('list', { name: 'Needs you' }).getByRole('listitem').filter({ hasText: 'Add retry to the nightly export job' })
  await expect(card).toContainText(`Sandbox removed at its disk limit: ${reached}`)
  await expect(card.getByRole('button', { name: 'Resume', exact: true })).toBeVisible()
  await expect(card.getByRole('button', { name: 'Open', exact: true })).toBeVisible()
  await card.getByRole('button', { name: 'Add retry to the nightly export job' }).click()

  const row = page.locator('[data-slot="callout"]').filter({ hasText: 'Sandbox removed at its disk limit', visible: true })
  await expect(row).toContainText(reached)
  await expect(page.getByRole('button', { name: 'Session tree: Sandbox removed at its disk limit' })).toBeVisible()
  const facts = page.getByRole('complementary', { name: 'Session details' }).getByRole('region', { name: 'Details' })
  await expect(facts).toContainText('SandboxRemoved at its disk limit')
  await expect(page.getByRole('main')).not.toContainText('Sandbox did not start')
  await expect(row.getByRole('button', { name: 'Retry', exact: true })).toHaveCount(0)
  await row.getByRole('button', { name: /^Sandbox removed at its disk limit/ }).click()
  await expect(row).toContainText('Cloudfield saved the work to cloudfield/run-ended-1 and removed the sandbox')
  await expect(row).toContainText('a message waits until a person resumes it')
  await page.screenshot({ path: testInfo.outputPath('disk-limit-removed-desktop.png'), animations: 'disabled' })

  for (const [name, width] of [['430', 430], ['360', 360]] as const) {
    await page.setViewportSize({ width, height: 844 })
    await expect(page.locator('[data-slot="pane-header"]').getByRole('status')).toHaveText('Sandbox removed at its disk limit')
    await expect(row.getByRole('button', { name: 'Resume', exact: true })).toBeInViewport()
    expect(await overflowX(page)).toBe(0)
    await page.screenshot({ path: testInfo.outputPath(`disk-limit-removed-${name}.png`), animations: 'disabled' })
  }
  expect(planted.resumes).toBe(0)
  await row.getByRole('button', { name: 'Resume', exact: true }).click()
  await expect.poll(() => planted.resumes).toBe(1)
})

test('Details shows a sandbox\'s size against its limit, and Insights › Storage lists sessions by size at desktop and phone width', async ({ page, aether }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const { url } = await plantEnded(page, aether, true, {
    status: 'running', state: 'finished', reason: undefined, finished_at: null, finish_unopened: false, asleep_since: ago(30),
    sandbox: {
      state: 'asleep',
      disk: { bytes: 28 * GiB, limit_bytes: 32 * GiB, parts: { root: 2 * GiB, data: 15 * GiB, cache: 9 * GiB, checkouts: 2 * GiB }, measured_at: ago(31) },
    },
  })
  const sessions = [{ run_id: 'run-ended-1', bytes: 28 * GiB, limit_bytes: 32 * GiB }, { run_id: 'run-kept-1', bytes: 3 * GiB, kept: true }]
  await page.route('**/api/v1/disk', async (route) => {
    const response = await route.fetch()
    if (!response.ok()) return route.fulfill({ response })
    return route.fulfill({ response, json: { ...(await response.json()), sessions } })
  })

  await page.goto(`${url}&run=run-ended-1`)
  const facts = page.getByRole('complementary', { name: 'Session details' }).getByRole('region', { name: 'Details' })
  await expect(facts).toContainText('Sandbox size28.0 GB of its 32.0 GB limit')
  await expect(facts).toContainText('data disk with /tmp 15.0 GBbuild cache 9.0 GBroot disk 2.0 GBcheckouts 2.0 GBmeasured')
  await page.screenshot({ path: testInfo.outputPath('disk-size-details-desktop.png'), animations: 'disabled' })

  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Insights', exact: true }).click()
  await page.getByRole('tab', { name: 'System', exact: true }).click()
  const list = page.getByRole('list', { name: 'Sessions by size' })
  await expect(list.getByRole('listitem')).toHaveText([/^Add retry to the nightly export job\s*28\.0 GB of 32\.0 GB$/, /^run-kept-1\s*3\.0 GB checkout · sandbox removed$/], { timeout: 30_000 })
  await list.scrollIntoViewIfNeeded()
  await page.screenshot({ path: testInfo.outputPath('disk-sessions-by-size-desktop.png'), animations: 'disabled' })
  await page.setViewportSize({ width: 360, height: 844 })
  await list.scrollIntoViewIfNeeded()
  await expect(list.getByText('3.0 GB checkout · sandbox removed')).toBeInViewport()
  expect(await overflowX(page)).toBe(0)
  await page.screenshot({ path: testInfo.outputPath('disk-sessions-by-size-360.png'), animations: 'disabled' })

  await list.getByText('Add retry to the nightly export job').click()
  await expect(page.locator('[data-slot="pane-header"]').getByRole('heading', { name: 'Add retry to the nightly export job' })).toBeVisible()
})
