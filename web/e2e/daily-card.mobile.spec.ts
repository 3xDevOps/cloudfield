// A daily card on a 390-wide phone: opened from Needs you, it takes the
// Assistant sheet's whole height with its buttons in thumb reach, and it ends
// as the member decides it. The card itself is planted (daily-cards.ts).

import type { Locator, Page } from '@playwright/test'
import { type Card, dailyOptions, editCard, headerHolds, launchCard, plantDaily, shop, wakeCard } from './daily-cards'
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

/** The sheet fills the phone with the card in place of the conversation, and its buttons sit in its bar, at least 44 px tall, over none of the card. */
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
  const last = waiting.locator('dl > div').last()
  await last.scrollIntoViewIfNeeded()
  const line = (await last.boundingBox())!
  const top = (await bar.boundingBox())!.y
  expect(line.y + line.height).toBeLessThanOrEqual(top)
}

test('a waiting daily card opens full height from Needs you, and Approve runs it and reads Done with its time', async ({ page, aether }) => {
  const { alice } = await shop(aether)
  const planted = await plantDaily(page)
  const card = wakeCard('run-nightly-export', 'Add a retry to the nightly export job')
  await page.goto(alice.url)
  await planted.eventsOpen()
  planted.raise(card)

  const { sheet, waiting } = await openFromNeedsYou(page, card)
  await expect(waiting).toContainText('Wake session')
  await expect(waiting).toContainText('No sandbox: a new one starts on your account.')
  await inReach(page, waiting, 'Wake')

  await waiting.getByRole('button', { name: 'Wake', exact: true }).tap()
  await expect.poll(() => planted.confirmed).toEqual([{ confirmation_id: card.id, approve: true, daily_digest: `digest-${card.id}` }])
  planted.end(card, 'succeeded')
  const done = sheet.getByRole('group', { name: 'Wake session', exact: true })
  await expect(done).toContainText(/Done · \S/)
  await expect(waiting).toBeHidden()
  await expect(page.getByRole('button', { name: /^Needs you, 1/ })).toBeHidden()
})

test('Decline ends a waiting daily card and runs nothing', async ({ page, aether }) => {
  const { alice } = await shop(aether)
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
  await expect(sheet.getByText(/^Done · /)).toBeHidden()
})

test('allow warning visible with Confirm', async ({ page, aether }) => {
  const { alice, workspace } = await shop(aether)
  const planted = await plantDaily(page)
  const card = launchCard(workspace)
  await page.goto(alice.url)
  await planted.eventsOpen()
  planted.raise(card)

  const { waiting } = await openFromNeedsYou(page, card)
  const bar = waiting.locator('[data-slot="request-footer"]')
  await expect(bar.getByText('This session will run tools without asking you.')).toBeInViewport()
  await expect(bar.getByRole('button', { name: 'Launch', exact: true })).toBeInViewport()
  await inReach(page, waiting, 'Launch')
})

test('a checkout card keeps its target label on a line and its diff on the first screen', async ({ page, aether }) => {
  const { alice } = await shop(aether)
  const planted = await plantDaily(page)
  await page.goto(alice.url)
  await planted.eventsOpen()
  planted.raise(editCard)

  const { waiting } = await openFromNeedsYou(page, editCard)
  await headerHolds(waiting, editCard.daily)
  await expect(waiting.locator('[data-slot="request-footer"]').getByRole('button', { name: 'Save edit' })).toBeInViewport()
})
