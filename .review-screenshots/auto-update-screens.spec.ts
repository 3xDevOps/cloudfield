// Review screenshots for the automatic-updates setting, dark mode, at
// 1440, 430 and 360 px. Only server.update_status is planted.

import type { Page, Route } from '@playwright/test'
import type { ServerUpdateStatus } from '../src/lib/types'
import { expect, test } from './fixtures'
import { seedWorkspace } from './harness/setup'

test.use({ colorScheme: 'dark' })

const out = process.env.SHOTS_DIR ?? '/tmp/auto-update-shots'
const widths = [1440, 430, 360]

const base: ServerUpdateStatus = {
  server_version: 'v0.10.0-nightly.11',
  latest: 'v0.10.0-nightly.11',
  latest_version: 'v0.10.0-nightly.11',
  update_available: false,
  capable: true,
  channel: 'nightly',
  auto_update: 'off',
  checked_at: '2026-11-29T12:00:00Z',
  phase: 'idle',
}

const json = (route: Route, body: unknown) =>
  route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })

async function plant(page: Page, status: ServerUpdateStatus) {
  await page.unroute('**/api/v1/server.update_status')
  await page.route('**/api/v1/server.update_status', (route) => json(route, status))
}

async function sidebar(page: Page, width: number) {
  const dismiss = page.getByRole('button', { name: 'Dismiss' })
  if (await dismiss.count()) await dismiss.first().click()
  if (width < 768) await page.getByRole('button', { name: 'More pages' }).click()
  await page.waitForTimeout(600)
}

const settle = (page: Page) => page.waitForTimeout(600)

test('automatic updates review screenshots', async ({ page, aether }) => {
  test.setTimeout(15 * 60 * 1000)
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('project'))

  await page.route('**/local/v1/update.check', (route) =>
    json(route, {
      cli: { version: base.server_version, commit: 'abc1234', latest: base.server_version, update_available: false, dev: false, disabled: false, can_self_update: true, checked_at: base.checked_at },
      server_version: base.server_version,
      server_behind: false,
      supervised: false,
      install_method: 'direct',
      cli_path: '/x/aether',
      client_update_required: false,
      can_self_update: true,
    }),
  )
  for (const width of widths) {
    await page.setViewportSize({ width, height: width > 500 ? 900 : 800 })

    for (const mode of ['off', 'idle', 'available'] as const) {
      await plant(page, { ...base, auto_update: mode })
      await page.goto(`${alice.url}&page=settings&id=server`)
      const row = page.locator('#auto-update')
      await expect(row.getByRole('radio', { name: 'Off' })).toBeVisible()
      if (mode === 'available') await row.getByText('What an update interrupts').click()
      await row.scrollIntoViewIfNeeded()
      await page.screenshot({ path: `${out}/settings-${mode}-${width}.png` })
    }

    await plant(page, base)
    await page.goto(`${alice.url}&page=settings&id=server`)
    await page.locator('#auto-update').getByRole('radio', { name: 'As soon as released' }).click()
    await expect(page.getByRole('dialog', { name: 'Update as soon as a release is out?' })).toBeVisible()
    await settle(page)
    await page.screenshot({ path: `${out}/confirm-available-${width}.png` })

    await plant(page, { ...base, latest: 'v0.10.0-nightly.12', latest_version: 'v0.10.0-nightly.12', update_available: true, prompt: 'v0.10.0-nightly.12' })
    await page.goto(alice.url)
    await sidebar(page, width)
    await expect(page.getByText('Server update available').first()).toBeVisible()
    await page.screenshot({ path: `${out}/sidebar-off-prompt-${width}.png` })

    await plant(page, { ...base, auto_update_note: 'dropped' })
    await page.goto(alice.url)
    await sidebar(page, width)
    await expect(page.getByText('Auto-updates are now off').first()).toBeVisible()
    await page.screenshot({ path: `${out}/upgrade-note-sidebar-${width}.png` })
    await page.getByRole('button', { name: 'Choose' }).first().click()
    await expect(page.getByRole('dialog', { name: 'Updates' })).toBeVisible()
    await settle(page)
    await page.screenshot({ path: `${out}/upgrade-note-dialog-${width}.png` })
    await page.goto(`${alice.url}&page=settings&id=server`)
    await page.locator('#auto-update').scrollIntoViewIfNeeded()
    await page.screenshot({ path: `${out}/upgrade-note-settings-${width}.png` })

    await plant(page, {
      ...base,
      auto_update: 'available',
      latest: 'v0.10.0-nightly.12',
      latest_version: 'v0.10.0-nightly.12',
      update_available: true,
      phase: 'scheduled',
      pending: { version: 'v0.10.0-nightly.12', requested_by: 'server', requested_at: '2026-11-29T12:00:00Z', by_server: true, rule: 'available' },
      waiting: { runs: 4, paused: 0, shells: 1, starting: 1 },
    })
    await page.goto(alice.url)
    await sidebar(page, width)
    await page.getByRole('button', { name: 'Details', exact: true }).first().click()
    await expect(page.getByText('Scheduled by the server, applies as soon as no session is starting.')).toBeVisible()
    await settle(page)
    await page.screenshot({ path: `${out}/pending-available-${width}.png` })
  }
})
