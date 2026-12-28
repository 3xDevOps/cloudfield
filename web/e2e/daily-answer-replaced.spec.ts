// An answer card whose question the session replaced ends on its own call:
// it says why, with Dismiss and Ask again, and offers no Retry. The card
// itself is planted (daily-cards.ts).

import { answerCard, dailyOptions, plantDaily, replacedAnswer, shop } from './daily-cards'
import { expect, test } from './fixtures'

test.use({ serverOptions: dailyOptions, viewport: { width: 1280, height: 800 }, colorScheme: 'dark' })

test('an answer card the session replaced can no longer run, with Dismiss and Ask again', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  const card = answerCard('run-login-redirect', 'Limit the login redirect to same-origin paths')
  planted.raise(card)
  await page.goto(`${alice.url}&assistant=1&card=${card.id}`)
  const assistant = page.locator('#assistant')
  await expect(assistant.getByRole('group', { name: `Approve this action? ${card.summary}` })).toBeVisible()

  planted.end(card, 'failed', replacedAnswer)
  const ended = assistant.getByRole('group', { name: card.daily.title, exact: true })
  await expect(ended).toContainText('Can no longer run.')
  await expect(ended).toContainText(replacedAnswer)
  await expect(ended.getByRole('button', { name: 'Dismiss' })).toBeVisible()
  await expect(ended.getByRole('button', { name: 'Ask again' })).toBeVisible()
  await expect(assistant.getByRole('button', { name: 'Retry' })).toHaveCount(0)
})
