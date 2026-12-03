import { devices } from '@playwright/test'
import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const out = process.env.PICS ?? '/tmp/pictures/out'

test('pictures', async ({ browser, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('shop')
  await seedWorkspace(alice, aether.server.addr, repo)
  await alice.api.rpc('server.run_limits', { memory_bytes: 12_000_000_000 })
  const bob = await aether.member('bob')
  await bob.api.local('link.apply', { addr: aether.server.addr, invite: await aether.invite(alice), name: 'bob' })
  aether.installAgent(await memberID(bob), 'claude')

  const shapes = [
    ['desktop', { viewport: { width: 1280, height: 720 } }, 'Cloudfield'],
    ['phone', devices['Pixel 7'], 'Main navigation'],
  ] as const
  for (const [name, shape, nav] of shapes) {
    const context = await browser.newContext({ ...shape, colorScheme: 'dark' })
    const settings = await context.newPage()
    await settings.goto(`${alice.url}&page=settings&id=server`)
    await expect(settings.getByText(/GiB memory, 4096 processes\./)).toBeVisible()
    await settings.getByLabel('Processes').scrollIntoViewIfNeeded()
    await settings.getByText('Session limits', { exact: true }).evaluate((node) => node.scrollIntoView({ block: 'center' }))
    await settings.waitForTimeout(500)
    await settings.screenshot({ path: `${out}/settings-${name}.png` })

    const page = await context.newPage()
    await page.goto(bob.url)
    await page.getByRole('navigation', { name: nav }).getByRole('button', { name: 'New session' }).click()
    const dialog = page.getByRole('dialog', { name: 'New session' })
    if (name === 'phone') await dialog.getByRole('button', { name: /More options/ }).click()
    await dialog.getByRole('button', { name: /Resource limits/ }).click()
    await dialog.getByLabel('CPUs').fill('4')
    await expect(dialog.getByLabel('Memory (GiB)')).toHaveAttribute('placeholder', /^11\.1/)
    await dialog.getByLabel('CPUs').scrollIntoViewIfNeeded()
    await page.waitForTimeout(500)
    await page.screenshot({ path: `${out}/launch-${name}.png` })
    await dialog.getByLabel('Memory (GiB)').fill('16')
    await expect(dialog.getByText(/not 16/)).toBeVisible()
    await dialog.getByText(/not 16/).scrollIntoViewIfNeeded()
    await page.waitForTimeout(500)
    await page.screenshot({ path: `${out}/launch-over-${name}.png` })
    await context.close()
  }
})
