// Lanes folds finished sessions into one summary row, and keeps what the person folds or switches. A finished lane
// shows Resume on its row.

import type { Locator, Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { deliverStatus, plantFinishedLanes } from './lanes-finished'

async function setUp(page: Page, cloudfield: Parameters<typeof plantFinishedLanes>[1]) {
  // Wide enough for every lane option to sit in the summary row rather than in Filters.
  await page.setViewportSize({ width: 1920, height: 1000 })
  const planted = await plantFinishedLanes(page, cloudfield)
  await planted.openLanes(false)
  await expect(planted.lane(planted.familyKey)).toBeVisible()
  const chevron = (lane: Locator) => lane.locator('[data-lane-chevron]').first().click()
  const grouping = async (to: 'By owner' | 'By status') => {
    await page.getByRole('combobox', { name: 'Group lanes by' }).click()
    await page.getByRole('option', { name: to }).click()
  }
  const showFinished = page.getByRole('switch', { name: 'Show finished' })
  return { ...planted, chevron, grouping, showFinished, finishedKey: `${planted.familyKey}:finished` }
}

test('a family folds its finished subsessions and each owner folds its finished sessions on open', async ({ page, cloudfield }) => {
  const { lane, runKey, familyKey, finishedKey, owners, grouping } = await setUp(page, cloudfield)
  await expect(lane(runKey('lead'))).toBeVisible()
  await expect(lane(familyKey)).toHaveAttribute('aria-expanded', 'true')
  await expect(lane(runKey('sub-work-1'))).toBeVisible()
  await expect(lane(runKey('sub-work-2'))).toBeVisible()
  await expect(lane(finishedKey)).toHaveAttribute('aria-expanded', 'false')
  await expect(lane(finishedKey)).toContainText('3 finished / 1 failed')
  for (const id of ['sub-done-1', 'sub-done-2', 'sub-done-3', 'sub-failed']) await expect(lane(runKey(id))).toHaveCount(0)
  await expect(lane('section:review')).toHaveAttribute('aria-expanded', 'true')
  await expect(lane('section:finished')).toHaveAttribute('aria-expanded', 'false')

  await grouping('By owner')
  for (const owner of [owners.alice, owners.bob]) {
    await expect(lane(`section:${owner}:finished`)).toHaveAttribute('aria-expanded', 'false')
  }
  await expect(lane(`section:${owners.alice}:finished`)).toContainText('3 finished')
  await expect(lane(`section:${owners.bob}:finished`)).toContainText('1 finished / 1 failed')
  for (const id of ['done-1', 'done-2', 'done-3', 'done-failed', 'done-5']) await expect(lane(runKey(id))).toHaveCount(0)
})

test('folds and the Show finished switch work, and survive a reload and a visit to the Board', async ({ page, cloudfield }) => {
  const { lane, runKey, familyKey, finishedKey, chevron, showFinished } = await setUp(page, cloudfield)
  const tab = (name: string) => page.getByRole('tab', { name }).click()
  const subDone = lane(runKey('sub-done-1'))

  await chevron(lane(finishedKey))
  await expect(lane(finishedKey)).toHaveAttribute('aria-expanded', 'true')
  await expect(subDone).toBeVisible()
  await expect(lane(runKey('sub-failed'))).toBeVisible()
  await chevron(lane(finishedKey))
  await expect(subDone).toHaveCount(0)

  await chevron(lane('section:review'))
  await expect(lane('section:review')).toHaveAttribute('aria-expanded', 'false')
  await expect(showFinished).toBeChecked()
  await showFinished.click()
  await expect(lane('section:finished')).toHaveCount(0)
  await expect(lane(finishedKey)).toHaveCount(0)
  await expect(lane(familyKey)).toBeVisible()
  await expect(lane(runKey('sub-work-1'))).toBeVisible()

  const kept = async () => {
    await expect(showFinished).not.toBeChecked()
    await expect(lane('section:review')).toHaveAttribute('aria-expanded', 'false')
    await expect(lane('section:finished')).toHaveCount(0)
    await expect(lane(finishedKey)).toHaveCount(0)
  }
  await page.reload()
  await tab('Lanes')
  await expect(lane(familyKey)).toBeVisible()
  await kept()
  await tab('Board')
  await tab('Lanes')
  await expect(lane(familyKey)).toBeVisible()
  await kept()

  await showFinished.click()
  await expect(lane(finishedKey)).toHaveAttribute('aria-expanded', 'false')
  await expect(lane('section:finished')).toBeVisible()
})

test('a session that needs you stays its own lane beside a folded finished row and in a folded owner section', async ({ page, cloudfield }) => {
  const { lane, runKey, finishedKey, owners, runs, grouping, chevron } = await setUp(page, cloudfield)
  await expect(lane(finishedKey)).toHaveAttribute('aria-expanded', 'false')
  await deliverStatus(page, runs, 'run-fin-sub-work-2', 'needs-attention')
  await expect(lane('section:needs-you')).toBeVisible()
  await expect(lane(runKey('sub-work-2'))).toBeVisible()
  await expect(lane(finishedKey)).toHaveAttribute('aria-expanded', 'false')
  await expect(lane(finishedKey)).toContainText('3 finished / 1 failed')

  await grouping('By owner')
  const section = lane(`section:${owners.alice}`)
  await chevron(section)
  await expect(section).toHaveAttribute('aria-expanded', 'false')
  await expect(lane(runKey('sub-work-1'))).toHaveCount(0)
  await deliverStatus(page, runs, 'run-fin-sub-work-1', 'needs-attention')
  await expect(lane(runKey('sub-work-1'))).toBeVisible()
  await expect(section).toHaveAttribute('aria-expanded', 'false')
  await expect(lane(runKey('done-1'))).toHaveCount(0)
})

test('a finished lane shows Resume without opening its card, and a lane that cannot resume shows none', async ({ page, cloudfield }) => {
  const { lane, runKey, chevron } = await setUp(page, cloudfield)
  const resumed: string[] = []
  await page.route('**/api/v1/run.resume', (route) => {
    resumed.push((route.request().postDataJSON() as { run_id: string }).run_id)
    return route.fulfill({ json: {} })
  })
  await chevron(lane('section:finished'))
  const resume = lane(runKey('done-1')).getByRole('button', { name: 'Resume', exact: true })
  await expect(resume).toBeVisible()
  for (const id of ['sub-work-1', 'review-1']) await expect(lane(runKey(id)).getByRole('button', { name: 'Resume', exact: true })).toHaveCount(0)
  await resume.click()
  await expect.poll(() => resumed).toEqual(['run-fin-done-1'])
  await expect(page.getByRole('dialog')).toHaveCount(0)
})
