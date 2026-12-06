import { expect, test } from './fixtures'
import { seedWorkspace } from './harness/setup'

test('header navigation preserves destinations and focus across resize and text-size changes', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server.addr, repo)
  // The release tag beside the mark takes its own width, and CI's tagless
  // clone shows dev where a tagged one shows its tag, so the version is pinned.
  await page.route('**/api/v1/server.info', async (route) => {
    const info = await (await route.fetch()).json()
    await route.fulfill({ json: { ...info, server_version: 'v1.2.3' } })
  })
  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto(alice.url)
  await page.evaluate(() => document.fonts.ready)

  const navigation = page.getByRole('navigation', { name: 'Main navigation' })
  const home = navigation.getByRole('button', { name: 'Home', exact: true })
  const activity = navigation.getByRole('button', { name: 'Activity', exact: true })
  const more = navigation.getByRole('button', { name: 'More navigation' })
  const menu = page.getByRole('menu', { name: 'More navigation' })
  const textSize = async (name: string) => {
    await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'Settings', exact: true }).click()
    await page.getByLabel('Text size', { exact: true }).click()
    await page.getByRole('option', { name, exact: true }).click()
  }

  // 880px holds every destination at the default text size and not at Larger.
  await textSize('Larger')
  await activity.focus()
  await page.setViewportSize({ width: 800, height: 844 })
  await expect(more).toBeFocused()
  await expect(home).toBeVisible()
  await expect(activity).toBeHidden()

  await more.press('Enter')
  await menu.getByRole('menuitem', { name: 'Activity', exact: true }).click()
  await expect(menu).toBeHidden()
  await expect(page.getByRole('heading', { level: 1, name: 'Activity', exact: true })).toBeFocused()

  await more.press('Enter')
  await menu.getByRole('menuitem', { name: 'Activity', exact: true }).focus()
  await page.setViewportSize({ width: 1280, height: 900 })
  await expect(menu).toBeHidden()
  await expect(activity).toBeFocused()
  await expect(more).toBeHidden()

  await page.setViewportSize({ width: 880, height: 900 })
  await expect(activity).toBeHidden()
  await textSize('Default')
  await expect(activity).toBeVisible()
  await expect(more).toBeHidden()

  await page.getByLabel('Text size', { exact: true }).click()
  await page.getByRole('option', { name: 'Larger', exact: true }).click()
  await expect(activity).toBeHidden()
  await expect(home).toBeVisible()
  await more.press('Enter')
  await expect(menu.getByRole('menuitem', { name: 'Activity', exact: true })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(more).toBeFocused()
})
