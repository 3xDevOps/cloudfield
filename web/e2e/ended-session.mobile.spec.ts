// A session the server ended on a phone, against a real server and gateway;
// e2e/ended-session.ts plants it. The phone counts and lists what the
// server's attention.list says, so the count clears when opening the
// session makes the list read again, and a session of each ended status
// keeps its message box. Then a real session closed from the phone header:
// the end saving its work, then Resume in reach beside the closed session,
// a failed start with Retry and Close session in reach, and Retry through
// the start's step to an answer.

import { endedReason, filledButtons, plantEnded } from './ended-session'
import { dockerReachable } from './harness/server'
import { holdEnd } from './held-end'
import { expect, test } from './mobile'
import { answeredSession, failSetup, holdSetup } from './new-sandbox'

test('a session the server ended is counted and listed on a phone until opened', async ({ page, aether }) => {
  const { url, planted } = await plantEnded(page, aether, false)
  await page.goto(url)
  const tabs = page.getByRole('navigation', { name: 'Main navigation' })
  await expect(tabs.getByRole('button', { name: 'Needs you, 1' })).toBeVisible()

  await tabs.getByRole('button', { name: 'Sessions' }).tap()
  const row = page.getByRole('main').getByRole('button', { name: /^Interrupted · Add retry to the nightly export job · Ended by a server restart with unmerged work/ })
  await expect(row).toBeVisible()

  await tabs.getByRole('button', { name: /^Needs you/ }).tap()
  const card = page.getByRole('list', { name: 'Needs you' }).getByRole('listitem').filter({ hasText: endedReason })
  await expect(card.getByRole('button', { name: 'Resume', exact: true })).toBeInViewport()
  await expect(card.getByRole('button', { name: 'Open', exact: true })).toHaveCount(0)
  await card.getByRole('button', { name: 'Add retry to the nightly export job' }).tap()
  await expect(page.getByRole('region', { name: 'Finish' })).toContainText('Interrupted')
  await expect.poll(() => planted.readsAfterSeen).toBeGreaterThan(0)

  await page.goBack()
  await expect(tabs.getByRole('button', { name: 'Needs you', exact: true })).toBeVisible()
  await expect(page.getByText('Nothing needs you')).toBeVisible()
})

for (const status of ['completed', 'merged', 'abandoned', 'failed', 'interrupted']) {
  test(`a session that ended ${status} keeps its message box on a phone, with Resume in reach and one filled button`, async ({ page, aether }) => {
    const { url } = await plantEnded(page, aether, true, { status })
    await page.goto(`${url}&run=run-ended-1&view=session`)
    const box = page.getByRole('textbox', { name: 'Message the agent' })
    await expect(page.locator('[data-slot="pane-header"]').getByRole('button', { name: 'Resume', exact: true })).toBeInViewport()
    if (status === 'merged') await expect(page.getByRole('main').getByRole('button', { name: 'Resume', exact: true })).toHaveCount(1)
    else await expect(page.getByRole('region', { name: 'Finish' }).getByRole('button', { name: 'Resume', exact: true })).toBeInViewport()
    await expect(box).toBeInViewport()
    await expect(box).toBeEditable()
    await expect(page.getByRole('main').getByRole('button', { name: 'Send', exact: true })).toBeDisabled()
    await expect(filledButtons(page)).toHaveText(['Resume'])
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)

    await box.fill('carry on with the retry')
    await expect(filledButtons(page)).toHaveText(['Resume and send'])
  })
}

test('a merged session keeps one pair of checkout actions in reach across many repositories', async ({ page, aether }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const refusals = Array.from({ length: 8 }, (_, index) => ({
    branch: `cloudfield/${'nightly-export-'.repeat(6)}${index}`, outcome: 'checkout-kept', kept: true,
    error: `the check for work a commit cannot carry did not run: ${'x'.repeat(500)}-${index}`,
  }))
  const { url } = await plantEnded(page, aether, true, { status: 'merged', finish_unopened: false, publish_refusals: refusals })
  await page.goto(`${url}&run=run-ended-1&view=session`)
  const details = page.getByRole('button', { name: /Checkout kept.*8 repositories/ })
  const resume = page.getByRole('button', { name: 'Resume', exact: true })
  await expect(details).toBeVisible()
  const row = (await details.boundingBox())!
  const action = (await page.getByRole('button', { name: 'Discard…', exact: true }).boundingBox())!
  expect(action.y).toBeLessThan(row.y + row.height)
  expect(action.x).toBeGreaterThanOrEqual(row.x + row.width)
  await expect(resume).toBeInViewport()
  await expect(page.getByRole('button', { name: 'Discard…', exact: true })).toBeInViewport()
  await expect(filledButtons(page)).toHaveText(['Resume'])
  await details.tap()
  await expect(page.getByRole('button', { name: 'Copy error' })).toHaveCount(refusals.length)
  await expect(page.getByRole('textbox', { name: 'Message the agent' })).toBeInViewport()
  const box = page.getByRole('status').filter({ hasText: 'Checkout kept' })
  expect(await box.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0)
  await details.tap()
  await expect(page.getByRole('button', { name: 'Copy error' })).toHaveCount(0)
})

test('the header Resume of an ended session keeps the bar’s padding above and below it at 390px, and a 44px touch target', async ({ page, aether }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { url } = await plantEnded(page, aether, true, { status: 'abandoned' })
  await page.goto(`${url}&run=run-ended-1&view=session`)
  const header = page.locator('[data-slot="pane-header"]')
  const resume = header.getByRole('button', { name: 'Resume', exact: true })
  await expect(resume).toBeInViewport()
  const bar = (await header.boundingBox())!
  const drawn = (await resume.boundingBox())!
  expect(drawn.y - bar.y).toBeGreaterThanOrEqual(6)
  expect(bar.y + bar.height - (drawn.y + drawn.height)).toBeGreaterThanOrEqual(6)
  const target = await resume.evaluate((button) => Number.parseFloat(getComputedStyle(button, '::after').height))
  expect(target).toBe(44)
})

test.describe('a session closed from the phone header', () => {
  test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')
  test.use({ colorScheme: 'dark' })

  test('shows its work being saved, then Resume in reach beside the closed session, and Retry after a failed start goes through its step to an answer', async ({ page, aether }, testInfo) => {
    const releaseEnd = await holdEnd(page)
    const { member, workspace, home, read } = await answeredSession(page, aether)
    const header = page.locator('[data-slot="pane-header"]')
    const resume = header.getByRole('button', { name: 'Resume', exact: true })
    const callout = (text: string) => page.locator('[data-slot="callout"]').filter({ hasText: text, visible: true })

    await header.getByRole('button', { name: /^More(,|$)/ }).tap()
    await page.getByRole('menuitem', { name: 'Close session…', exact: true }).tap()
    await page.getByRole('dialog', { name: 'Close this session?' }).getByRole('button', { name: 'Close as abandoned', exact: true }).tap()
    await expect(callout('Closing… Saving work to ')).toBeInViewport()
    await expect(callout('Closing… Saving work to ')).toContainText('Resume comes back when Cloudfield is done.')
    await expect(header.getByRole('status')).toHaveText('Closing')
    await page.screenshot({ path: testInfo.outputPath('session-closing-phone.png'), animations: 'disabled' })

    releaseEnd()
    await expect(callout('Closing…')).toHaveCount(0, { timeout: 60_000 })
    await expect(page.getByRole('region', { name: 'Finish' })).toContainText('Closed without merging')
    await expect(resume).toBeInViewport()
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
    await page.screenshot({ path: testInfo.outputPath('session-closed-phone.png'), animations: 'disabled' })
    const ended = await read()
    expect([ended.status, ended.sandbox?.state]).toEqual(['abandoned', 'none'])

    await failSetup(member, workspace)
    await resume.tap()
    const failed = callout('Sandbox did not start')
    await expect(failed).toContainText('setup script exited 3', { timeout: 60_000 })
    await expect(failed.getByRole('button', { name: 'Retry', exact: true })).toBeInViewport()
    await expect(failed.getByRole('button', { name: 'Close session', exact: true })).toBeInViewport()
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
    await page.screenshot({ path: testInfo.outputPath('sandbox-did-not-start-phone.png'), animations: 'disabled' })

    const release = await holdSetup(member, workspace, home)
    await failed.getByRole('button', { name: 'Retry', exact: true }).tap()
    const starting = callout('Starting sandbox…')
    await expect(starting).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath('sandbox-starting-phone.png'), animations: 'disabled' })
    release()
    await expect(starting).toBeHidden({ timeout: 120_000 })
    await expect.poll(async () => (await read()).sandbox?.state, { timeout: 60_000 }).toBe('awake')
    expect((await read()).status).toBe('needs-attention')

    await page.getByRole('combobox', { name: 'Message the agent' }).fill('ping')
    await page.getByRole('button', { name: 'Send', exact: true }).tap()
    await expect(page.getByRole('log', { name: 'Chat' }).getByText('pong', { exact: true })).toBeVisible({ timeout: 60_000 })
  })
})
