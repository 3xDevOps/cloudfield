import { chmodSync, copyFileSync, mkdirSync } from 'node:fs'
import path from 'node:path'
import { buildACPMock, expect, test } from '../fixtures'
import { dockerReachable } from '../harness/server'
import { memberID } from '../harness/setup'
import { addressBar, appAddress, expectLive, launchBrowserFixture, showBrowser } from './fixture'

test.skip(!dockerReachable(), 'Real browser development requires a reachable Docker daemon')
test.use({ serverOptions: { args: ['--assistant-access', '--assistant-actions'], env: { AETHER_FAKE_ASSISTANT: '1' } }, colorScheme: 'dark' })

test('a person takes over while a navigate step of the Assistant loads, holds the browser once it loads, and the next step is refused', async ({ page, aether }) => {
  const fixture = await launchBrowserFixture(aether)
  try {
    // The scripted Assistant runs each `call` line of a prompt through the real bridge and tool socket.
    const assistantBin = path.join(aether.server.dataDir, 'assistant', await memberID(fixture.member), 'install', 'claude', 'node_modules', '.bin')
    mkdirSync(assistantBin, { recursive: true })
    copyFileSync(buildACPMock(), path.join(assistantBin, 'acp-mock'))
    chmodSync(path.join(assistantBin, 'acp-mock'), 0o755)

    await page.goto(`${fixture.member.url}&run=${fixture.runID}&assistant=1`)
    await showBrowser(page)
    await addressBar(page).fill(appAddress)
    await addressBar(page).press('Enter')
    await fixture.waitText('Viewport')
    await expectLive(page)
    expect((await fixture.currentPage()).url).toBe(`http://${appAddress}/`)

    const assistant = page.locator('#assistant')
    const steps = { run_id: fixture.runID, action: 'browser_steps', steps: [{ kind: 'navigate', url: `http://${appAddress}/slow` }, { kind: 'navigate', url: `http://${appAddress}/popup` }] }
    // Typing here moves focus out of the Browser, which gives the person's lease back.
    const prompt = assistant.getByPlaceholder('Ask Cloudfield')
    await prompt.fill(`call aether_session_drive ${JSON.stringify(steps)}`)
    await expect(page.getByRole('img', { name: 'You are driving', exact: true })).toHaveCount(0)
    await assistant.getByRole('button', { name: 'Send', exact: true }).click()
    const asked = assistant.getByRole('group', { name: /^Approve this action\?/ })
    await asked.getByRole('button', { name: 'Use the browser' }).click()

    const driver = page.getByText('The Assistant is driving', { exact: true })
    const takeOver = page.getByRole('button', { name: 'Take over', exact: true })
    // The tab reads the lease the approved card takes on its 1.5 s poll; the takeover must land within /slow's 6 s load.
    await expect(driver).toBeVisible({ timeout: 5000 })
    await expect(takeOver).toBeVisible()
    await takeOver.click()
    await expect(page.getByRole('button', { name: 'Taking over when the page finishes loading', exact: true })).toHaveAttribute('aria-disabled', 'true')
    await expect(page.getByRole('img', { name: 'You are driving', exact: true })).toBeVisible({ timeout: 15000 })
    await expect(driver).toHaveCount(0)
    await expect(assistant).toContainText('Stopped at step 2: you took over.', { timeout: 10000 })
    expect((await fixture.currentPage()).url).toBe(`http://${appAddress}/slow`)
  } finally {
    await fixture.stop()
  }
})
