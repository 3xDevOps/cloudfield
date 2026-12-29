// A carried session's request to its owner to start it as an ordinary
// session, in Needs you, against a real server and gateway; e2e/carry-request.ts
// plants it. What is under test is what the owner sees: the request, how long
// it waited, and its two answers, at desktop width and in a narrow desktop
// window. carry-request.mobile.spec.ts checks it on a phone.

import type { Locator, Page } from '@playwright/test'
import { box, failed, noDevice, plantRequest, question, requestCard, why } from './carry-request'
import { expect, test } from './fixtures'

// How far a button's label runs past its edges, in pixels.
const clipped = (button: Locator) => button.evaluate((el) => {
  const box = el.getBoundingClientRect()
  const range = document.createRange()
  range.selectNodeContents(el)
  const text = range.getBoundingClientRect()
  return Math.max(0, box.left - text.left, text.right - box.right)
})
const overflowX = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)

test.use({ colorScheme: 'dark' })

test('a carried session\'s start request waits in Needs you with how long it waited, and Keep it stopped answers it, at desktop width and in a narrow window', async ({ page, cloudfield }, testInfo) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const { url, sent } = await plantRequest(page, cloudfield)
  await page.goto(url)
  const card = requestCard(page)
  await expect(card).toBeVisible()
  await expect(card.getByText('Start request', { exact: true })).toBeVisible()
  await expect(card).toContainText(/Waiting 2\dm/)
  await expect(card.getByText(why)).toBeVisible()
  await expect(card.locator('pre').getByText(failed)).toBeVisible()
  await expect(card.getByText(question)).toBeVisible()
  const row = page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('region', { name: 'Sessions' }).locator('[data-run-row="run-ended-1"]')
  // Read at the same moment: both ages move on the minute.
  await expect.poll(async () => {
    const [shown, listed] = await Promise.all([card.textContent(), row.textContent()])
    const age = /Waiting (\d+[smhd])/.exec(shown ?? '')?.[1]
    return age !== undefined && (listed ?? '').endsWith(age)
  }, { message: 'the sidebar shows the same wait as the card' }).toBe(true)
  const allow = card.getByRole('button', { name: 'Start with my GitHub login' })
  const deny = card.getByRole('button', { name: 'Keep it stopped' })
  await expect(allow).toBeVisible()
  await expect(deny).toBeVisible()
  const [a, d] = [(await allow.boundingBox())!, (await deny.boundingBox())!]
  expect(a.y + a.height, 'Start first, as a row above Keep it stopped, at 1280').toBeLessThanOrEqual(d.y)
  expect(await overflowX(page)).toBe(0)
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-request-1280.png'), animations: 'disabled' })

  for (const width of [430, 360]) {
    await page.setViewportSize({ width, height: 844 })
    await expect(card.getByRole('button', { name: 'Keep it stopped' })).toBeInViewport()
    for (const name of ['Start with my GitHub login', 'Keep it stopped']) expect(await clipped(card.getByRole('button', { name })), `${name} at ${width}`).toBe(0)
    const [a, d] = [(await allow.boundingBox())!, (await deny.boundingBox())!]
    expect(a.y + a.height, `Start first at ${width}`).toBeLessThanOrEqual(d.y)
    expect(Math.abs(a.width - d.width), `as wide at ${width}`).toBeLessThan(1)
    await expect(card.getByRole('button', { name: 'Show more' })).toHaveCount(0)
    const body = (await card.getByText(failed).boundingBox())!
    const box = (await card.boundingBox())!
    expect(body.y + body.height, `the earlier error's end inside the card at ${width}`).toBeLessThanOrEqual(box.y + box.height)
    expect(await overflowX(page)).toBe(0)
  }

  await card.getByRole('button', { name: 'Keep it stopped' }).click()
  await expect.poll(() => sent).toEqual([expect.objectContaining({ run_id: 'run-ended-1', request_id: 'carry-q8w2', option_id: 'deny-once' })])
})

test("on the server's own dashboard Start is shown disabled, not as the primary answer, with why directly under the answers", async ({ page, cloudfield }, testInfo) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const { url } = await plantRequest(page, cloudfield, true)
  await page.goto(url)
  const card = requestCard(page)
  const allow = card.getByRole('button', { name: 'Start with my GitHub login' })
  await expect(allow).toBeDisabled()
  await expect(allow).toHaveAccessibleDescription(noDevice)
  await expect(allow).not.toHaveClass(/bg-action/)
  const why = card.getByText(noDevice)
  const answers = card.getByRole('group', { name: /^Answers to / })
  for (const width of [1280, 430, 360]) {
    await page.setViewportSize({ width, height: width === 1280 ? 800 : 844 })
    await expect(why).toBeVisible()
    const [a, w] = [await box(answers), await box(why)]
    expect(w.y, `why below the answers at ${width}`).toBeGreaterThanOrEqual(a.y + a.height)
    expect(w.y - (a.y + a.height), `why directly under the answers at ${width}`).toBeLessThan(16)
    expect(Math.abs(w.x - a.x), `why aligned with the answers at ${width}`).toBeLessThan(1)
  }
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-request-server-1280.png'), animations: 'disabled' })
})

test('a status event with a new reason while the hold lasts moves neither the request\'s wait, the sidebar\'s nor the session\'s status age', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const { url, restate } = await plantRequest(page, cloudfield)
  await page.goto(url)
  const card = requestCard(page)
  const row = page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('region', { name: 'Sessions' }).locator('[data-run-row="run-ended-1"]')
  const minutes = (text: string | null, pattern: RegExp) => pattern.exec(text ?? '')?.[1]
  // Read at the same moment, each as minutes: the hold began 25 minutes before the plant, so all read 2x minutes.
  const cardAndRow = async () => {
    const [shown, listed] = await Promise.all([card.textContent(), row.textContent()])
    return [minutes(shown, /Waiting (\d+)m/), minutes(listed, /(\d+)m$/)]
  }
  const sameHold = (ages: (string | undefined)[]) => ages.every((age) => age !== undefined && /^2\d$/.test(age) && age === ages[0])
  await expect.poll(async () => sameHold(await cardAndRow()), { message: 'the card and the sidebar show the hold\'s wait' }).toBe(true)
  restate()
  await row.click()
  const facts = page.getByRole('complementary', { name: 'Session details' }).getByRole('region', { name: 'Details' })
  const changed = facts.getByRole('term').filter({ hasText: /^Changed$/ }).locator('..').getByRole('definition')
  // The planted run.get answers status_seq 5, older than the event's 6, so a read on opening the session keeps the event's state.
  await expect.poll(async () => {
    const [age, listed] = await Promise.all([changed.textContent(), row.textContent()])
    return sameHold([minutes(age, /^(\d+) minutes ago$/), minutes(listed, /(\d+)m$/)])
  }, { message: 'the session\'s Changed age and the sidebar show the hold\'s wait after the event' }).toBe(true)
  await page.goBack()
  await expect.poll(async () => sameHold(await cardAndRow()), { message: 'the card and the sidebar still show the hold\'s wait' }).toBe(true)
})
