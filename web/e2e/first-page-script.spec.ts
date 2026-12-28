// A script of the first page can fail to load: Chrome cancels requests in
// flight when the device's network changes. The page must not stay on the
// splash for it, must not load itself over and over, and must not say it
// cannot start when it did.

import type { Page } from '@playwright/test'
import { scriptReloadKey } from '../src/app/script-load-script'
import { expect, test } from './fixtures'

const chunks = '**/_next/static/chunks/*.js'
const pathOf = (url: string) => new URL(url).pathname

async function writtenInThePage(page: Page, url: string) {
  const html = await (await page.request.get(url)).text()
  return [...html.matchAll(/<script src="([^"]+)"/g)].map((match) => match[1])
}

function countLoads(page: Page) {
  const loads = { count: 0 }
  page.on('request', (request) => {
    if (request.isNavigationRequest()) loads.count++
  })
  return loads
}

const mark = (page: Page) => page.evaluate((key) => sessionStorage.getItem(key), scriptReloadKey)

test('a first-page script that fails once costs one reload and the dashboard starts', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const loads = countLoads(page)
  let failed = false
  await page.route(chunks, (route) => {
    if (failed) return route.continue()
    failed = true
    return route.abort('internetdisconnected')
  })
  await page.goto(alice.url)
  await expect(page.locator('[data-app]')).toBeAttached()
  expect(loads.count).toBe(2)
  await expect(page.locator('[data-script-error]')).toHaveCount(0)
  expect(await mark(page)).toBeNull()
})

test('a first-page script that fails twice is named after one reload, with a way to try again', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const loads = countLoads(page)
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
  // Long enough for a third load to have begun, had the mark not held.
  await page.waitForTimeout(2000)
  expect(loads.count).toBe(2)
  await expect(page.locator('[data-app]')).not.toBeAttached()

  pass = true
  await alert.getByRole('button', { name: 'Reload' }).click()
  await expect(page.locator('[data-app]')).toBeAttached()
  expect(await mark(page)).toBeNull()
})

test('a script that fails while the stylesheet is still on its way is named too', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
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

test('a script the framework fetches again and gets leaves no message on the running dashboard', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const written = await writtenInThePage(page, alice.url)
  // As after one reload: this failure is the second in a row, so it is named.
  await page.addInitScript((key) => sessionStorage.setItem(key, '1'), scriptReloadKey)
  let retried: string | undefined
  let requests = 0
  let named = false
  await page.route(chunks, async (route) => {
    const path = pathOf(route.request().url())
    if (written.includes(path)) return route.continue()
    retried ??= path
    if (path !== retried) return route.continue()
    if (requests++ === 0) return route.abort('internetdisconnected')
    named = (await page.locator('[data-script-error]').count()) === 1
    return route.continue()
  })
  await page.goto(alice.url)
  await expect(page.locator('[data-app]')).toBeAttached()
  expect(named).toBe(true)
  await expect(page.locator('[data-script-error]')).toHaveCount(0)
  expect(await mark(page)).toBeNull()
})

test('with a handed link still in the address nothing reloads by itself', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const loads = countLoads(page)
  let failed = false
  await page.route(chunks, (route) => {
    if (failed) return route.continue()
    failed = true
    return route.abort('internetdisconnected')
  })
  await page.goto(`${alice.url}#claim=handed`)
  await expect(page.getByRole('alert')).toContainText('Cloudfield could not load this script')
  // Long enough for a reload to have begun, had the script made one.
  await page.waitForTimeout(2000)
  expect(loads.count).toBe(1)
  expect(new URL(page.url()).hash).toBe('#claim=handed')
  expect(await mark(page)).toBeNull()
})

test('the page being replaced does not forget the reload when it starts after all', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const written = await writtenInThePage(page, alice.url)
  // Each reloaded page is slow to come, so the framework's second fetch of
  // its script lets the page before it start in the meantime.
  let pages = 0
  await page.route(alice.url, async (route) => {
    if (pages++ > 0) await new Promise((resolve) => setTimeout(resolve, 1500))
    await route.continue()
  })
  // One script the framework asks for itself fails on every first try and
  // loads on every second.
  let retried: string | undefined
  let requests = 0
  await page.route(chunks, (route) => {
    const path = pathOf(route.request().url())
    if (written.includes(path)) return route.continue()
    retried ??= path
    if (path !== retried || requests++ % 2 === 1) return route.continue()
    return route.abort('internetdisconnected')
  })
  await page.goto(alice.url)
  await expect.poll(() => pages).toBe(2)
  // Long enough for two more slow reloads, had the mark been cleared.
  await page.waitForTimeout(5000)
  expect(pages).toBe(2)
  await expect(page.locator('[data-app]')).toBeAttached()
  await expect(page.locator('[data-script-error]')).toHaveCount(0)
})
