// A script of the first page can fail to load: Chrome cancels requests in
// flight when the device's network changes. The page must not stay on the
// splash for it.

import { expect, test } from './fixtures'

test('a first-page script that does not load is named, with a way to try again', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  let blocked: string | undefined
  let pass = false
  await page.route('**/_next/static/chunks/*.js', (route) => {
    const path = new URL(route.request().url()).pathname
    blocked ??= path
    if (!pass && path === blocked) return route.abort('internetdisconnected')
    return route.continue()
  })
  await page.goto(alice.url)
  const alert = page.getByRole('alert')
  await expect(alert).toContainText(`Cloudfield could not load ${blocked}`)
  await expect(page.locator('[data-app]')).not.toBeAttached()

  pass = true
  await alert.getByRole('button', { name: 'Reload' }).click()
  await expect(page.locator('[data-app]')).toBeAttached()
})
