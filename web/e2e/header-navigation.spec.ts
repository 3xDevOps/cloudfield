import { expect, test } from './fixtures'
import { seedWorkspace } from './harness/setup'

test('page tabs that do not fit scroll into view, never into a menu, across resize and text-size changes', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server, repo)
  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto(alice.url)
  await page.evaluate(() => document.fonts.ready)

  const navigation = page.getByRole('navigation', { name: 'Main navigation' })
  const home = navigation.getByRole('button', { name: 'Home', exact: true })
  const activity = navigation.getByRole('button', { name: 'Activity', exact: true })
  const inView = async () => {
    const strip = await navigation.evaluate((nav) => nav.closest('[data-slot=fade-strip]')!.getBoundingClientRect())
    const tab = (await activity.boundingBox())!
    return tab.x >= strip.left && tab.x + tab.width <= strip.right
  }
  await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'Settings', exact: true }).click()
  await page.getByLabel('Text size', { exact: true }).click()
  await page.getByRole('option', { name: 'Larger', exact: true }).click()

  await page.setViewportSize({ width: 800, height: 844 })
  await expect(home).toBeInViewport()
  await expect.poll(inView).toBe(false)
  await expect(navigation.getByRole('button', { name: 'More navigation' })).toHaveCount(0)

  // Keyboard focus scrolls the strip to the tab, and the tab opens its page.
  await home.focus()
  for (let i = 0; i < 20 && !(await activity.evaluate((tab) => tab === document.activeElement)); i++) await page.keyboard.press('Tab')
  await expect(activity).toBeFocused()
  await expect.poll(inView).toBe(true)
  await page.keyboard.press('Enter')
  await expect(page.getByRole('heading', { level: 1, name: 'Activity', exact: true })).toBeFocused()
  await expect(activity).toHaveAttribute('aria-current', 'page')

  await page.setViewportSize({ width: 1280, height: 900 })
  await expect(home).toBeInViewport()
  await expect.poll(inView).toBe(true)
})
