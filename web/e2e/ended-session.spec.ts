// A session the server ended, listed in Needs you until it is opened,
// against a real server and gateway; e2e/ended-session.ts plants it, and a
// session of each ended status keeps its message box. Then a real session
// closed from its header: the page shows the end saving its work, then the
// closed session with Resume, which starts a new sandbox; a failed start
// shows its error with Retry and Close session, and Close session ends the
// session as it had ended; Resume and send then starts a new sandbox and
// hands the agent the message once it is up.

import { expect, test } from './fixtures'
import { endedReason, filledButtons, plantEnded } from './ended-session'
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

  await expect(card.getByRole('button', { name: 'Resume', exact: true })).toBeVisible()
  await expect(card.getByRole('button', { name: 'Open', exact: true })).toHaveCount(0)
  await card.getByRole('button', { name: 'Add retry to the nightly export job' }).click()
  const box = page.getByRole('region', { name: 'Finish' })
  const row = box.getByRole('button', { name: /^Interrupted / })
  await expect(row).toContainText('PR #412 open')
  await row.click()
  await expect(box.getByRole('link', { name: 'acme/shop#412' })).toBeVisible()
  await expect(box).toContainText('Commits on cloudfield/run-ended-1 are not merged into main')
  await expect(box.getByRole('button', { name: 'Resume', exact: true })).toBeEnabled()
  await expect(box.getByRole('button', { name: 'Archive' })).toBeEnabled()
  await expect(box.getByRole('button', { name: 'Pull branch' })).toBeEnabled()
  await expect(box).not.toContainText('refuses')

  await expect(sidebar).toHaveCount(0)
  await page.goBack()
  await expect(page.getByText('Nothing needs you')).toBeVisible()
})

for (const status of ['completed', 'merged', 'abandoned', 'failed', 'interrupted']) {
  test(`a session that ended ${status} keeps its message box, with Resume filled until the box holds a message and Resume and send then`, async ({ page, aether }) => {
    const { url, planted } = await plantEnded(page, aether, true, { status })
    await page.goto(`${url}&run=run-ended-1&view=session`)
    const header = page.locator('[data-slot="pane-header"]')
    const box = page.getByRole('textbox', { name: 'Message the agent' })
    await expect(header.getByRole('button', { name: 'Resume', exact: true })).toBeVisible()
    if (status === 'merged') {
      await expect(page.getByRole('main').getByRole('button', { name: 'Resume', exact: true })).toHaveCount(1)
      await expect(page.getByRole('region', { name: 'Needs you' })).toHaveCount(0)
    } else {
      await expect(page.getByRole('region', { name: 'Finish' }).getByRole('button', { name: 'Resume', exact: true })).toBeVisible()
    }
    await expect(box).toBeEditable()
    await expect(box).toHaveAccessibleDescription(/^This session has finished\. Resume starts a new sandbox on its branch;/)
    await expect(page.getByRole('main').getByRole('button', { name: 'Send', exact: true })).toBeDisabled()
    await expect(filledButtons(page)).toHaveText(['Resume'])

    await box.fill('carry on with the retry')
    await expect(filledButtons(page)).toHaveText(['Resume and send'])
    await expect(header.getByRole('button', { name: 'Resume', exact: true })).toBeVisible()
    expect(planted.resumes).toBe(0)
  })
}

test.describe('a session closed from its header', () => {
  test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')
  test.use({ colorScheme: 'dark' })

  test('shows its work being saved, then Resume beside the closed session, which starts a new sandbox with its steps, Close session after a failed start ends it as before, and Resume and send hands the agent a message', async ({ page, aether }, testInfo) => {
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
    await expect(filledButtons(page)).toHaveText(['Resume'])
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
    await expect(page.getByRole('region', { name: 'Finish' })).toContainText('Closed without merging')

    const release = await holdSetup(member, workspace, home)
    await page.getByRole('combobox', { name: 'Message the agent' }).fill('ping')
    await expect(filledButtons(page)).toHaveText(['Resume and send'])
    await page.getByRole('button', { name: 'Resume and send', exact: true }).click()
    const starting = callout('Starting sandbox…')
    const log = page.getByRole('log', { name: 'Chat' })
    await expect(starting).toBeVisible()
    await expect(log.getByText('Waits for the sandbox')).toBeVisible()
    expect((await read()).sandbox).toMatchObject({ state: 'starting', step: 'Starting sandbox' })
    await page.screenshot({ path: testInfo.outputPath('sandbox-starting-desktop.png'), animations: 'disabled' })
    release()
    await expect(log.getByText('pong', { exact: true })).toBeVisible({ timeout: 120_000 })
    await expect(starting).toBeHidden()
    await expect(log.getByText('Waits for the sandbox')).toHaveCount(0)
    expect((await read()).sandbox?.state).toBe('awake')
  })
})
