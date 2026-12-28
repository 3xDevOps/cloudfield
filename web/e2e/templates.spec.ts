// A template is picked from the library list, schedules from its Schedule
// button and launches with a value typed over a parameter default; the
// schedule preview is whatever the real server's cron parser answered.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'launching the template needs a reachable Docker daemon')
test.use({ timezoneId: 'Europe/Berlin' })

test('a template schedules weekly in the browser zone and launches with a parameter filled in', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  await alice.api.rpc('template.save', {
    workspace_id: workspaces[0].id,
    name: 'nightly',
    task: 'run the {{scope}} sweep on {{branch}}',
    harness: 'fake',
    mode: 'headless',
    params: { scope: 'nightly', branch: 'main' },
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Templates', exact: true }).click()
  await expect(page.getByRole('option', { name: 'Template nightly' })).toContainText('Background')
  const detail = page.getByRole('region', { name: 'nightly' })
  await expect(detail).toContainText('2 of 2 filled')
  await expect(page.getByRole('form')).toHaveCount(0)

  await detail.getByRole('button', { name: 'Schedule', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Schedule nightly' })
  await dialog.getByRole('radio', { name: 'Weekly' }).click()
  await dialog.getByLabel('At', { exact: true }).fill('06:00')
  await expect(dialog.getByText('CRON_TZ=Europe/Berlin 0 6 * * 1', { exact: true })).toBeVisible()
  await dialog.getByRole('button', { name: 'Schedule', exact: true }).click()
  await expect(dialog.getByText(/^Next launch/)).toContainText(/06:00( AM)? your time/)
  await page.keyboard.press('Escape')
  await expect(detail).toContainText(/Mondays at 06:00( AM)? Europe\/Berlin, launches/)
  const { schedules } = await alice.api.rpc<{ schedules: { template: string; cron: string }[] }>('schedule.list', {
    workspace_id: workspaces[0].id,
  })
  expect(schedules).toEqual([expect.objectContaining({ template: 'nightly', cron: 'CRON_TZ=Europe/Berlin 0 6 * * 1' })])

  await detail.getByRole('textbox', { name: /^scope/ }).fill('weekly')
  await expect(detail.getByRole('region', { name: 'Preview' })).toHaveText('run the weekly sweep on main')
  await detail.getByRole('button', { name: 'Launch nightly' }).click()
  await expect(page.getByRole('heading', { name: 'run the weekly sweep on main', exact: true })).toBeVisible({ timeout: 60_000 })
})
