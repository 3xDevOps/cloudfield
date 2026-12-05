// A member's launch is held to the server's session limits. Bob, not an
// admin, types more CPUs than the limit Alice set: the launch dialog says
// what the session gets before he launches, and the toast after says what
// the server gave it, from the run.launch result.
//
// With a Docker daemon the run starts; without one the launch waits for
// room, and its result carries the lowered limits all the same.

import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

test('a member who asks for more than the server limit is told before and after the launch', async ({ browser, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('shop')
  await seedWorkspace(alice, aether.server.addr, repo)
  await alice.api.rpc('server.run_limits', { cpus: 0.5 })
  const bob = await aether.member('bob')
  await bob.api.local('link.apply', { addr: aether.server.addr, invite: await aether.invite(alice), name: 'bob' })
  aether.installAgent(await memberID(bob), 'claude')

  const page = await (await browser.newContext({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })).newPage()
  await page.goto(bob.url)
  await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' }).click()
  const dialog = page.getByRole('dialog', { name: 'New session' })
  await dialog.getByRole('button', { name: /Resource limits/ }).click()
  await expect(dialog.getByLabel('CPUs')).toHaveAttribute('placeholder', '0.5')
  await expect(dialog.getByText('Caps this run only, up to the server limit.', { exact: false })).toBeVisible()
  await dialog.getByLabel('CPUs').fill('4')
  await expect(dialog.getByText('This session gets 0.5 CPUs, not 4: that is the server limit. A super admin can raise it in Settings → Server → Session limits.')).toBeVisible()

  const answered = page.waitForResponse((response) => response.url().endsWith('/api/v1/run.launch'))
  await dialog.getByRole('button', { name: 'Launch', exact: true }).click()
  const response = await answered
  expect(response.request().postDataJSON()).toMatchObject({ limits: { cpus: 4 } })
  const result = await response.json()
  expect(result).toMatchObject({ limits: { cpus: 0.5 }, limits_asked: { cpus: 4 } })
  const toast = result.run
    ? 'Session launched within the server limit: 0.5 CPUs, not 4.'
    : 'The launch waits and starts by itself, within the server limit: 0.5 CPUs, not 4.'
  await expect(page.locator('[data-sonner-toast]').filter({ hasText: toast })).toBeVisible()
})

// 12000000000 bytes is 11.175870895385742 GiB. The dashboard shows it to two
// decimals. Saving another field keeps the bytes; a number typed is the number
// typed, so 11.18 asks for more than the limit.
test('a limit that is not a whole number of GiB is shown to two decimals and saved unchanged', async ({ browser, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('shop')
  await seedWorkspace(alice, aether.server.addr, repo)
  await alice.api.rpc('server.run_limits', { memory_bytes: 12_000_000_000 })
  const bob = await aether.member('bob')
  await bob.api.local('link.apply', { addr: aether.server.addr, invite: await aether.invite(alice), name: 'bob' })
  aether.installAgent(await memberID(bob), 'claude')

  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })
  const settings = await context.newPage()
  await settings.goto(`${alice.url}&page=settings&id=server`)
  await expect(settings.getByText(/Now: [\d.]+ CPUs, 11\.18 GiB memory, 4096 processes\./)).toBeVisible()
  await expect(settings.getByLabel('Memory (GiB)')).toHaveValue('11.18')
  await settings.getByLabel('Processes').fill('2048')
  await settings.locator('#run-limits').getByRole('button', { name: 'Save' }).click()
  await expect(settings.getByText(/11\.18 GiB memory, 2048 processes\./)).toBeVisible()
  expect(await alice.api.rpc('server.run_limits')).toMatchObject({ limits: { memory_bytes: 12_000_000_000, pids: 2048 } })

  const page = await context.newPage()
  await page.goto(bob.url)
  await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' }).click()
  const dialog = page.getByRole('dialog', { name: 'New session' })
  await dialog.getByRole('button', { name: /Resource limits/ }).click()
  await expect(dialog.getByLabel('Memory (GiB)')).toHaveAttribute('placeholder', '11.18')
  await dialog.getByLabel('Memory (GiB)').fill('11.18')
  await expect(dialog.getByText('This session gets 11.176 GiB memory, not 11.18: that is the server limit.', { exact: false })).toBeVisible()
  await dialog.getByLabel('Memory (GiB)').fill('1.1')
  await expect(dialog.getByRole('button', { name: /Resource limits/ })).toContainText('· 1.1 GiB memory')
  await dialog.getByLabel('Memory (GiB)').fill('16')
  await expect(dialog.getByText('This session gets 11.18 GiB memory, not 16: that is the server limit. A super admin can raise it in Settings → Server → Session limits.')).toBeVisible()
  await expect(dialog.getByRole('button', { name: /Resource limits/ })).toContainText('11.18 GiB memory')
})
