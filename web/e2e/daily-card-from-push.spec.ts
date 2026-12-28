// A daily card reaches a dashboard that is already open: the assistant.cards
// event alone puts it in the Needs you count and list, its row and its push
// link open it, and a card whose fact changed leaves Needs you and says why.
// The card itself is planted (daily-cards.ts).

import { type Card, dailyOptions, plantDaily, shop } from './daily-cards'
import { expect, test } from './fixtures'

test.use({ serverOptions: dailyOptions, viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })

const pushCard = (runID: string): Card => ({
  id: 'card-push',
  method: 'daily.checkout.change',
  tool: 'cloudfield_checkout_change',
  input: { action: 'push', run_id: runID },
  summary: 'Push cloudfield/fix-login-redirect: Limit the login redirect to same-origin paths',
  reason: 'The tests pass on 7c41e0d, and you asked to push when they pass.',
  daily: {
    title: 'Push cloudfield/fix-login-redirect',
    target: { kind: 'run', id: runID, label: 'Limit the login redirect to same-origin paths' },
    lines: [
      { label: 'Session', value: 'yours' },
      { label: 'Head', value: '7c41e0d' },
      { label: 'To', value: 'origin (example/shop), branch cloudfield/fix-login-redirect' },
    ],
    body: { kind: 'table', label: 'Commits it pushes', rows: [['Commit', 'Subject'], ['5e2b8d4', 'Limit next to same-origin paths'], ['7c41e0d', 'Skip the login page as a redirect target']] },
    facts: [
      { name: 'branch', label: 'Branch', value: 'cloudfield/fix-login-redirect' },
      { name: 'head', label: 'Head commit', value: '7c41e0d' },
    ],
    confirm: 'Push',
  },
})

test('a card raised while the dashboard is open joins Needs you at once, and its row opens the card', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  let loads = 0
  page.on('load', () => loads++)
  await page.goto(alice.url)
  const needsYou = page.getByRole('button', { name: /^Needs you/ }).first()
  await expect(needsYou).toHaveAccessibleName('Needs you')
  await planted.eventsOpen()
  // The page has read Needs you and no read is in flight, so only the card's event can bring the card in.
  await planted.settled()

  const card = pushCard('run-login-redirect')
  planted.raise(card)
  await expect(needsYou).toHaveAccessibleName('Needs you, 1 waiting')
  await needsYou.click()
  const row = page.getByRole('list', { name: 'Needs you' }).getByRole('group', { name: card.daily.title })
  await expect(row).toContainText(card.daily.target.label)
  await expect(row).toContainText('The Assistant asks for your approval')
  await expect(row.getByRole('button', { name: /^Later/ })).toBeVisible()
  await row.getByRole('button', { name: 'Ignore', exact: true }).click()
  await expect(row).toBeHidden()
  await expect(needsYou).toHaveAccessibleName('Needs you')
  await page.getByRole('button', { name: 'View ignored' }).click()
  const ignored = page.getByRole('list', { name: 'Ignored requests' }).getByRole('group', { name: card.daily.title })
  await ignored.getByRole('button', { name: 'Restore', exact: true }).click()
  await expect(needsYou).toHaveAccessibleName('Needs you, 1 waiting')
  expect(planted.confirmed).toEqual([])
  expect(loads).toBe(1)

  await row.getByRole('button', { name: 'Open card' }).click()
  const assistant = page.locator('#assistant')
  const shown = assistant.getByRole('group', { name: `Approve this action? ${card.summary}` })
  await expect(shown).toBeVisible()
  await expect(assistant.getByLabel(`From your notification: ${card.summary}. Approve or decline below.`)).toBeFocused()
  // One ring, on the card's own edge.
  expect(await assistant.getByLabel(`From your notification: ${card.summary}. Approve or decline below.`).evaluate((ring) => getComputedStyle(ring).outlineOffset)).toBe('-2px')
  await expect(shown.getByRole('region', { name: /Commits it pushes/ })).toContainText('Skip the login page as a redirect target')
  expect(loads).toBe(1)
})

test('push opens the card', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  const card = pushCard('run-login-redirect')
  planted.raise(card)
  await page.goto(`${alice.url}&assistant=1&card=${card.id}`)
  const assistant = page.locator('#assistant')
  await expect(assistant.getByRole('group', { name: `Approve this action? ${card.summary}` })).toBeVisible()
  await expect(assistant.getByLabel(`From your notification: ${card.summary}. Approve or decline below.`)).toBeFocused()
  await expect(assistant.getByRole('button', { name: 'Push', exact: true })).toBeInViewport()
})

test('a card whose fact changed leaves Needs you and shows its line', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  await page.goto(alice.url)
  await planted.eventsOpen()
  const card = pushCard('run-login-redirect')
  planted.raise(card)
  const needsYou = page.getByRole('button', { name: /^Needs you/ }).first()
  await needsYou.click()
  const row = page.getByRole('list', { name: 'Needs you' }).getByRole('group', { name: card.daily.title })
  await row.getByRole('button', { name: 'Open card' }).click()
  const assistant = page.locator('#assistant')
  await expect(assistant.getByRole('group', { name: `Approve this action? ${card.summary}` })).toBeVisible()

  const why = 'Nothing was run: Head commit changed after the card was made. It was 7c41e0d; it is now 9d0e6aa.'
  planted.end(card, 'failed', why)
  await expect(row).toBeHidden()
  await expect(needsYou).toHaveAccessibleName('Needs you')
  const ended = assistant.getByRole('group', { name: card.daily.title, exact: true })
  await expect(ended).toContainText('Can no longer run.')
  await expect(ended).toContainText(why)
  await expect(ended).toContainText(/As of .+, out of date\./)
  await expect(ended.getByRole('button', { name: 'Ask again' })).toBeVisible()
  await expect(assistant.getByRole('button', { name: 'Push', exact: true })).toBeHidden()
})
