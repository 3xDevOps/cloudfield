// The Assistant's order and open screens in the phone sheet at 360 and 430
// pixels, scripted as described in assistant-screens.ts: Start steps through
// the order one decision a screen, and an open button closes the sheet
// before it goes.

import type { Locator } from '@playwright/test'
import { plantScreens, shoot } from './assistant-screens'
import { expect, test } from './fixtures'

// The conversation keeps its newest item in view, so its buttons are pressed by keyboard rather than a tap at a point.
async function press(button: Locator) {
  await button.focus()
  await button.press('Enter')
}

for (const width of [360, 430]) {
  test.describe(`at ${width}px`, () => {
    test.use({ viewport: { width, height: 844 }, colorScheme: 'dark' })

    test('Start steps through the order with Next and Back, and Open Memory closes the sheet', async ({ page, cloudfield }) => {
      const { url, planted } = await plantScreens(page, cloudfield)
      await page.goto(url)
      await page.getByRole('button', { name: 'Assistant', exact: true }).first().click()
      const sheet = page.getByRole('dialog', { name: 'Assistant' })
      await planted.screens()
      const order = sheet.locator('[data-kind="order"]')
      await expect(order.getByText('3 to answer')).toBeVisible()
      await order.scrollIntoViewIfNeeded()
      await shoot(page, 'order')

      await press(order.getByRole('button', { name: 'Start', exact: true }))
      await expect(order.getByRole('status')).toHaveText('3 left')
      await expect(order.getByText('Which migration runs first?')).toBeVisible()
      // The member's own Assistant's pick sits beside the asker's.
      await expect(order.getByText('Agent picks A')).toBeVisible()
      await expect(order.getByText('Your Assistant recommends B')).toBeVisible()
      // The order's header and Back place the decision, so it shows neither its own.
      await expect(order.getByRole('button', { name: /^Back to / })).toHaveCount(0)
      await expect(order.getByText('1 of 1')).toHaveCount(0)
      const card = (await order.boundingBox())!
      expect(card.x).toBeLessThanOrEqual(24)
      await order.scrollIntoViewIfNeeded()
      await shoot(page, 'step')
      await press(order.getByRole('button', { name: 'Next', exact: true }))
      await expect(order.getByText('Which colour is the checkout button?')).toBeVisible()
      await press(order.getByRole('button', { name: 'Back', exact: true }))
      await expect(order.getByText('Which migration runs first?')).toBeVisible()
      for (const button of await order.getByRole('button', { name: /^(Back|Next)$/ }).all()) {
        const box = (await button.boundingBox())!
        expect(box.height).toBeGreaterThanOrEqual(44)
        expect(box.x + box.width).toBeLessThanOrEqual(width)
      }
      await press(order.getByRole('button', { name: 'Back', exact: true }))
      await expect(order.getByText('3 to answer')).toBeVisible()

      await sheet.getByRole('button', { name: 'Open Memory' }).click()
      await expect(sheet).toBeHidden()
      await expect(page).toHaveURL(/page=memory/)
    })

    test('Needs you shows the recommendation on a card and in a decision', async ({ page, cloudfield }) => {
      const { url, planted } = await plantScreens(page, cloudfield)
      planted.list(['release', 'migration', 'copy'])
      await page.goto(`${url}&page=needs-you`)
      const migration = page.getByRole('group', { name: 'Checkout redesign: Which migration runs first?' })
      await expect(migration.getByRole('button', { name: 'Answer: Payments table first' }).getByText('Assistant’s pick')).toBeVisible()
      // The phone draws the list again once its other reads land; the picture waits for that.
      await page.waitForLoadState('networkidle')
      await expect(migration.getByText('Which migration runs first?')).toBeVisible()
      await shoot(page, 'cards')
      await page.goto(`${url}&page=needs-you&id=q-release`)
      await expect(page.getByText('Your Assistant recommends B')).toBeVisible()
      await expect(page.getByRole('radio', { name: 'B, Thursday' }).getByText('Assistant’s pick')).toBeVisible()
      await shoot(page, 'decision')
    })
  })
}
