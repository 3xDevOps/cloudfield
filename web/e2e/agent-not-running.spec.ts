// A Standard session whose agent quits, against a real server: its terminal
// becomes a shell, and the session reads Agent not running with Resume and
// Start a new conversation in Chat, above the terminal and in the header, on
// a desktop and on a phone. A message sent meanwhile waits and reaches no
// shell; Resume starts the agent on its recorded conversation and hands it
// the message once. A session with no recorded conversation offers only a
// new one.

import { execFileSync } from 'node:child_process'
import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { runContainer } from './harness/docker'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { SessionViews } from './pages/session-views'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test.use({ colorScheme: 'dark' })

const conversation = '0c6f2a9e-8d41-4b7a-9e35-71d2c4a8b6f0'

/**
 * A `claude` that reports one finished turn of `conversation` through the
 * reporter Claude Code's hooks call, retrying until the session's socket
 * takes it, then reads each line typed into its terminal as a prompt: it
 * quits on `/exit`, as Claude Code does, and keeps every other prompt in
 * /tmp/agent-received. Started with `--resume <id>`, it says so instead.
 * stop_hook_active keeps the server from holding the stop for a report, and
 * the leading sleep keeps its first output behind the supervisor's attach
 * point.
 */
const agent = `sleep 1
resumed=
prev=
for arg; do
  [ "$prev" != --resume ] || resumed=$arg
  prev=$arg
done
if [ -n "$resumed" ]; then
  echo "agent resumed conversation $resumed"
else
  end=$(($(date +%s) + 60))
  until [ -z "$(printf '%s\\n' '{"hook_event_name":"Stop","session_id":"${conversation}","stop_hook_active":true}' | /opt/cloudfield/cloudfield-server report claude 2>&1 >/dev/null)" ]; do
    if [ "$(date +%s)" -ge "$end" ]; then exit 1; fi
    sleep 0.1
  done
fi
echo agent-ready
while IFS= read -r line; do
  [ "$line" != /exit ] || exit 0
  printf '%s\\n' "$line" >> /tmp/agent-received
  echo "agent received: $line"
done`

const notRunning = 'the agent exited with code 0'
const message = 'carry on from the parser fix'

type View = 'Chat' | 'Terminal'

const callout = (page: Page, view: View) =>
  page.getByRole('tabpanel', { name: view, exact: true }).locator('[data-slot="callout"]').filter({ hasText: 'Agent not running' })

/** Both ways to start the agent in `view`, and Resume in the header, are on screen with no menu opened and no sideways scroll. */
async function expectWaysBack(page: Page, view: View) {
  const row = callout(page, view)
  await expect(row).toContainText(notRunning)
  await expect(row.getByRole('button', { name: 'Resume', exact: true })).toBeInViewport()
  await expect(row.getByRole('button', { name: 'Start a new conversation', exact: true })).toBeInViewport()
  await expect(page.locator('[data-slot="pane-header"]').getByRole('button', { name: 'Resume', exact: true })).toBeInViewport()
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
}

test('a Standard session whose agent quits offers Resume on desktop and phone, holds a message, and Resume delivers it once', async ({ page, browser, cloudfield }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  cloudfield.installAgent(await memberID(alice), 'claude', agent)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0].id
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspace, harness: 'claude', mode: 'tui', task: 'fix the parser' })
  const read = async () => (await alice.api.rpc<{ run: { status: string; conversation_error?: string; conversation_resumable?: boolean } }>('run.get', { run_id: run.id })).run
  const sent = async () => (await alice.api.rpc<{ messages: { body: string; agent_delivery?: string }[] }>('run.room.list', { workspace_id: workspace, run_id: run.id }))
    .messages.find((m) => m.body === message)

  await page.goto(`${alice.url}&run=${run.id}`)
  const views = new SessionViews(page)
  await views.show('Terminal')
  const terminal = page.locator('.xterm-rows:not([data-cloudfield-frozen-view] *)')
  const screen = page.locator('.xterm-screen:not([data-cloudfield-frozen-view] *)')
  await expect(terminal).toContainText('agent-ready', { timeout: 3 * 60 * 1000 })
  await expect(page.getByRole('status', { name: 'Restoring terminal history' })).toBeHidden()

  await screen.click()
  await page.keyboard.type('/exit\n')
  await expect(terminal).toContainText('[cloudfield] the agent exited with code 0')
  await expect.poll(read).toMatchObject({ status: 'needs-attention', conversation_error: notRunning, conversation_resumable: true })
  await expect(page.locator('[data-slot="pane-header"]').getByRole('status').filter({ hasText: 'Agent not running' })).toHaveCount(1)
  await expect(page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('region', { name: 'Sessions' })
    .getByRole('button', { name: /^Agent not running · / })).toBeVisible()
  await expectWaysBack(page, 'Terminal')
  await page.screenshot({ path: testInfo.outputPath('agent-not-running-desktop.png'), animations: 'disabled' })

  await views.show('Chat')
  await expectWaysBack(page, 'Chat')
  const box = page.getByRole('textbox', { name: 'Message the agent' })
  await expect(box).toHaveAccessibleDescription('The agent is not running, so the message waits until it starts.')
  await expect(box).toHaveAttribute('placeholder', 'Your message waits until the agent runs again')
  await box.fill(message)
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  const row = page.getByRole('log', { name: 'Chat' }).getByRole('article').filter({ hasText: message })
  await expect(row).toContainText('Waits for the agent')
  await expect.poll(async () => (await sent())?.agent_delivery).toBe('queued')

  // The shell answers the person, and the message never reached it.
  await views.show('Terminal')
  await screen.click()
  await page.keyboard.type('printf "\\163hell-ready\\n"\n')
  await expect(terminal).toContainText('shell-ready')
  await expect(terminal).not.toContainText(message)

  // Any foreground program takes the screen, not the managed conversation.
  await page.keyboard.type('cat\n')
  await expect(page.locator('[data-slot="pane-header"]').getByRole('status')).toHaveText('Terminal in use')
  await expect(callout(page, 'Terminal')).toHaveCount(0)
  await expect(page.locator('[data-slot="pane-header"]').getByRole('button', { name: 'Resume', exact: true })).toHaveCount(0)
  await page.keyboard.type('manual-program\n')
  await expect(terminal).toContainText('manual-program')
  await expect(terminal).not.toContainText(message)
  expect((await sent())?.agent_delivery).toBe('queued')
  await page.keyboard.press('Control+d')
  await expectWaysBack(page, 'Terminal')

  const phone = await browser.newContext({ colorScheme: 'dark', viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })
  try {
    const small = await phone.newPage()
    await small.goto(`${alice.url}&run=${run.id}`)
    const tabs = small.getByRole('tablist', { name: 'Session views' })
    await expect(tabs.getByRole('tab', { name: 'Terminal' })).toHaveAttribute('aria-selected', 'true')
    for (const [width, height] of [[390, 844], [360, 800]] as const) {
      await small.setViewportSize({ width, height })
      await tabs.getByRole('tab', { name: 'Chat' }).tap()
      await expectWaysBack(small, 'Chat')
      if (width === 390) {
        const queued = small.getByRole('log', { name: 'Chat' }).getByRole('article').filter({ hasText: message })
        await expect(queued).toContainText('Waits for the agent')
        await queued.scrollIntoViewIfNeeded()
        await small.screenshot({ path: testInfo.outputPath('queued-message-390.png'), animations: 'disabled' })
      }
      await tabs.getByRole('tab', { name: 'Terminal' }).tap()
      await expectWaysBack(small, 'Terminal')
      await small.screenshot({ path: testInfo.outputPath(`agent-not-running-${width}.png`), animations: 'disabled' })
    }
  } finally {
    await phone.close()
  }

  await callout(page, 'Terminal').getByRole('button', { name: 'Resume', exact: true }).click()
  await expect(page.getByRole('tabpanel', { name: 'Terminal' }).locator('[data-slot="callout"]').filter({ hasText: 'Resuming…' })).toBeVisible()
  await expect(terminal).toContainText(`agent resumed conversation ${conversation}`, { timeout: 60_000 })
  await expect(terminal).toContainText(`agent received: ${message}`)
  await expect(callout(page, 'Terminal')).toHaveCount(0)
  await expect(page.locator('[data-slot="pane-header"]').getByRole('button', { name: 'Resume', exact: true })).toHaveCount(0)
  await expect.poll(async () => (await read()).conversation_error ?? '').toBe('')
  await expect.poll(async () => (await sent())?.agent_delivery).toBe('delivered')
  await page.screenshot({ path: testInfo.outputPath('after-resume-desktop.png'), animations: 'disabled' })

  await views.show('Chat')
  await expect(row).toContainText('Sent')
  await expect(row).not.toContainText('Queued')
  const received = execFileSync('docker', ['exec', runContainer(run.id), 'cat', '/tmp/agent-received'], { encoding: 'utf8', timeout: 15_000 })
  expect(received.split('\n').filter((line) => line === message)).toHaveLength(1)
})

test('a Standard session with no recorded conversation offers a new one, and New conversation beside its title on a phone', async ({ page, browser, cloudfield }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  // The fake agent reports no conversation and ends on the first line typed into its terminal.
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'fake', mode: 'tui', task: 'say done' })
  const read = async () => (await alice.api.rpc<{ run: { conversation_error?: string; conversation_resumable?: boolean } }>('run.get', { run_id: run.id })).run

  await page.goto(`${alice.url}&run=${run.id}`)
  await new SessionViews(page).show('Terminal')
  const terminal = page.locator('.xterm-rows:not([data-cloudfield-frozen-view] *)')
  await expect(terminal).toContainText('agent-ready', { timeout: 3 * 60 * 1000 })
  await expect(page.getByRole('status', { name: 'Restoring terminal history' })).toBeHidden()
  await page.locator('.xterm-screen:not([data-cloudfield-frozen-view] *)').click()
  await page.keyboard.type('done\n')
  await expect(terminal).toContainText('[cloudfield] the agent exited with code 0')
  await expect.poll(async () => (await read()).conversation_error ?? '').toMatch(/^the agent exited with code 0; /)
  expect((await read()).conversation_resumable).toBeFalsy()

  const phone = await browser.newContext({ colorScheme: 'dark', viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })
  try {
    const small = await phone.newPage()
    await small.goto(`${alice.url}&run=${run.id}`)
    const row = callout(small, 'Terminal')
    await expect(row).toContainText(notRunning)
    await expect(row.getByRole('button', { name: 'Start a new conversation', exact: true })).toBeInViewport()
    await expect(row.getByRole('button', { name: 'Resume', exact: true })).toHaveCount(0)
    const header = small.locator('[data-slot="pane-header"]')
    await expect(header.getByRole('button', { name: 'New conversation', exact: true })).toBeInViewport()
    // The title shows whole beside the button.
    expect(await header.locator('h1 span').first().evaluate((title) => title.clientWidth > 0 && title.scrollWidth <= title.clientWidth)).toBe(true)
    expect(await small.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
    await small.screenshot({ path: testInfo.outputPath('not-resumable-390.png'), animations: 'disabled' })
  } finally {
    await phone.close()
  }
})
