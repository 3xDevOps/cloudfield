// The work strip below a carried session's header, at desktop width, against
// a real server and gateway; e2e/carry-strip.ts plants the session and its
// carried state. Each state's line, each button and what it sends, Let this
// one merge only while the tree may be let merge, a change made on another
// device answered as a conflict, and a refusal shown as the server says it.

import type { Page } from '@playwright/test'
import { expectOrdinaryText, lines, plantCarried, runID, strip } from './carry-strip'
import { expect, test } from './fixtures'

test.use({ colorScheme: 'dark' })

const overflowX = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)

test.beforeEach(async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
})

test('the strip says what the Assistant does on a carried session, with each button on the line', async ({ page, cloudfield }, testInfo) => {
  const { url, plant } = await plantCarried(page, cloudfield, { mode: 'confined', mark: 'carried', version: 1, liftable: true })
  await page.goto(url)
  const bar = strip(page)
  await expect(bar.getByText(lines.confined)).toBeVisible()
  await expect(bar.getByRole('button')).toHaveText(['Ask me first on this one', 'Let this one merge', 'Take over'])
  const line = (await bar.getByText(lines.confined).boundingBox())!
  const ask = (await bar.getByRole('button', { name: 'Ask me first on this one' }).boundingBox())!
  expect(Math.abs(line.y + line.height / 2 - (ask.y + ask.height / 2))).toBeLessThan(ask.height / 2)
  expect(await overflowX(page)).toBe(0)
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-confined-1280.png'), animations: 'disabled' })

  await bar.getByRole('button', { name: 'Ask me first on this one' }).click()
  await expect(bar.getByText(lines.askFirst)).toBeVisible()
  expect(plant.sent.at(-1)).toEqual({ method: 'assistant.carry.set', params: { run_id: runID, state: 'ask_first', expected_version: 1 } })
  await expect(bar.getByRole('button')).toHaveText(['Let it answer', 'Let this one merge', 'Take over'])
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-ask-first-1280.png'), animations: 'disabled' })

  await bar.getByRole('button', { name: 'Let it answer' }).click()
  await expect(bar.getByText(lines.confined)).toBeVisible()
  expect(plant.sent.at(-1)).toEqual({ method: 'assistant.carry.set', params: { run_id: runID, state: 'carried', expected_version: 2 } })

  await bar.getByRole('button', { name: 'Let this one merge' }).click()
  await expect(bar.getByText(lines.lifted)).toBeVisible()
  expect(plant.sent.at(-1)).toEqual({ method: 'carry.lift', params: { run_id: runID, expected_version: 3 } })
  await expect(bar.getByRole('button')).toHaveText(['Ask me first on this one', 'Stop merging', 'Take over'])
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-lifted-1280.png'), animations: 'disabled' })

  await bar.getByRole('button', { name: 'Stop merging' }).click()
  await expect(bar.getByText(lines.confined)).toBeVisible()
  expect(plant.sent.at(-1)).toEqual({ method: 'carry.lift.undo', params: { run_id: runID, expected_version: 4 } })
  await bar.getByRole('button', { name: 'Let this one merge' }).click()
  await expect(bar.getByText(lines.lifted)).toBeVisible()

  await bar.getByRole('button', { name: 'Take over' }).click()
  await expect(bar.getByText(lines.takenOver)).toBeVisible()
  expect(plant.sent.at(-1)).toEqual({ method: 'assistant.carry.set', params: { run_id: runID, state: 'taken_over', expected_version: 6 } })
  await expect(bar.getByRole('button')).toHaveText(['Carry it again'])
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-taken-over-1280.png'), animations: 'disabled' })

  await bar.getByRole('button', { name: 'Carry it again' }).click()
  await expect(bar.getByText(lines.lifted)).toBeVisible()
  expect(plant.sent.at(-1)).toEqual({ method: 'assistant.carry.set', params: { run_id: runID, state: 'carried', expected_version: 7 } })
})

test('a fallback session says why, and offers no Let this one merge', async ({ page, cloudfield }, testInfo) => {
  const { url } = await plantCarried(page, cloudfield, { mode: 'fallback', reason: 'a repository uses Git LFS', mark: 'carried', version: 1 },
    { mode: 'fallback', reason: 'a repository uses Git LFS' })
  await page.goto(url)
  const bar = strip(page)
  await expect(bar.getByText(`${lines.fallback} / a repository uses Git LFS`)).toBeVisible()
  await expect(bar.getByRole('button')).toHaveText(['Ask me first on this one', 'Take over'])
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-fallback-1280.png'), animations: 'disabled' })
})

test('a session started before setup is carried by Carry this one', async ({ page, cloudfield }, testInfo) => {
  const { url, plant } = await plantCarried(page, cloudfield, { mode: 'off', version: 0, pre_setup: true })
  await page.goto(url)
  const bar = strip(page)
  await expect(bar.getByText(lines.preSetup)).toBeVisible()
  await expect(bar.getByRole('button')).toHaveText(['Carry this one'])
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-pre-setup-1280.png'), animations: 'disabled' })

  await bar.getByRole('button', { name: 'Carry this one' }).click()
  await expect(bar.getByText(lines.fallback, { exact: false })).toBeVisible()
  expect(plant.sent.at(-1)).toEqual({ method: 'assistant.carry.adopt', params: { run_ids: [runID] } })
  await expect(bar.getByRole('button')).toHaveText(['Ask me first on this one', 'Take over'])

  plant.carry = { mode: 'off', version: 0, ordinary: true }
  await page.reload()
  await expect(bar.getByText(lines.ordinary)).toBeVisible()
  await expectOrdinaryText(bar)
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-ordinary-1280.png'), animations: 'disabled' })
})

test('a change another device made is answered as a conflict, and the strip then shows the tree as it is', async ({ page, cloudfield }) => {
  const { url, plant } = await plantCarried(page, cloudfield, { mode: 'confined', mark: 'carried', version: 1, liftable: true })
  await page.goto(url)
  const bar = strip(page)
  await expect(bar.getByText(lines.confined)).toBeVisible()
  plant.before = { ...plant.carry!, mark: 'ask_first', version: 2 }
  await bar.getByRole('button', { name: 'Take over' }).click()
  await expect(bar.getByRole('alert')).toHaveText('Could not take over: assistant.carry.set: changed on another device: it is now ask me first on this one')
  expect(plant.sent.at(-1)).toEqual({ method: 'assistant.carry.set', params: { run_id: runID, state: 'taken_over', expected_version: 1 } })
  await expect(bar.getByText(lines.askFirst)).toBeVisible()
  await expect(bar.getByRole('button')).toHaveText(['Let it answer', 'Let this one merge', 'Take over'])
})

test('a refusal is shown on the strip as the server says it', async ({ page, cloudfield }, testInfo) => {
  const { url, plant } = await plantCarried(page, cloudfield, { mode: 'confined', mark: 'carried', version: 1, liftable: true })
  await page.goto(url)
  const bar = strip(page)
  plant.refuse = { status: 503, code: -32004, message: 'carrying is not switched on on this server (assistant-carry-answers)' }
  await bar.getByRole('button', { name: 'Take over' }).click()
  await expect(bar.getByRole('alert')).toHaveText('Could not take over: assistant.carry.set: carrying is not switched on on this server (assistant-carry-answers)')
  await expect(bar.getByText(lines.confined)).toBeVisible()
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-refused-1280.png'), animations: 'disabled' })
})

test('a session with no carried state has no strip', async ({ page, cloudfield }) => {
  const { url } = await plantCarried(page, cloudfield, undefined)
  await page.goto(url)
  await expect(page.locator('[data-slot="pane-header"]').first()).toBeVisible()
  await expect(page.locator('[data-slot="work-strip"]')).toHaveCount(0)
})

test('the strip says a carried session\'s Assistant is paused, and counts the tree\'s subsessions', async ({ page, cloudfield }, testInfo) => {
  const { url, plant } = await plantCarried(page, cloudfield, { mode: 'confined', mark: 'carried', version: 1, liftable: true, subsessions: 2, paused: true, paused_by: ['own'] })
  await page.goto(url)
  const bar = strip(page)
  await expect(bar.getByText(`${lines.paused}: it answers nothing / cannot merge / with 2 subsessions / resume it with cloudfield grant resume`)).toBeVisible()
  const command = bar.getByRole('button', { name: 'Copy cloudfield grant resume' })
  expect((await command.boundingBox())!.height, 'the command on one line').toBeLessThan(28)
  await expect(bar.getByRole('button', { name: /^(?!Copy )/ })).toHaveText(['Ask me first on this one', 'Let this one merge', 'Take over'])
  expect(await overflowX(page)).toBe(0)
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-paused-1280.png'), animations: 'disabled' })

  plant.carry = { ...plant.carry!, paused: undefined, paused_by: undefined, subsessions: 1 }
  await page.reload()
  await expect(bar.getByText(`${lines.confined} / with 1 subsession`)).toBeVisible()
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-subsession-1280.png'), animations: 'disabled' })
})

test('a fallback session that runs unconfined says it runs with the owner\'s GitHub login', async ({ page, cloudfield }, testInfo) => {
  const { url } = await plantCarried(page, cloudfield,
    { mode: 'fallback', reason: 'a repository uses Git LFS', mark: 'carried', version: 1, unconfined: true },
    { mode: 'fallback', reason: 'a repository uses Git LFS' })
  await page.goto(url)
  const bar = strip(page)
  await expect(bar.getByText(`${lines.unconfined} / a repository uses Git LFS`)).toBeVisible()
  await expect(bar.getByText('cannot merge')).toHaveCount(0)
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-unconfined-1280.png'), animations: 'disabled' })
})

test('the strip names each Pause that holds and who resumes it', async ({ page, cloudfield }, testInfo) => {
  const { url, plant } = await plantCarried(page, cloudfield,
    { mode: 'confined', mark: 'carried', version: 1, liftable: true, paused: true, paused_by: ['workspace'], paused_workspace: 'shop' })
  await page.goto(url)
  const bar = strip(page)
  await expect(bar.getByText(`${lines.pausedWorkspace}: it answers nothing / cannot merge / a workspace admin resumes them with cloudfield grant resume --workspace shop`)).toBeVisible()
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-paused-workspace-1280.png'), animations: 'disabled' })

  plant.carry = { ...plant.carry!, paused_by: ['server'], paused_workspace: undefined }
  await page.reload()
  await expect(bar.getByText(`${lines.pausedServer}: it answers nothing / cannot merge / a super admin resumes them with cloudfield grant resume --server`)).toBeVisible()
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-paused-server-1280.png'), animations: 'disabled' })

  plant.carry = { ...plant.carry!, paused_by: ['own', 'workspace', 'server'], paused_workspace: 'shop' }
  await page.reload()
  await expect(bar.getByText(`${lines.paused}: it answers nothing / cannot merge`)).toBeVisible()
  const tops = []
  for (const [text, command] of [['Resume it with', 'cloudfield grant resume'], ['A workspace admin resumes them with', 'cloudfield grant resume --workspace shop'],
    ['A super admin resumes them with', 'cloudfield grant resume --server']]) {
    await expect(bar.getByText(`${text} ${command}`)).toBeVisible()
    tops.push((await bar.getByRole('button', { name: `Copy ${command}`, exact: true }).boundingBox())!.y)
  }
  expect(new Set(tops).size, 'one line per Pause').toBe(3)
  expect(await overflowX(page)).toBe(0)
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-strip-paused-all-1280.png'), animations: 'disabled' })
})
