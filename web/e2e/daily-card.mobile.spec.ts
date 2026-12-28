// A daily card on a 390-wide phone: opened from Needs you, it takes the
// Assistant sheet's whole height with its buttons in thumb reach, and it ends
// as the member decides it. The card itself is planted (daily-cards.ts).

import type { Locator, Page } from '@playwright/test'
import { answerCard, type Card, dailyOptions, editCard, headerHolds, launchCard, plantDaily, replacedAnswer, shop, wakeCard } from './daily-cards'
import { expect } from './fixtures'
import { test } from './mobile'

test.use({ serverOptions: dailyOptions, viewport: { width: 390, height: 844 }, colorScheme: 'dark' })

async function openFromNeedsYou(page: Page, card: Card) {
  await page.getByRole('button', { name: 'Needs you, 1' }).tap()
  const row = page.getByRole('list', { name: 'Needs you' }).getByRole('group', { name: card.daily.title })
  await expect(row).toContainText(card.daily.target.label)
  await row.getByRole('button', { name: 'Open card' }).tap()
  const sheet = page.locator('#assistant')
  const waiting = sheet.getByRole('group', { name: `Approve this action? ${card.summary}` })
  await expect(waiting).toBeVisible()
  return { sheet, waiting }
}

/** The sheet fills the phone with the card in place of the conversation, and its buttons sit in its bar, at least 44 px tall, right after the card's last row and over none of it. */
async function inReach(page: Page, waiting: Locator, primary: string) {
  const viewport = page.viewportSize()!
  const sheet = (await page.locator('#assistant').boundingBox())!
  expect(sheet.height).toBeGreaterThanOrEqual(viewport.height - 1)
  // The card takes the conversation's place, so nothing scrolls it out from under the buttons.
  await expect(page.locator('#assistant').getByRole('log', { name: 'Assistant conversation' })).toBeHidden()
  const bar = waiting.locator('[data-slot="request-footer"]')
  const button = (await bar.getByRole('button', { name: primary, exact: true }).boundingBox())!
  expect(button.height).toBeGreaterThanOrEqual(44)
  expect(button.y + button.height).toBeLessThanOrEqual(viewport.height)
  // In thumb reach: the bottom third of the phone.
  expect(button.y + button.height).toBeGreaterThanOrEqual(viewport.height * 2 / 3)
  const last = waiting.locator('dl > div').last()
  // Scrolled to its end, the card's last line sits above the bar, not under it.
  await waiting.evaluate((card) => card.closest('.overflow-y-auto')?.scrollTo(0, 1e6))
  const line = (await last.boundingBox())!
  const top = (await bar.boundingBox())!.y
  expect(line.y + line.height).toBeLessThanOrEqual(top)
  // The bar follows the card's last row, with no empty band between them.
  const end = (await waiting.locator('[data-slot="request-section"]').last().locator(':scope > *').last().boundingBox())!
  expect(top - (end.y + end.height)).toBeLessThan(32)
}

test('a waiting daily card opens full height from Needs you, and Approve runs it and reads Done with its time', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  const card = wakeCard('run-nightly-export', 'Add a retry to the nightly export job')
  await page.goto(alice.url)
  await planted.eventsOpen()
  planted.raise(card)

  const { sheet, waiting } = await openFromNeedsYou(page, card)
  await expect(waiting).toContainText('Resume session')
  await expect(waiting).toContainText('A new sandbox starts on your account.')
  await inReach(page, waiting, 'Resume')

  await waiting.getByRole('button', { name: 'Resume', exact: true }).tap()
  await expect.poll(() => planted.confirmed).toEqual([{ confirmation_id: card.id, approve: true, daily_digest: `digest-${card.id}` }])
  planted.end(card, 'succeeded')
  const done = sheet.getByRole('group', { name: 'Resume session', exact: true })
  await expect(done).toContainText(/Done at \S/)
  await expect(done.getByRole('region', { name: 'Before it ran' })).toContainText('A new sandbox starts on your account.')
  await expect(done.getByRole('button', { name: 'Open session' })).toBeVisible()
  await expect(waiting).toBeHidden()
  await expect(page.getByRole('button', { name: /^Needs you, 1/ })).toBeHidden()
})

test('Decline ends a waiting daily card and runs nothing', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  const card = wakeCard('run-nightly-export', 'Add a retry to the nightly export job')
  await page.goto(alice.url)
  await planted.eventsOpen()
  planted.raise(card)

  const { sheet, waiting } = await openFromNeedsYou(page, card)
  await waiting.getByRole('button', { name: 'Decline', exact: true }).tap()
  await expect.poll(() => planted.confirmed).toEqual([{ confirmation_id: card.id, approve: false }])
  planted.end(card, 'declined')
  await expect(waiting).toBeHidden()
  await expect(sheet.getByRole('group', { name: /\. You declined$/ })).toBeVisible()
  await expect(sheet.getByText(/^Done at /)).toBeHidden()
})

test('Ask again on an expired card asks in one tap, its button in reach', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  const card = wakeCard('run-nightly-export', 'Add a retry to the nightly export job')
  await page.goto(alice.url)
  await planted.eventsOpen()
  planted.raise(card)

  const { sheet, waiting } = await openFromNeedsYou(page, card)
  planted.end(card, 'expired')
  await expect(waiting).toBeHidden()
  const ended = sheet.getByRole('group', { name: card.daily.title, exact: true })
  await expect(ended).toContainText('Expired. No answer in 10 minutes.')
  await expect(ended).toContainText('Nothing ran.')
  const ask = ended.getByRole('button', { name: 'Ask again' })
  await expect(ask).toBeInViewport({ ratio: 1 })
  await ask.tap()
  const prompt = `Ask again: ${card.daily.title}`
  await expect(sheet.getByRole('log', { name: 'Assistant conversation' }).getByText(prompt, { exact: true })).toBeVisible()
  await expect(ask).toBeDisabled()
  expect(planted.prompts).toEqual([prompt])
})

test('allow warning visible with Confirm', async ({ page, cloudfield }) => {
  const { alice, workspace } = await shop(cloudfield)
  const planted = await plantDaily(page)
  const card = launchCard(workspace)
  await page.goto(alice.url)
  await planted.eventsOpen()
  planted.raise(card)

  const { waiting } = await openFromNeedsYou(page, card)
  const bar = waiting.locator('[data-slot="request-footer"]')
  const warning = bar.locator('[data-slot="daily-warning"]').filter({ hasText: 'This session will run tools without asking you.' })
  await expect(warning).toBeInViewport()
  // A tinted band, not text in the button's colour alone.
  expect(await warning.evaluate((line) => getComputedStyle(line).backgroundColor)).not.toBe('rgba(0, 0, 0, 0)')
  // The title names the workspace, so the line under it does not repeat it.
  await expect(waiting.getByText(workspace.name, { exact: true })).toHaveCount(0)
  const launch = bar.getByRole('button', { name: 'Launch with Always allow', exact: true })
  await expect(launch).toBeInViewport()
  await inReach(page, waiting, 'Launch with Always allow')
  // The longer label keeps one line, whole, and neither button runs into the other.
  const primary = (await launch.boundingBox())!
  const decline = (await bar.getByRole('button', { name: 'Decline', exact: true }).boundingBox())!
  expect(await launch.evaluate((button) => button.scrollWidth <= button.clientWidth)).toBe(true)
  expect(primary.height).toBeLessThanOrEqual(48)
  const apart = decline.x + decline.width <= primary.x || primary.x + primary.width <= decline.x || decline.y + decline.height <= primary.y || primary.y + primary.height <= decline.y
  expect(apart).toBe(true)
})

test('a checkout card keeps its target label on a line and its diff on the first screen', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  await page.goto(alice.url)
  await planted.eventsOpen()
  planted.raise(editCard)

  const { waiting } = await openFromNeedsYou(page, editCard)
  await headerHolds(waiting, editCard.daily)
  await inReach(page, waiting, 'Save edit')
  // The expiry sits under the title, which keeps the card's full width.
  const title = (await waiting.getByText(editCard.daily.title, { exact: true }).boundingBox())!
  expect(title.height).toBeLessThanOrEqual(30)
  expect((await waiting.getByText(/^expires /).boundingBox())!.y).toBeGreaterThanOrEqual(title.y + title.height - 1)
  // Diff lines wrap inside the card.
  await expect.poll(() => waiting.locator('[data-slot="daily-input"]').evaluate((box) => box.scrollWidth <= box.clientWidth)).toBe(true)
  // A fact's label sits over its value.
  const fact = waiting.locator('dl > div').filter({ hasText: 'SHA-256 of' })
  const label = (await fact.locator('dt').boundingBox())!
  expect((await fact.locator('dd').boundingBox())!.y).toBeGreaterThanOrEqual(label.y + label.height - 1)
})

test('below-fold size shown', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  const text = ['@@ -1,0 +1,60 @@', ...Array.from({ length: 60 }, (_, i) => `+export const retryDelay${i + 1} = ${(i + 1) * 250}`)].join('\n')
  const card = { ...editCard, id: 'card-long-edit', daily: { ...editCard.daily, body: { kind: 'diff' as const, label: 'Diff', text } } }
  await page.goto(alice.url)
  await planted.eventsOpen()
  planted.raise(card)

  const { waiting } = await openFromNeedsYou(page, card)
  const bar = waiting.locator('[data-slot="request-footer"]')
  await expect(bar.getByText(/^\d+ more changed lines below\. Read them before you tap Save edit\.$/)).toBeVisible()
  await expect(waiting.getByText('Scrolls inside the card. Nothing is cut.')).toBeVisible()
  await waiting.locator('[data-slot="daily-input"] code').last().scrollIntoViewIfNeeded()
  await waiting.locator('dl').last().scrollIntoViewIfNeeded()
  await expect(bar.getByText(/more changed line/)).toBeHidden()
})

test('a table fits the phone: a long address wraps like any row, and a time reads in the clock', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  const address = `https://shop.example.test/checkout/slow?phone=${'4'.repeat(120)}`
  const taken = '2026-12-16T09:43:33Z'
  const card: Card = {
    ...wakeCard('run-nightly-export', 'Add a retry to the nightly export job'),
    id: 'card-captures',
    daily: {
      title: 'Keep 1 capture',
      target: { kind: 'run', id: 'run-nightly-export', label: 'Add a retry to the nightly export job' },
      lines: [],
      body: { kind: 'table', label: 'Captures', rows: [['Capture', 'Taken', 'Id'], [`Browser: ${address}`, taken, '0f1e2d3c4b5a69788796a5b4c3d2e1f0']], times: [1] },
      facts: [],
      confirm: 'Keep',
    },
  }
  await page.goto(alice.url)
  await planted.eventsOpen()
  planted.raise(card)

  const { waiting } = await openFromNeedsYou(page, card)
  const box = waiting.locator('[data-slot="daily-input"]')
  await expect.poll(() => box.evaluate((input) => input.scrollWidth <= input.clientWidth)).toBe(true)
  await expect(waiting.getByText('Scrolls inside the card. Nothing is cut.')).toBeHidden()
  const time = box.locator('td time')
  await expect(time).toHaveAttribute('datetime', taken)
  await expect(time).not.toHaveText(taken)
  await expect(time).toHaveText(/\d{1,2}:\d{2}/)
  for (const header of ['Capture', 'Taken', 'Id']) await expect(box.getByRole('columnheader', { name: header })).toBeInViewport({ ratio: 1 })
})

test('an answer card the session replaced can no longer run, with Dismiss and Ask again in reach', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  const card = answerCard('run-login-redirect', 'Limit the login redirect to same-origin paths')
  await page.goto(alice.url)
  await planted.eventsOpen()
  planted.raise(card)
  const { sheet } = await openFromNeedsYou(page, card)

  planted.end(card, 'failed', replacedAnswer)
  const ended = sheet.getByRole('group', { name: card.daily.title, exact: true })
  await expect(ended).toContainText('Can no longer run.')
  await expect(ended).toContainText(replacedAnswer)
  for (const name of ['Dismiss', 'Ask again']) await expect(ended.getByRole('button', { name })).toBeInViewport()
  await expect(sheet.getByRole('button', { name: 'Retry' })).toHaveCount(0)
})
