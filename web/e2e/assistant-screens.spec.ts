// The Assistant's order, recommend and open screens in the desktop panel,
// scripted as described in assistant-screens.ts.

import { plantScreens, shoot } from './assistant-screens'
import { expect, test } from './fixtures'

test.use({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })

test('an order opens each decision, a recommend shows beside its question, and an open button goes to its page', async ({ page, cloudfield }) => {
  const { url, planted } = await plantScreens(page, cloudfield)
  await page.goto(url)
  await page.getByRole('button', { name: 'Assistant', exact: true }).first().click()
  const assistant = page.locator('#assistant')
  await planted.screens()

  const order = assistant.locator('[data-kind="order"]')
  await expect(order.getByText('3 to answer')).toBeVisible()
  await expect(assistant.getByText('The Assistant recommends B on “Checkout redesign”’s question', { exact: false })).toBeVisible()
  await expect(assistant.getByText(', because payments has no foreign keys into orders')).toBeVisible()
  await shoot(page, 'turn')

  // The conversation keeps its newest item in view, so the row is reached by keyboard rather than a click at a point.
  await order.getByRole('button', { name: 'Button colour on checkout' }).focus()
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/page=needs-you&id=q-colour/)

  // The person answered one elsewhere: read again, the order counts what is left and marks it.
  planted.list(['migration', 'copy'])
  await page.reload()
  await planted.screens(2)
  await expect(order.getByText('2 to answer')).toBeVisible()
  await expect(order.getByText('Answered', { exact: true })).toBeVisible()

  const openQuestion = assistant.getByRole('button', { name: 'Open question' })
  await openQuestion.focus()
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/page=needs-you&id=q-migration/)

  await assistant.getByRole('button', { name: 'Open Memory' }).click()
  await expect(page).toHaveURL(/page=memory/)
})

test('Needs you shows the member’s own Assistant’s recommendation beside the agent’s pick, on a card and in a decision', async ({ page, cloudfield }) => {
  const { url, planted } = await plantScreens(page, cloudfield)
  planted.list(['release', 'migration', 'copy'])
  await page.goto(`${url}&page=needs-you`)
  const migration = page.getByRole('group', { name: 'Checkout redesign: Which migration runs first?' })
  await expect(migration.getByRole('button', { name: 'Answer: Payments table first' }).getByText('Assistant’s pick')).toBeVisible()
  await expect(page.getByRole('group', { name: 'Checkout redesign: What does the empty cart say?' }).getByText('Your Assistant recommends none of the options')).toBeVisible()
  await expect(page.getByText('No sessions yet.')).toBeVisible()
  await shoot(page, 'cards')
  await page.goto(`${url}&page=needs-you&id=q-release`)
  await expect(page.getByText('Agent picks A')).toBeVisible()
  await expect(page.getByText('Your Assistant recommends B')).toBeVisible()
  await expect(page.getByRole('radio', { name: 'B, Thursday' }).getByText('Assistant’s pick')).toBeVisible()
  await shoot(page, 'decision')
})

test('a recommendation that arrives while Needs you is open shows on its question’s card without a reload', async ({ page, cloudfield }) => {
  const { url, planted } = await plantScreens(page, cloudfield)
  planted.recommending(false)
  await page.goto(`${url}&page=needs-you`)
  const migration = page.getByRole('group', { name: 'Checkout redesign: Which migration runs first?' })
  await expect(migration.getByRole('button', { name: 'Answer: Orders table first' }).getByText('Its pick')).toBeVisible()
  await page.getByRole('button', { name: 'Assistant', exact: true }).first().click()
  await expect(migration.getByText('Assistant’s pick')).toHaveCount(0)
  planted.recommending(true)
  await planted.screens()
  await expect(migration.getByRole('button', { name: 'Answer: Payments table first' }).getByText('Assistant’s pick')).toBeVisible()
})
