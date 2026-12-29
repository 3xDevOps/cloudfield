// An idle Enhanced Claude Code session against a real server with a short
// --run-sleep-after: its container stops, the Chat view says since when it
// sleeps, and a message or Resume starts it again into the same conversation.
// Then an Enhanced session whose agent cannot restore its conversation:
// the sandbox stays up, and only a person's Retry or Start a new
// conversation opens one. Then a session a failed start left with no
// sandbox: Resume and send starts one and hands it the message once it is
// up. Last, a session nobody used: it sleeps, loses its sandbox and stays
// where it was; typing a message starts a new sandbox, and the message
// brings its conversation back.

import { execFileSync } from 'node:child_process'
import { rmSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { filledButtons } from './ended-session'
import { holdEnd } from './held-end'
import { expect, test } from './fixtures'
import { runContainer } from './harness/docker'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { answeredSession, closedSession, failSetup, holdSetup } from './new-sandbox'
import { SessionViews } from './pages/session-views'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test.use({ colorScheme: 'dark', serverOptions: { args: ['--run-sleep-after', '3s', '--poll-interval', '1s'] } })

test('an idle session falls asleep, shows since when, and Resume brings it back', async ({ page, cloudfield }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  cloudfield.installClaudeACPMock(await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'claude', mode: 'acp', task: 'demo' })
  const read = async () => (await alice.api.rpc<{ run: { status: string; asleep_since?: string; waking?: boolean } }>('run.get', { run_id: run.id })).run

  await page.goto(`${alice.url}&run=${run.id}`)
  const log = page.getByRole('log', { name: 'Chat' })
  const answer = log.getByText('The totals now round to cents before they are returned.')
  await expect(answer).toBeVisible({ timeout: 60_000 })

  await expect.poll(async () => (await read()).asleep_since, { timeout: 60_000 }).toBeTruthy()
  // The Terminal view stays mounted, hidden, with its own copy of the callout.
  const callout = page.locator('[data-slot="callout"]').filter({ hasText: 'Asleep since', visible: true })
  await expect(callout).toBeVisible()
  await expect(callout.getByRole('button', { name: 'Resume', exact: true })).toBeEnabled()
  for (const [name, width] of [['desktop', 1440], ['430', 430], ['360', 360]] as const) {
    await page.setViewportSize({ width, height: 900 })
    await page.screenshot({ path: testInfo.outputPath(`asleep-${name}.png`), animations: 'disabled' })
  }
  await page.setViewportSize({ width: 1440, height: 900 })

  // A message wakes the session, and the agent answers it in the same conversation.
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  await box.fill('demo')
  await box.press('Enter')
  await expect(answer).toHaveCount(2, { timeout: 60_000 })
  await expect(log.getByText('Woke from sleep')).toBeVisible()
  expect((await read()).status).not.toMatch(/completed|failed|abandoned|interrupted/)

  // Idle again, it falls asleep again, and Resume brings it back.
  await expect.poll(async () => (await read()).asleep_since, { timeout: 60_000 }).toBeTruthy()
  await callout.getByRole('button', { name: 'Resume', exact: true }).click()
  await expect(page.locator('[data-slot="callout"]').filter({ hasText: 'Waking…', visible: true })).toBeVisible()
  await page.screenshot({ path: testInfo.outputPath('waking-desktop.png'), animations: 'disabled' })
  await expect.poll(async () => (await read()).asleep_since === undefined || undefined, { timeout: 60_000 }).toBe(true)
})

test.describe('a conversation the agent did not restore', () => {
  // The session must stay awake until its agent is killed.
  test.use({ serverOptions: { args: ['--poll-interval', '1s'] } })

  test('waits with the agent\'s error for Retry or Start a new conversation, at desktop and phone width', async ({ page, cloudfield }, testInfo) => {
    await page.setViewportSize({ width: 1440, height: 900 })
    const alice = await cloudfield.member('alice')
    const repo = await cloudfield.seedRepo('project')
    await seedWorkspace(alice, cloudfield.server, repo)
    const aliceID = await memberID(alice)
    cloudfield.installClaudeACPMock(aliceID)
    const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
    const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'claude', mode: 'acp', task: 'demo' })
    const read = async () => (await alice.api.rpc<{ run: { status: string; conversation_error?: string } }>('run.get', { run_id: run.id })).run

    await page.goto(`${alice.url}&run=${run.id}`)
    const log = page.getByRole('log', { name: 'Chat' })
    const answer = log.getByText('The totals now round to cents before they are returned.')
    await expect(answer).toBeVisible({ timeout: 60_000 })

    // The agent's conversation files are gone when its killed process starts again.
    const lost = path.join(cloudfield.server.memberHome(aliceID), '.acp-mock-lost')
    writeFileSync(lost, '')
    execFileSync('docker', ['exec', runContainer(run.id), 'pkill', 'claude-agent'], { timeout: 15_000 })
    // The row's title names the click that failed once one has.
    const form = page.locator('[data-slot="callout"]').filter({ hasText: /Conversation not restored|Retry failed/, visible: true })
    await expect(form).toBeVisible({ timeout: 60_000 })
    await expect(form).toContainText('Session not found')
    const box = page.getByRole('combobox', { name: 'Message the agent' })
    await expect(box).toHaveAttribute('placeholder', 'Your message waits until a conversation opens', { timeout: 30_000 })
    const waiting = await read()
    expect(waiting.status).toBe('needs-attention')
    expect(waiting.conversation_error).toMatch(/^open the agent conversation: restore conversation .+: .*Session not found/)
    await expect(page.getByRole('button', { name: 'Session tree: Conversation not restored' })).toBeVisible()
    for (const [name, width] of [['desktop', 1440], ['430', 430], ['360', 360]] as const) {
      await page.setViewportSize({ width, height: 900 })
      await expect(form.getByRole('button', { name: 'Start a new conversation' })).toBeInViewport()
      await page.screenshot({ path: testInfo.outputPath(`conversation-not-restored-${name}.png`), animations: 'disabled' })
    }

    // A retry the agent refuses again shows its error and both choices again.
    await page.setViewportSize({ width: 1440, height: 900 })
    await form.getByRole('button', { name: 'Retry', exact: true }).click()
    await expect(form.getByRole('button', { name: 'Retry', exact: true })).toBeEnabled({ timeout: 60_000 })
    await expect(form).toContainText('Retry failed')
    await expect(form).toContainText('Session not found')
    await expect(form.getByRole('button', { name: 'Start a new conversation' })).toBeVisible()

    // On a phone, a new conversation replaces the earlier one once confirmed, and answers.
    await page.setViewportSize({ width: 390, height: 844 })
    await form.getByRole('button', { name: 'Start a new conversation' }).click()
    const confirm = page.getByRole('alertdialog', { name: 'Start a new conversation?' })
    await expect(confirm).toContainText('cannot be restored after this')
    await page.screenshot({ path: testInfo.outputPath('start-a-new-conversation-390.png'), animations: 'disabled' })
    await confirm.getByRole('button', { name: 'Start a new conversation' }).click()
    await expect(form).toBeHidden({ timeout: 60_000 })
    await expect.poll(async () => (await read()).conversation_error ?? '', { timeout: 30_000 }).toBe('')
    rmSync(lost)
    // The brief of the earlier conversation rides with this first prompt, so
    // the mock answers with its recorded turn, not with the one "demo" names.
    await box.fill('ping')
    await box.press('Enter')
    await expect(log.getByText('pong', { exact: true })).toBeVisible({ timeout: 60_000 })
  })
})

test.describe('a session a failed start left with no sandbox', () => {
  test('keeps what is typed until Resume and send starts a sandbox, then hands it the message', async ({ page, cloudfield }, testInfo) => {
    await page.setViewportSize({ width: 1440, height: 900 })
    const { member, runID, workspace, home } = await closedSession(page, cloudfield)
    await failSetup(member, workspace)
    await member.api.rpc('run.resume', { run_id: runID })
    const callout = (text: string) => page.locator('[data-slot="callout"]').filter({ hasText: text, visible: true })
    await expect(callout('Sandbox did not start')).toContainText('setup script exited 3', { timeout: 60_000 })
    const release = await holdSetup(member, workspace, home)

    const box = page.getByRole('combobox', { name: 'Message the agent' })
    await expect(box).toHaveAttribute('placeholder', 'Your message waits until the sandbox is up')
    await box.fill('ping')
    await expect(filledButtons(page)).toHaveText(['Resume and send'])
    // The box docked under Trace holds the same message, and its Resume and send stays the one filled button.
    const views = new SessionViews(page)
    await views.show('Trace')
    await box.click()
    await expect(box).toHaveValue('ping')
    await expect(filledButtons(page)).toHaveText(['Resume and send'])
    await views.show('Chat')
    await page.getByRole('button', { name: 'Resume and send', exact: true }).click()
    const log = page.getByRole('log', { name: 'Chat' })
    await expect(callout('Starting sandbox…')).toBeVisible()
    await expect(log.getByText('Waits for the sandbox')).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath('message-waits-for-the-sandbox-desktop.png'), animations: 'disabled' })

    release()
    await expect(log.getByText('pong', { exact: true })).toBeVisible({ timeout: 120_000 })
    await expect(log.getByText('Waits for the sandbox')).toHaveCount(0)
  })
})

test.describe('a session nobody used for a while', () => {
  // Longer than a sandbox takes to start: a new sandbox gets the whole time from the start of its build.
  test.use({ serverOptions: { args: ['--run-sleep-after', '3s', '--run-release-after', '30s', '--poll-interval', '1s'] } })

  test('loses its sandbox but stays where it was, and a message brings its conversation back', async ({ page, cloudfield }, testInfo) => {
    await page.setViewportSize({ width: 1440, height: 900 })
    const releaseHeld = await holdEnd(page)
    const { member, runID } = await answeredSession(page, cloudfield)
    const read = async () => (await member.api.rpc<{
      run: { status: string; finished_at: string | null; conversation_error?: string; sandbox?: { state: string; released_at?: string } }
    }>('run.get', { run_id: runID })).run
    const callout = (text: string) => page.locator('[data-slot="callout"]').filter({ hasText: text, visible: true })
    await expect(callout('Asleep since')).toBeVisible({ timeout: 60_000 })

    await expect(callout('Freeing the sandbox: saving work')).toBeVisible({ timeout: 120_000 })
    for (const [name, width] of [['desktop', 1440], ['430', 430], ['360', 360]] as const) {
      await page.setViewportSize({ width, height: 900 })
      await page.screenshot({ path: testInfo.outputPath(`freeing-the-sandbox-${name}.png`), animations: 'disabled' })
    }
    await page.setViewportSize({ width: 1440, height: 900 })
    await expect.poll(async () => (await read()).sandbox?.released_at, { timeout: 60_000 }).toBeTruthy()
    releaseHeld()
    const released = await read()
    expect([released.status, released.finished_at, released.sandbox?.state]).toEqual(['needs-attention', null, 'none'])
    await expect(page.getByText(/^No sandbox since /).filter({ visible: true }).first()).toBeVisible()
    await expect(callout('Freeing the sandbox:')).toHaveCount(0)
    for (const [name, width] of [['desktop', 1440], ['430', 430], ['360', 360]] as const) {
      await page.setViewportSize({ width, height: 900 })
      await page.screenshot({ path: testInfo.outputPath(`no-sandbox-${name}.png`), animations: 'disabled' })
    }
    await page.setViewportSize({ width: 1440, height: 900 })

    const box = page.getByRole('combobox', { name: 'Message the agent' })
    await expect(box).toHaveAttribute('placeholder', 'Your message waits until the sandbox is up')
    await expect(box).toHaveAccessibleDescription('The session has no sandbox. Start typing, or press Resume, to build a new one on its branch.')
    await box.fill('ping')
    await expect.poll(async () => (await read()).sandbox?.state, { timeout: 30_000 }).not.toBe('none')
    // Typing started the sandbox, so the box offers a plain Send.
    const send = page.getByRole('button', { name: 'Send', exact: true })
    await expect(send).toBeEnabled({ timeout: 60_000 })
    await send.click()
    // The new sandbox's line rides with the message, so the mock answers with its recorded turn.
    const log = page.getByRole('log', { name: 'Chat' })
    await expect(log.getByText('pong', { exact: true })).toBeVisible({ timeout: 120_000 })
    await expect(log.getByText('New sandbox', { exact: true })).toBeVisible()
    await expect.poll(async () => JSON.stringify((await member.api.rpc<{ frames: unknown[] }>('run.acp.history', { run_id: runID })).frames))
      .toContain('The conversation was restored.')
    expect((await read()).conversation_error ?? '').toBe('')
  })
})
