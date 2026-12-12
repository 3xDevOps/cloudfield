// A session the server ended, listed in Needs you until it is opened,
// against a real server and gateway; e2e/ended-session.ts plants it. Then a
// real session closed from its header: the page shows the end saving its
// work, then the closed session with Resume, which starts a new sandbox; a
// failed start shows its error with Retry and Close session, and Close
// session ends the session as it had ended.

import { expect, test } from './fixtures'
import { endedReason, plantEnded } from './ended-session'
import { dockerReachable } from './harness/server'
import { holdEnd } from './held-end'
import { answeredSession, failSetup, holdSetup, setupRefusal } from './new-sandbox'

test('a session the server ended asks to be opened, shows its unmerged work, and clears once opened', async ({ page, aether }) => {
  const { url } = await plantEnded(page, aether)
  await page.goto(`${url}&page=needs-you`)

  const card = page.getByRole('list', { name: 'Needs you' }).getByRole('listitem').filter({ hasText: 'Add retry to the nightly export job' })
  await expect(card).toContainText(endedReason)
  const sidebar = page.getByRole('button', { name: /^Interrupted · Add retry to the nightly export job · Ended by a server restart with unmerged work on cloudfield\/run-ended-1/ })
  await expect(sidebar).toBeVisible()

  await card.getByRole('button', { name: 'Open' }).click()
  const box = page.getByRole('region', { name: 'Finish' })
  const row = box.getByRole('button', { name: /^Interrupted / })
  await expect(row).toContainText('PR #412 open')
  await row.click()
  await expect(box.getByRole('link', { name: 'acme/shop#412' })).toBeVisible()
  await expect(box).toContainText('Commits on cloudfield/run-ended-1 are not merged into main')
  await expect(box.getByRole('button', { name: 'Archive' })).toBeEnabled()
  await expect(box.getByRole('button', { name: 'Pull branch' })).toBeEnabled()
  await expect(box).not.toContainText('refuses')

  await expect(sidebar).toHaveCount(0)
  await page.goBack()
  await expect(page.getByText('Nothing needs you')).toBeVisible()
})

test.describe('a session closed from its header', () => {
  test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')
  test.use({ colorScheme: 'dark' })

  test('shows its work being saved, then Resume beside the closed session, which starts a new sandbox with its steps, and Close session after a failed start ends it as before', async ({ page, aether }, testInfo) => {
    await page.setViewportSize({ width: 1440, height: 900 })
    const releaseEnd = await holdEnd(page)
    const { member, workspace, home, read } = await answeredSession(page, aether)
    const header = page.locator('[data-slot="pane-header"]')
    const resume = header.getByRole('button', { name: 'Resume', exact: true })
    const callout = (text: string) => page.locator('[data-slot="callout"]').filter({ hasText: text, visible: true })

    await header.getByRole('button', { name: /^More(,|$)/ }).click()
    await page.getByRole('menuitem', { name: 'Close session…', exact: true }).click()
    await page.getByRole('dialog', { name: 'Close this session?' }).getByRole('button', { name: 'Close as abandoned', exact: true }).click()
    await expect(callout('Closing… Saving work to ')).toContainText('Resume comes back when Cloudfield is done.')
    await expect(page.getByRole('status').filter({ hasText: /^Closing$/ })).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath('session-closing-desktop.png'), animations: 'disabled' })

    releaseEnd()
    await expect(callout('Closing…')).toHaveCount(0, { timeout: 60_000 })
    await expect(page.getByRole('region', { name: 'Finish' })).toContainText('Closed without merging')
    await expect(resume).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath('session-closed-desktop.png'), animations: 'disabled' })
    const ended = await read()
    expect([ended.status, ended.sandbox?.state]).toEqual(['abandoned', 'none'])

    await failSetup(member, workspace)
    await resume.click()
    const failed = callout('Sandbox did not start')
    await expect(failed).toContainText('setup script exited 3', { timeout: 60_000 })
    await expect(failed).not.toContainText(setupRefusal)
    await expect(failed.getByRole('button', { name: 'Retry', exact: true })).toBeVisible()
    expect((await read()).status).toBe('needs-attention')
    await page.screenshot({ path: testInfo.outputPath('sandbox-did-not-start-desktop.png'), animations: 'disabled' })

    await failed.getByRole('button', { name: 'Close session', exact: true }).click()
    await expect.poll(async () => {
      const closed = await read()
      return [closed.status, closed.finished_at]
    }).toEqual([ended.status, ended.finished_at])

    const release = await holdSetup(member, workspace, home)
    await resume.click()
    const starting = callout('Starting sandbox…')
    await expect(starting).toBeVisible()
    expect((await read()).sandbox).toMatchObject({ state: 'starting', step: 'Starting sandbox' })
    await page.screenshot({ path: testInfo.outputPath('sandbox-starting-desktop.png'), animations: 'disabled' })
    release()
    await expect(starting).toBeHidden({ timeout: 120_000 })
    await expect.poll(async () => (await read()).sandbox?.state, { timeout: 60_000 }).toBe('awake')
    expect((await read()).status).toBe('needs-attention')

    const box = page.getByRole('combobox', { name: 'Message the agent' })
    await box.fill('ping')
    await box.press('Enter')
    await expect(page.getByRole('log', { name: 'Chat' }).getByText('pong', { exact: true })).toBeVisible({ timeout: 60_000 })
  })
})
