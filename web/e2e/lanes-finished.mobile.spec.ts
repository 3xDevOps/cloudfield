// The phone's Lanes filters carry the Finished sessions switch, count it as a changed filter, and Reset turns it back on.
// A finished lane shows Resume on its row.

import { expect, test } from './mobile'
import { plantFinishedLanes } from './lanes-finished'

test('Filters has a Finished sessions switch: off counts one changed filter, Reset turns it back on', async ({ page, cloudfield }) => {
  const { lane, familyKey, runKey, openLanes, tree } = await plantFinishedLanes(page, cloudfield)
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

test('a finished lane shows Resume on its row on a phone', async ({ page, cloudfield }) => {
  const { lane, runKey, openLanes } = await plantFinishedLanes(page, cloudfield)
  const resumed: string[] = []
  await page.route('**/api/v1/run.resume', (route) => {
    resumed.push((route.request().postDataJSON() as { run_id: string }).run_id)
    return route.fulfill({ json: {} })
  })
  await openLanes(true)
  await expect(lane('section:finished')).toHaveAttribute('aria-expanded', 'false')
  await lane('section:finished').locator('[data-lane-chevron]').first().tap()
  const resume = lane(runKey('done-1')).getByRole('button', { name: 'Resume', exact: true })
  await expect(resume).toBeVisible()
  await resume.tap()
  await expect.poll(() => resumed).toEqual(['run-fin-done-1'])
})
