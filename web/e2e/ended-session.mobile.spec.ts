// A session the server ended on a phone, against a real server and gateway;
// e2e/ended-session.ts plants it. The phone counts and lists what the
// server's attention.list says, so the count clears when opening the
// session makes the list read again. Then a real session that kept nothing
// of its sandbox: Resume in the phone header, a failed start with Retry and
// Close session in reach, and Retry through the start's step to an answer.

import { endedReason, plantEnded } from './ended-session'
import { dockerReachable } from './harness/server'
import { expect, test } from './mobile'
import { closedSession, failSetup, holdSetup, noRetention } from './new-sandbox'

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
  await card.getByRole('button', { name: 'Open' }).tap()
  await expect(page.getByRole('region', { name: 'Finish' })).toContainText('Interrupted')
  await expect.poll(() => planted.readsAfterSeen).toBeGreaterThan(0)

  await page.goBack()
  await expect(tabs.getByRole('button', { name: 'Needs you', exact: true })).toBeVisible()
  await expect(page.getByText('Nothing needs you')).toBeVisible()
})

test.describe('a session that kept no sandbox', () => {
  test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')
  test.use({ colorScheme: 'dark', serverOptions: { args: noRetention } })

  test('resumes from the phone header, and Retry after a failed start goes through its step to an answer', async ({ page, aether }, testInfo) => {
    const { member, workspace, home, read } = await closedSession(page, aether)
    const callout = (text: string) => page.locator('[data-slot="callout"]').filter({ hasText: text, visible: true })

    await failSetup(member, workspace)
    await page.locator('[data-slot="pane-header"]').getByRole('button', { name: 'Resume', exact: true }).tap()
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
