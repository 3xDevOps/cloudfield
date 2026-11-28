// A script of the first page can fail to load: Chrome cancels requests in
// flight when the device's network changes. The page must not stay on the
// splash for it, and must not say it cannot start when it did.

import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'

const chunks = '**/_next/static/chunks/*.js'
const pathOf = (url: string) => new URL(url).pathname

async function writtenInThePage(page: Page, url: string) {
  const html = await (await page.request.get(url)).text()
  return [...html.matchAll(/<script src="([^"]+)"/g)].map((match) => match[1])
}

test('a first-page script that does not load is named, with a way to try again', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  let blocked: string | undefined
  let pass = false
  await page.route(chunks, (route) => {
    const path = pathOf(route.request().url())
    blocked ??= path
    if (!pass && path === blocked) return route.abort('internetdisconnected')
    return route.continue()
  })
  await page.goto(alice.url)
  const alert = page.getByRole('alert')
  await expect(alert).toContainText('Cloudfield could not load this script')
  await expect(alert.locator('code')).toHaveText(blocked!)
  await expect(page.locator('[data-app]')).not.toBeAttached()

  pass = true
  await alert.getByRole('button', { name: 'Reload' }).click()
  await expect(page.locator('[data-app]')).toBeAttached()
})

test('a script that fails while the stylesheet is still on its way is named too', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const [first] = await writtenInThePage(page, alice.url)
  await page.route('**/_next/static/chunks/*.css', async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 1000))
    await route.continue()
  })
  // An answer with a status is in the browser's resource timings as a
  // response, so only the error event tells that the script did not load.
  await page.route(chunks, (route) => (pathOf(route.request().url()) === first ? route.fulfill({ status: 404 }) : route.continue()))
  await page.goto(alice.url)
  await expect(page.getByRole('alert').locator('code')).toHaveText(first)
})

test('a script the framework fetches again and gets leaves no message on the running dashboard', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const written = await writtenInThePage(page, alice.url)
  let retried: string | undefined
  let requests = 0
  await page.route(chunks, (route) => {
    const path = pathOf(route.request().url())
    if (written.includes(path)) return route.continue()
    retried ??= path
    if (path === retried && requests++ === 0) return route.abort('internetdisconnected')
    return route.continue()
  })
  await page.goto(alice.url)
  await expect(page.locator('[data-app]')).toBeAttached()
  expect(requests).toBeGreaterThan(1)
  await expect(page.locator('[data-script-error]')).toHaveCount(0)
})
