// /btw against a real server, including the Assistant setup failure on a fresh server.

import { unlinkSync } from 'node:fs'
import path from 'node:path'
import { expect, launchSideSession, test } from './fixtures'
import { dockerReachable } from './harness/server'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

for (const harness of ['claude', 'omp', 'pi'] as const) {
  test(`/btw answers in ${harness} while the turn runs and keeps past questions`, async ({ page, cloudfield }) => {
    await page.setViewportSize({ width: 1440, height: 900 })
    const session = await launchSideSession(cloudfield, harness, 'acp')
    await page.goto(session.url)
    const log = page.getByRole('log', { name: 'Chat' })
    const box = page.getByRole('combobox', { name: 'Message the agent' })
    // Wait for a stored conversation before asking about it.
    await expect(log.getByText(/^Finished/).first()).toBeVisible({ timeout: 60_000 })
    // Enhanced Claude can keep working with just the adapter's bundled CLI.
    if (harness === 'claude') unlinkSync(path.join(session.home, '.local', 'bin', 'claude'))

    await box.fill('wait')
    await box.press('Enter')
    const interrupt = page.getByRole('button', { name: 'Interrupt the agent' })
    await expect(interrupt).toBeVisible()
    // Interrupt shows as the turn starts, before the sent message leaves the box and it takes keys again.
    await expect(box).toHaveValue('')

    await box.pressSequentially('/')
    await expect(page.getByRole('listbox', { name: 'Suggestions' }).getByRole('option').first()).toHaveText(/^\/btw/)

    const panel = page.getByRole('complementary', { name: 'Side questions' })
    const questions = panel.getByRole('listitem')
    await box.fill('/btw what is left?')
    await expect(page.getByRole('button', { name: 'Ask', exact: true })).toBeVisible()
    await box.press('Enter')
    await expect(questions.first().getByText('what is left?', { exact: true })).toBeVisible()
    await expect(questions.first()).toContainText('Side answer: what is left?', { timeout: 30_000 })
    await expect(box).toHaveValue('')
    await expect(log.getByText('what is left?')).toHaveCount(0)
    await expect(interrupt).toBeVisible()

    await box.fill('/btw fail')
    await box.press('Enter')
    const failure = harness === 'pi' ? 'pi did not complete the side question' : "the agent's CLI could not answer: acpmock: the side question failed as asked"
    await expect(questions.nth(1)).toContainText(failure, { timeout: 30_000 })
    expect(await session.chat()).not.toContain('what is left?')
    await expect(interrupt).toBeVisible()

    const toggle = page.getByRole('button', { name: 'Side questions', exact: true })
    await expect(toggle).toHaveAttribute('aria-expanded', 'true')
    await panel.getByRole('button', { name: 'Close side questions' }).click()
    await expect(panel).toBeHidden()
    await expect(toggle).toHaveAttribute('aria-expanded', 'false')
    const pastQuestions = async () => {
      await toggle.click()
      await expect(questions).toHaveCount(2)
      await expect(questions.first()).toContainText('Side answer: what is left?')
      await expect(questions.last()).toContainText(failure)
    }
    await pastQuestions()

    await page.reload()
    await expect(panel).toBeHidden()
    await pastQuestions()
  })
}

test('a Chat selection can go to /btw without touching the draft, or into the draft as an editable quote', async ({ page, cloudfield }) => {
  const session = await launchSideSession(cloudfield, 'claude', 'acp')
  await page.goto(session.url)
  const log = page.getByRole('log', { name: 'Chat' })
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  const line = log.getByText('the existing tests pass', { exact: true })
  const ask = page.getByRole('button', { name: 'Ask in /btw' })
  const quote = page.getByRole('button', { name: 'Quote', exact: true })
  await expect(log.getByText(/^Finished/).first()).toBeVisible({ timeout: 60_000 })
  await box.fill('Keep this draft.')
  await box.selectText()
  await expect(quote).toBeHidden()
  await line.selectText()
  await expect(ask).toBeVisible()
  await expect(quote).toBeVisible()
  await line.dblclick({ position: { x: 6, y: 10 } })
  await expect.poll(() => page.evaluate(() => getSelection()?.toString())).toBe('the')
  await expect(quote).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(ask).toBeHidden()
  await expect(box).toHaveValue('Keep this draft.')

  await line.selectText()
  await ask.click()
  const field = page.getByRole('textbox', { name: 'Side question', exact: true })
  await expect(field).toBeFocused()
  const popover = page.getByRole('dialog', { name: 'Ask in /btw' })
  await expect.poll(async () => {
    const chat = (await log.boundingBox())!
    const question = (await popover.boundingBox())!
    return question.x >= chat.x && question.x + question.width <= chat.x + chat.width
  }).toBe(true)
  await field.fill('Which ones?')
  await field.press('Enter')
  const panel = page.getByRole('complementary', { name: 'Side questions' })
  await expect(panel).toContainText('Side answer:')
  expect(await session.questions()).toMatchObject([{ question: '“the existing tests pass”\n\nWhich ones?' }])
  expect(await session.chat()).not.toContain('Which ones?')
  await expect(box).toHaveValue('Keep this draft.')
  await panel.getByRole('button', { name: 'Close side questions' }).click()

  await log.locator('pre').filter({ hasText: 'export function total' }).selectText()
  const selected = await page.evaluate(() => getSelection()!.toString())
  expect(selected).toContain('\n  return Math.round')
  await quote.click()
  await expect(box).toBeFocused()
  await expect(box).toHaveValue(`Keep this draft.\n“${selected}”\n`)
  await page.keyboard.insertText('Check this.')
  await expect(box).toHaveValue(`Keep this draft.\n“${selected}”\nCheck this.`)
  await page.getByRole('button', { name: 'Remove quote' }).click()
  await expect(box).toHaveValue('Keep this draft.\nCheck this.')

  // Both ends of the selection can be outside the visible part of Chat.
  await log.selectText()
  await ask.click()
  await expect(field).toBeInViewport()
  await page.getByRole('button', { name: 'Cancel side question' }).click()
  await expect(box).toHaveValue('Keep this draft.\nCheck this.')
})

test('Standard OMP answers /btw from the dashboard without sending it to the terminal', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const session = await launchSideSession(cloudfield, 'omp', 'tui')
  await page.goto(session.url)
  const terminal = page.locator('.xterm-rows:not([data-cloudfield-frozen-view] *)')
  await expect(terminal).toContainText('Ready', { timeout: 60_000 })
  await page.getByRole('tab', { name: 'Chat', exact: true }).click()
  const box = page.getByRole('textbox', { name: 'Message the agent' })
  await box.fill('/btw what is left?')
  await expect(page.getByRole('button', { name: 'Ask', exact: true })).toBeVisible()
  await expect(box).toHaveAccessibleDescription(/Uses the model the session started with/)
  await box.press('Enter')
  const panel = page.getByRole('complementary', { name: 'Side questions' })
  await expect(panel.getByRole('listitem')).toContainText('Side answer: what is left?', { timeout: 30_000 })
  await expect(box).toHaveValue('')
  await expect(terminal).not.toContainText('what is left?')
  expect(await session.chat()).not.toContain('what is left?')
})

for (const [harness, mode] of [['codex', 'acp'], ['antigravity', 'tui']] as const) {
  test(`${harness} /btw requires consent for each question and keeps Assistant failures separate`, async ({ page, cloudfield }) => {
    await page.setViewportSize({ width: 1440, height: 900 })
    const session = await launchSideSession(cloudfield, harness, mode)
    // A stale sign-in indicator cannot authorize a model call. Only the
    // browser sees a ready Claude; the server has no Assistant login.
    await page.route('**/api/v1/assistant.status', (route) => route.fulfill({ json: {
      state: 'idle', agent: 'claude', use_assistant: true, agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }],
      confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true,
    } }))
    await page.goto(session.url)
    const chat = mode === 'acp' ? page.getByRole('log', { name: 'Chat' }) : page.locator('.xterm-rows:not([data-cloudfield-frozen-view] *)')
    await expect(chat).toContainText(mode === 'acp' ? 'Finished' : 'Ready', { timeout: 60_000 })
    if (mode === 'tui') await page.getByRole('tab', { name: 'Chat', exact: true }).click()
    const box = page.getByRole(mode === 'acp' ? 'combobox' : 'textbox', { name: 'Message the agent' })
    const consent = page.getByRole('alertdialog', { name: 'Ask your Claude Code Assistant?' })
    const cancel = consent.getByRole('button', { name: 'Cancel' })
    if (mode === 'acp') {
      await box.fill('Not part of my question')
      await chat.getByText('demo', { exact: true }).selectText()
      await page.getByRole('button', { name: 'Ask in /btw' }).click()
      const field = page.getByRole('textbox', { name: 'Side question', exact: true })
      await field.fill('Which tests?')
      await field.press('Enter')
      await expect(consent).toContainText('“demo”')
      await expect(consent).toContainText('Which tests?')
      await expect(consent).not.toContainText('Not part of my question')
      await cancel.click()
      await expect(field).toHaveValue('Which tests?')
      await page.getByRole('button', { name: 'Cancel side question' }).click()
      await expect(box).toHaveValue('Not part of my question')
      expect(await session.questions()).toEqual([])
    }
    await box.fill('/btw first private question')
    await expect(page.getByRole('button', { name: 'Ask', exact: true })).toBeEnabled()
    await box.press('Enter')
    await expect(consent).toContainText('first private question')
    await expect(consent).toContainText('your own Claude Code sign-in')
    await expect(consent).toContainText('No terminal captures')
    await cancel.click()
    await expect(box).toHaveValue('/btw first private question')
    expect(await session.questions()).toEqual([])

    await box.fill('/btw second private question')
    await box.press('Enter')
    await expect(consent).toContainText('second private question')
    expect(await session.questions()).toEqual([])
    const sent = page.waitForRequest((req) => req.url().endsWith('/api/v1/run.side.ask') && req.method() === 'POST')
    await consent.getByRole('button', { name: 'Ask my Assistant' }).click()
    const panel = page.getByRole('complementary', { name: 'Side questions' })
    const params = (await sent).postDataJSON()
    expect(params.use_assistant).toBe(true)
    expect(params.include_activity).toBe(mode === 'acp' ? true : undefined)
    const item = panel.getByRole('listitem')
    await expect(item).toContainText('second private question')
    await expect(item).toContainText('Not answered', { timeout: 30_000 })
    const setup = /open the Assistant and start a conversation with Claude Code|Settings → Assistant → Use the Assistant/
    await expect(item).toContainText(setup)
    await expect(box).toHaveValue('')
    await panel.getByRole('button', { name: 'Close side questions' }).click()

    // Approval was for one question, not the session.
    await box.fill('/btw third private question')
    await box.press('Enter')
    await cancel.click()
    expect(await session.questions()).toMatchObject([
      { question: 'second private question', state: 'failed', error: expect.stringMatching(setup) },
    ])
    await expect(chat).not.toContainText('private question')
    expect(await session.chat()).not.toContain('private question')
  })
}
