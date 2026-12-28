import { chmodSync, copyFileSync, mkdirSync } from 'node:fs'
import path from 'node:path'
import type { Locator } from '@playwright/test'
import { buildACPMock, expect, test } from '../fixtures'
import { dockerReachable } from '../harness/server'
import { memberID } from '../harness/setup'
import { addressBar, appAddress, expectLive, launchBrowserFixture, showBrowser } from './fixture'

test.skip(!dockerReachable(), 'Real browser development requires a reachable Docker daemon')
test.use({ serverOptions: { args: ['--assistant-access', '--assistant-actions'], env: { CLOUDFIELD_FAKE_ASSISTANT: '1' } }, colorScheme: 'dark' })

/** The element is whole on screen with its words uncut, and a button is a touch target. */
async function whole(control: Locator, width: number) {
  const box = (await control.boundingBox())!
  if (await control.evaluate((el) => el instanceof HTMLButtonElement)) expect(box.height).toBeGreaterThanOrEqual(44)
  expect(box.x).toBeGreaterThanOrEqual(0)
  expect(box.x + box.width).toBeLessThanOrEqual(width)
  expect(await control.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true)
  return box
}

for (const width of [390, 360]) {
  test.describe(`at ${width} px`, () => {
    test.use({ viewport: { width, height: 844 } })

    test('the Browser tab offers Stop steps beside a takeover waiting for the page; Stop steps ends the batch and the takeover lands', async ({ page, cloudfield }, testInfo) => {
      const fixture = await launchBrowserFixture(cloudfield)
      try {
        const assistantBin = path.join(cloudfield.server.dataDir, 'assistant', await memberID(fixture.member), 'install', 'claude', 'node_modules', '.bin')
        mkdirSync(assistantBin, { recursive: true })
        copyFileSync(buildACPMock(), path.join(assistantBin, 'acp-mock'))
        chmodSync(path.join(assistantBin, 'acp-mock'), 0o755)

        await page.goto(`${fixture.member.url}&run=${fixture.runID}`)
        await showBrowser(page)
        await addressBar(page).fill(appAddress)
        await addressBar(page).press('Enter')
        await fixture.waitText('Viewport')
        await expectLive(page)

        await page.goto(`${fixture.member.url}&run=${fixture.runID}&assistant=1`)
        const sheet = page.getByRole('dialog', { name: 'Assistant' })
        const steps = { run_id: fixture.runID, action: 'browser_steps', steps: [{ kind: 'navigate', url: `http://${appAddress}/slow` }, { kind: 'navigate', url: `http://${appAddress}/popup` }] }
        await sheet.getByPlaceholder('Ask Cloudfield').fill(`call cloudfield_session_drive ${JSON.stringify(steps)}`)
        await sheet.getByRole('button', { name: 'Send', exact: true }).tap()
        await sheet.getByRole('button', { name: 'Use the browser' }).tap()
        await sheet.getByRole('button', { name: 'Close assistant' }).tap()
        await expect(sheet).toBeHidden()
        await showBrowser(page)

        // The Assistant panel is closed: the tab reads the card from the Assistant's status alone. /slow
        // loads until the spec releases it, which it never does, so step 1's page still loads at Stop steps.
        await expect(page.getByText('The Assistant is driving', { exact: true })).toBeVisible()
        await page.getByRole('button', { name: 'Take control', exact: true }).tap()
        const waiting = page.getByRole('button', { name: 'Taking control when the page finishes loading', exact: true })
        const stop = page.getByRole('button', { name: 'Stop steps', exact: true })
        await expect(waiting).toBeVisible()
        await expect(stop).toBeVisible()
        // The driver line reads in full on its own row above the controls.
        const driver = page.getByText('The Assistant is driving', { exact: true })
        const boxes = [await whole(driver, width), await whole(waiting, width), await whole(stop, width)]
        expect(boxes[0]!.y + boxes[0]!.height).toBeLessThanOrEqual(Math.min(boxes[1]!.y, boxes[2]!.y))
        await testInfo.attach(`banner at ${width}`, { body: await page.screenshot(), contentType: 'image/png' })
        await testInfo.attach(`boxes at ${width}`, { body: JSON.stringify(boxes), contentType: 'application/json' })

        await stop.tap()
        // The waiting takeover lands on the page the steps let go of, and Stop's words leave with the card.
        await expect(page.getByRole('img', { name: 'You are driving', exact: true })).toBeVisible({ timeout: 15000 })
        await expect(page.getByText('Stopping before the next step.', { exact: true })).toHaveCount(0)
        await expect(page.locator('[data-browser]').getByRole('alert')).toHaveCount(0)
        await page.goto(`${fixture.member.url}&run=${fixture.runID}&assistant=1`)
        // The first step's page stops loading when the steps end, so the page stays where it was.
        await expect(sheet).toContainText('Stopped at step 1: you pressed Stop steps.')
        expect((await fixture.currentPage()).url).toBe(`http://${appAddress}/`)
      } finally {
        await fixture.stop()
      }
    })
  })
}
