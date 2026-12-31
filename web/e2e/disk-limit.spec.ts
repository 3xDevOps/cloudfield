// A session's sandbox disk against a real server and gateway; e2e/ended-session.ts
// plants the session. Filling a sandbox to its limit takes minutes of writes
// and a VM, so the measure the server reports is answered here; what is under
// test is what a person sees: the size against the limit in Details and in
// Insights › Storage, and a sandbox at its limit that stays, with Details
// saying its writes fail until files are deleted.

import type { Page } from '@playwright/test'
import { plantEnded } from './ended-session'
import { expect, test } from './fixtures'

const GiB = 1024 ** 3
const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString()
const overflowX = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)

test.use({ colorScheme: 'dark' })

test('a sandbox at its disk limit stays, and Details says its writes fail until files are deleted, at desktop and phone width', async ({ page, cloudfield }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const { url, planted } = await plantEnded(page, cloudfield, true, {
    status: 'running', state: 'finished', reason: undefined, finished_at: null, finish_unopened: false, asleep_since: ago(5), asleep_saved: true,
    sandbox: {
      state: 'asleep',
      disk: {
        bytes: 32 * GiB, limit_bytes: 32 * GiB, bound_bytes: 32 * GiB, measured_at: ago(6),
        parts: { root: 2 * GiB, data: 19 * GiB, cache: 9 * GiB, checkouts: 2 * GiB, memory: 3 * GiB },
      },
    },
  })
  const full = 'Writes fail with "No space left on device" until files are deleted. The session keeps running.'

  await page.goto(`${url}&run=run-ended-1`)
  const facts = page.getByRole('complementary', { name: 'Session details' }).getByRole('region', { name: 'Details' })
  await expect(facts).toContainText('SandboxSaved to disk while asleep')
  await expect(facts).toContainText(`Sandbox size32.0 GB of its 32.0 GB limit${full}data disk with /tmp`)
  await expect(facts).toContainText('checkouts 2.0 GBsaved memory 3.0 GB not countedmeasured')
  await expect(page.getByRole('main')).not.toContainText('removed at its disk limit')
  await page.screenshot({ path: testInfo.outputPath('disk-limit-full-desktop.png'), animations: 'disabled' })

  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto(`${url}&run=run-ended-1`)
  await page.getByRole('button', { name: 'More' }).click()
  await page.getByRole('menuitem', { name: 'Session details' }).click()
  const sheet = page.getByRole('dialog', { name: 'Session details' }).getByRole('region', { name: 'Details' })
  const line = sheet.getByText(full)
  await line.scrollIntoViewIfNeeded()
  await expect(line).toBeInViewport()
  expect(await overflowX(page)).toBe(0)
  await page.screenshot({ path: testInfo.outputPath('disk-limit-full-390.png'), animations: 'disabled' })
  expect(planted.resumes).toBe(0)
})

test('Details shows a sandbox\'s size against its limit, and Insights › Storage lists sessions by size at desktop and phone width', async ({ page, cloudfield }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const { url } = await plantEnded(page, cloudfield, true, {
    status: 'running', state: 'finished', reason: undefined, finished_at: null, finish_unopened: false, asleep_since: ago(30),
    sandbox: {
      state: 'asleep',
      disk: { bytes: 28 * GiB, limit_bytes: 32 * GiB, bound_bytes: 32 * GiB, parts: { root: 2 * GiB, data: 15 * GiB, cache: 9 * GiB, checkouts: 2 * GiB }, measured_at: ago(31) },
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
  await expect(facts).toContainText('Sandbox size28.0 GB of its 32.0 GB limitAt the limit, writes fail until files are deleted.data disk with /tmp')
  await expect(facts).toContainText('data disk with /tmp 15.0 GBbuild cache 9.0 GBroot disk 2.0 GBcheckouts 2.0 GBmeasured')
  await page.screenshot({ path: testInfo.outputPath('disk-size-details-desktop.png'), animations: 'disabled' })

  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Insights', exact: true }).click()
  await page.getByRole('tab', { name: 'System', exact: true }).click()
  await page.getByRole('button', { name: 'All 2 sessions' }).click({ timeout: 30_000 })
  const list = page.getByRole('list', { name: 'Sessions by size' })
  await expect(list.getByRole('listitem')).toHaveText([/^Add retry to the nightly export job\s*28\.0 GB of 32\.0 GB$/, /^run-kept-1\s*3\.0 GB checkout, sandbox removed$/], { timeout: 30_000 })
  await list.scrollIntoViewIfNeeded()
  await page.screenshot({ path: testInfo.outputPath('disk-sessions-by-size-desktop.png'), animations: 'disabled' })
  await page.setViewportSize({ width: 360, height: 844 })
  await list.scrollIntoViewIfNeeded()
  await expect(list.getByText('3.0 GB checkout, sandbox removed')).toBeInViewport()
  expect(await overflowX(page)).toBe(0)
  await page.screenshot({ path: testInfo.outputPath('disk-sessions-by-size-360.png'), animations: 'disabled' })

  await list.getByText('Add retry to the nightly export job').click()
  await expect(page.locator('[data-slot="pane-header"]').getByRole('heading', { name: 'Add retry to the nightly export job' })).toBeVisible()
})
