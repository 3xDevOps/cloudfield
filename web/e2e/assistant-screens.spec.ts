// The Assistant's order, recommend and open screens in the desktop panel,
// scripted as described in assistant-screens.ts.

import { plantScreens, shoot } from './assistant-screens'
import { expect, test } from './fixtures'

test.use({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })

test('an order opens each decision, a recommend shows beside its question, and an open button goes to its page', async ({ page, aether }) => {
  const { url, planted } = await plantScreens(page, aether)
  await page.goto(url)
  await page.getByRole('button', { name: 'Assistant' }).first().click()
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
  await expect(order.getByText('· Answered')).toBeVisible()

  const openQuestion = assistant.getByRole('button', { name: 'Open question' })
  await openQuestion.focus()
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/page=needs-you&id=q-migration/)

  await assistant.getByRole('button', { name: 'Open Memory' }).click()
  await expect(page).toHaveURL(/page=memory/)
})
