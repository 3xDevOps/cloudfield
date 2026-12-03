// The phone's Lanes filters carry the Finished sessions switch, count it as a changed filter, and Reset turns it back on.

import { expect, test } from './mobile'
import { plantFinishedLanes } from './lanes-finished'

test('Filters has a Finished sessions switch: off counts one changed filter, Reset turns it back on', async ({ page, aether }) => {
  const { lane, familyKey, runKey, openLanes, tree } = await plantFinishedLanes(page, aether)
  await openLanes(true)
  await expect(lane(familyKey)).toBeVisible()
  await page.getByRole('button', { name: 'Filters', exact: true }).tap()
  const popover = page.getByRole('dialog', { name: 'Lane filters' })
  const showFinished = popover.getByRole('switch', { name: 'Finished sessions' })
  await expect(showFinished).toBeChecked()
  await expect(popover.getByRole('button', { name: 'Reset' })).toBeDisabled()

  await showFinished.tap()
  await expect(page.getByRole('button', { name: 'Filters, 1 changed' })).toBeVisible()
  await expect(lane('section:finished')).toHaveCount(0)
  await expect(tree.locator(`[data-key="${runKey('done-1')}"]`)).toHaveCount(0)

  await popover.getByRole('button', { name: 'Reset' }).tap()
  await expect(showFinished).toBeChecked()
  await expect(page.getByRole('button', { name: 'Filters', exact: true })).toBeVisible()
  await expect(lane('section:finished')).toBeVisible()
})
