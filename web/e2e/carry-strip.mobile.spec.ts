// The work strip below a carried session's header on a phone, against a
// real server and gateway; e2e/carry-strip.ts plants the session and its
// carried state. At 360 and 430 pixels the line comes first and the buttons
// on a row below it, in reach and outside any menu, and a tap changes the
// tree's mark.

import { expectOrdinaryText, lines, plantCarried, runID, strip } from './carry-strip'
import { expect, test } from './mobile'

test.use({ colorScheme: 'dark' })

for (const width of [360, 430]) {
  test(`the strip stacks its buttons full width below its line at ${width}px, and a tap changes the mark`, async ({ page, cloudfield }, testInfo) => {
    await page.setViewportSize({ width, height: 844 })
    const { url, plant } = await plantCarried(page, cloudfield, { mode: 'confined', mark: 'carried', version: 1, liftable: true })
    await page.goto(url)
    const bar = strip(page)
    await expect(bar.getByText(lines.confined)).toBeVisible()
    const buttons = bar.getByRole('button')
    await expect(buttons).toHaveText(['Ask me first on this one', 'Let this one merge', 'Take over'])
    const line = (await bar.getByText(lines.confined).boundingBox())!
    let above = line.y + line.height
    for (const button of await buttons.all()) {
      await expect(button).toBeInViewport()
      const box = (await button.boundingBox())!
      expect(box.y).toBeGreaterThanOrEqual(above)
      expect(box.width).toBeGreaterThan(width - 40)
      above = box.y + box.height
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
    await page.screenshot({ path: testInfo.outputPath(`carry-strip-confined-${width}.png`), animations: 'disabled' })

    await bar.getByRole('button', { name: 'Take over' }).tap()
    await expect(bar.getByText(lines.takenOver)).toBeVisible()
    expect(plant.sent.at(-1)).toEqual({ method: 'assistant.carry.set', params: { run_id: runID, state: 'taken_over', expected_version: 1 } })
    await expect(buttons).toHaveText(['Carry it again'])
    await page.screenshot({ path: testInfo.outputPath(`carry-strip-taken-over-${width}.png`), animations: 'disabled' })
  })
}

for (const width of [360, 430]) {
  test(`the phone strip says a carried session's Assistant is paused, with the tree's subsessions, at ${width}px`, async ({ page, cloudfield }, testInfo) => {
    await page.setViewportSize({ width, height: 844 })
    const { url } = await plantCarried(page, cloudfield, { mode: 'confined', mark: 'carried', version: 1, liftable: true, subsessions: 2, paused: true, paused_by: ['own'] })
    await page.goto(url)
    const bar = strip(page)
    await expect(bar.getByText(`${lines.paused}: it answers nothing / cannot merge / with 2 subsessions`)).toBeVisible()
    await expect(bar.getByText('Resume it with cloudfield grant resume')).toBeVisible()
    for (const button of await bar.getByRole('button').all()) await expect(button).toBeInViewport()
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
    await page.screenshot({ path: testInfo.outputPath(`carry-strip-paused-${width}.png`), animations: 'disabled' })
  })
}

for (const width of [360, 430]) {
  test(`the phone strip names each Pause that holds, each command on its own line, and an unconfined session's login, at ${width}px`, async ({ page, cloudfield }, testInfo) => {
    await page.setViewportSize({ width, height: 844 })
    const { url, plant } = await plantCarried(page, cloudfield,
      { mode: 'confined', mark: 'carried', version: 1, liftable: true, paused: true, paused_by: ['own', 'workspace', 'server'], paused_workspace: 'shop' })
    await page.goto(url)
    const bar = strip(page)
    await expect(bar.getByText(`${lines.paused}: it answers nothing / cannot merge`)).toBeVisible()
    for (const text of ['Resume it with cloudfield grant resume', 'A workspace admin resumes them with cloudfield grant resume --workspace shop',
      'A super admin resumes them with cloudfield grant resume --server']) {
      await expect(bar.getByText(text)).toBeVisible()
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
    await page.screenshot({ path: testInfo.outputPath(`carry-strip-paused-all-${width}.png`), animations: 'disabled' })

    plant.carry = { ...plant.carry!, paused_by: ['workspace'] }
    await page.reload()
    await expect(bar.getByText(`${lines.pausedWorkspace}: it answers nothing / cannot merge`)).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath(`carry-strip-paused-workspace-${width}.png`), animations: 'disabled' })

    plant.carry = { ...plant.carry!, paused_by: ['server'], paused_workspace: undefined }
    await page.reload()
    await expect(bar.getByText(`${lines.pausedServer}: it answers nothing / cannot merge`)).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath(`carry-strip-paused-server-${width}.png`), animations: 'disabled' })

    plant.carry = { mode: 'fallback', reason: 'a repository uses Git LFS', mark: 'carried', version: 1, unconfined: true }
    await page.reload()
    await expect(bar.getByText(`${lines.unconfined} / a repository uses Git LFS`)).toBeVisible()
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
    await page.screenshot({ path: testInfo.outputPath(`carry-strip-unconfined-${width}.png`), animations: 'disabled' })

    plant.carry = { mode: 'off', version: 0, ordinary: true }
    await page.reload()
    await expect(bar.getByText(lines.ordinary)).toBeVisible()
    await expectOrdinaryText(bar)
    await page.screenshot({ path: testInfo.outputPath(`carry-strip-ordinary-${width}.png`), animations: 'disabled' })
  })
}

test('a refusal is shown on the phone strip as the server says it', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 360, height: 844 })
  const { url, plant } = await plantCarried(page, cloudfield, { mode: 'off', version: 0, pre_setup: true })
  await page.goto(url)
  const bar = strip(page)
  await expect(bar.getByText(lines.preSetup)).toBeVisible()
  plant.refuse = { status: 400, code: -32602, message: `assistant.carry.adopt: session ${runID} is not a live session of yours that nobody carries` }
  await bar.getByRole('button', { name: 'Carry this one' }).tap()
  await expect(bar.getByRole('alert')).toHaveText(`Could not carry this one: assistant.carry.adopt: session ${runID} is not a live session of yours that nobody carries`)
  await expect(bar.getByRole('alert')).toBeInViewport()
})
