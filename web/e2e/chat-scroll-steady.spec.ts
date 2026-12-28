// Reaching or leaving the end of Chat must not resize its list. A list that
// grows while at its end is moved back by the browser, and the list answers
// each resize by scrolling to its end again, so anything that takes room
// only while the reader is away from the end, as a row for Jump to latest
// would, makes the thread shake under the wheel.

import { chatFrames, recordChat } from './chat-frames'
import { expect, test } from './fixtures'
import { composerCoverageProblems } from './layout-scan'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('wheeling to the end of a working session leaves Chat still', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  await cloudfield.installACPMock(alice, await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id, harness: 'mock', mode: 'acp', task: 'Fill a thread',
  })
  await page.goto(`${alice.url}&run=${run.id}`)
  const log = page.getByRole('log', { name: 'Chat' })
  await expect(log.getByText('pong').first()).toBeVisible({ timeout: 60_000 })
  const interrupt = page.getByRole('button', { name: 'Interrupt the agent' })
  await expect(interrupt).toBeHidden()
  // A reply several wheel ticks tall, in a turn that stays open and adds nothing more.
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  await box.fill('run for n in $(seq 1 40); do echo "paragraph $n"; echo; done; sleep 600')
  await box.press('Enter')
  await expect(log.getByText('paragraph 40', { exact: true })).toBeVisible()
  await expect(interrupt).toBeVisible()

  const jump = page.getByRole('button', { name: 'Jump to latest' })
  await log.hover()
  await recordChat(page)
  for (let tick = 0; tick < 4; tick++) await page.mouse.wheel(0, -100)
  await expect(jump).toBeVisible()
  // Rows the wheel brought in are measured over the next frames.
  await page.waitForTimeout(300)
  expect(await composerCoverageProblems(page)).toEqual([])
  const away = (await chatFrames(page)).length
  for (let tick = 0; tick < 8; tick++) {
    await page.mouse.wheel(0, 100)
    await page.waitForTimeout(40)
  }
  await expect(jump).toBeHidden()
  // Longer than a scroll counts as the reader's own, and than the list keeps a scroll of its own alive.
  await page.waitForTimeout(1000)

  const frames = await chatFrames(page)
  expect([...new Set(frames.map((frame) => frame.box))], 'the list keeps its height as Jump to latest comes and goes').toHaveLength(1)
  const tops = frames.slice(away).map((frame) => frame.top)
  expect(tops.filter((top, n) => n > 0 && top < tops[n - 1]), 'the list never moves back on the way to the end').toEqual([])
  const last = frames.at(-1)!
  expect(last.height - last.top - last.box, 'the list rests at its end').toBeLessThanOrEqual(1)

  await log.hover()
  await page.mouse.wheel(0, -500)
  await expect(jump).toBeVisible()
  const covered = log.getByText('paragraph 30', { exact: true })
  await covered.evaluate((node) => {
    const log = node.closest('[role="log"]')!
    const previous = node.previousElementSibling as HTMLElement
    previous.tabIndex = 0
    node.tabIndex = 0
    previous.focus({ preventScroll: true })
    log.scrollTop += node.getBoundingClientRect().bottom - log.getBoundingClientRect().bottom + 20
  })
  await page.keyboard.press('Tab')
  await expect(covered).toBeFocused()
  await expect.poll(() => covered.evaluate((node) => {
    const log = node.closest('[role="log"]')!
    return node.getBoundingClientRect().bottom <= log.getBoundingClientRect().bottom - parseFloat(getComputedStyle(log).scrollPaddingBottom) + 1
  })).toBe(true)
})
