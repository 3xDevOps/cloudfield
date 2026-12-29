// Settings → Assistant → Use the Assistant against a real gateway and server:
// off, the dashboard shows the assistant nowhere but the setting and the
// empty board keeps its own action; on, the button and Ask Cloudfield come
// back. The page never asks the server to start the assistant in either
// state (internal/assistant/off_test.go proves the server starts nothing).

import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { signInAdmin } from './harness/setup'

// On the board, the sidebar's or top bar's button, or the phone's tab.
const assistantButton = (page: Page) => page.getByRole('button', { name: 'Assistant', exact: true })
const emptyBoard = (page: Page) => page.getByRole('main')

async function shoot(page: Page, name: string) {
  if (!process.env.CLOUDFIELD_SCREENSHOT_DIR) return
  await expect(page.getByText('refreshing', { exact: true })).toHaveCount(0)
  await page.evaluate(() => Promise.all(document.getAnimations().map((a) => a.finished)))
  await page.screenshot({ path: `${process.env.CLOUDFIELD_SCREENSHOT_DIR}/assistant-use-${name}-${page.viewportSize()?.width}.png` })
}

// A phone opens on Needs you, with no empty board: its own action there is
// the tab bar's New session, and it has no Ask Cloudfield to lose.
async function openBoard(page: Page, url: string) {
  await page.goto(url)
  if (page.viewportSize()!.width < 768) return { ask: null, own: page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'New session' }) }
  return { ask: emptyBoard(page).getByRole('button', { name: 'Ask Cloudfield' }), own: emptyBoard(page).getByRole('button', { name: 'Add your repository' }) }
}

async function openSetting(page: Page, base: string) {
  const url = new URL(base)
  url.searchParams.set('page', 'settings')
  url.searchParams.set('id', 'assistant')
  await page.goto(url.toString())
  const toggle = page.getByRole('switch', { name: 'Use the Assistant' })
  await expect(toggle).toBeEnabled()
  return toggle
}

test('turning the assistant off hides it everywhere but its setting, and on brings it back', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await signInAdmin(alice, cloudfield.server)
  const starts: string[] = []
  page.on('request', (request) => {
    if (/\/assistant\.(start|prompt)$/.test(request.url())) starts.push(request.url())
  })

  let board = await openBoard(page, alice.url)
  await expect(board.own).toBeVisible()
  if (board.ask) await expect(board.ask).toBeVisible()
  await expect(assistantButton(page)).toBeVisible()
  await shoot(page, 'board-on')

  const toggle = await openSetting(page, alice.url)
  await expect(toggle).toBeChecked()
  await expect(page.getByText('Turning it off hides it everywhere but this page and ends a running turn. Your conversation is kept.')).toBeVisible()
  await toggle.click()
  await expect(toggle).not.toBeChecked()
  await expect(toggle).toBeEnabled()
  expect((await alice.api.rpc<{ use_assistant: boolean }>('assistant.settings')).use_assistant).toBe(false)
  await expect(page.getByRole('region', { name: 'Sign-in' })).toHaveCount(0)
  await shoot(page, 'setting-off')

  // A reload reads the switch from the server before showing anything.
  board = await openBoard(page, alice.url)
  await expect(board.own).toBeVisible()
  if (board.ask) await expect(board.ask).toHaveCount(0)
  await expect(assistantButton(page)).toHaveCount(0)
  await page.keyboard.press('ControlOrMeta+Shift+Space')
  await expect(page.getByRole('complementary', { name: 'Assistant' })).toHaveCount(0)
  await shoot(page, 'board-off')
  await page.keyboard.press('ControlOrMeta+k')
  await page.getByRole('combobox').fill('Ask')
  await expect(page.getByRole('option', { name: 'Ask Cloudfield' })).toHaveCount(0)
  await expect(page.getByRole('option', { name: 'Ask about this page' })).toHaveCount(0)
  await page.keyboard.press('Escape')

  const again = await openSetting(page, alice.url)
  await again.click()
  await expect(again).toBeChecked()
  expect((await alice.api.rpc<{ use_assistant: boolean }>('assistant.settings')).use_assistant).toBe(true)
  await shoot(page, 'setting-on')
  board = await openBoard(page, alice.url)
  if (board.ask) await expect(board.ask).toBeVisible()
  await expect(assistantButton(page)).toBeVisible()
  expect(starts).toEqual([])
})

// The assistant's conversation is played here, as in assistant-script.ts,
// since its agent needs a provider sign-in CI does not have; the switch is
// the real server's, read through the real assistant.status.
// internal/assistant/off_test.go proves the server keeps the conversation.
test('switching the assistant off and on brings back the same conversation', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await signInAdmin(alice, cloudfield.server)
  const resets: string[] = []
  page.on('request', (request) => {
    if (request.url().endsWith('/assistant.reset')) resets.push(request.url())
  })
  const agent = { state: 'idle', agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }] }
  await page.route('**/api/v1/assistant.status', async (route) => {
    const real = await (await route.fetch()).json() as Record<string, unknown>
    await route.fulfill({ json: { ...real, ...agent } })
  })
  const earlier = 'Which of my sessions failed overnight?'
  await page.routeWebSocket(/\/ws\/assistant/, (ws) => {
    ws.onMessage(async () => {
      const status = { ...await alice.api.rpc<Record<string, unknown>>('assistant.status'), ...agent }
      const item = (seq: number, role: string, text: string) => ({ seq, item: { seq, epoch: 0, time: new Date().toISOString(), turn: 1, kind: 'message', message: { role, message_id: `m${seq}`, text, complete: true } } })
      ws.send([
        { ok: true, seq: 2, replay: 2, epoch: 0, live: true, has_control: false, state: { turn_in_flight: false, queued: 0, pending: [], prompt_images: false } },
        { status }, item(1, 'user', earlier), item(2, 'assistant', 'None failed.'),
      ].map((f) => JSON.stringify(f)).join('\n'))
    })
  })
  const panel = page.getByRole('complementary', { name: 'Assistant' })

  await openBoard(page, alice.url)
  await assistantButton(page).click()
  await expect(panel.getByText(earlier)).toBeVisible()

  const off = await openSetting(page, alice.url)
  await off.click()
  await expect(off).not.toBeChecked()
  await expect(off).toBeEnabled()
  expect((await alice.api.rpc<{ use_assistant: boolean }>('assistant.status')).use_assistant).toBe(false)
  await openBoard(page, alice.url)
  await expect(assistantButton(page)).toHaveCount(0)
  await expect(page.getByText(earlier)).toHaveCount(0)

  const on = await openSetting(page, alice.url)
  await on.click()
  await expect(on).toBeChecked()
  await expect(on).toBeEnabled()
  // The panel was left open, which persists, so it opens again by itself.
  await openBoard(page, alice.url)
  await expect(panel.getByText(earlier)).toBeVisible()
  expect(resets).toEqual([])
})
