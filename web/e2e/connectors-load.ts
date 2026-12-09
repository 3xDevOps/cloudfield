import type { Page } from '@playwright/test'

import { expect, type Aether } from './fixtures'
import { keepSavedState, signInAdmin } from './harness/setup'

/**
 * Opens Settings → Connections with server.info held, so the live identity is
 * not known yet, and checks the section waits instead of showing buttons that
 * hydration would remount. With `saved`, the page first paints a saved state
 * filed under another identity, as after the link changed member.
 */
export async function openConnectorsDialogsAfterLoad(page: Page, aether: Aether, { saved = false } = {}) {
  const alice = await aether.member('alice')
  await signInAdmin(alice, aether.server)
  const universal = 'https://edge.example/mcp'
  await page.route('**/api/v1/connector.list', (route) => route.fulfill({
    contentType: 'application/json',
    body: JSON.stringify({
      url: universal,
      universal_url: universal,
      sign_in: true,
      connectors: [{ id: 'con-7k2m9q4xbd', member_id: 'mem_1', client_id: 'https://claude.ai/oauth/claude-code-client-metadata', client_name: 'Claude Code', redirect_host: '127.0.0.1:53111', resource: 'https://edge.example/mcp/srv', scopes: ['read', 'write'], created_at: '2026-10-18T10:00:00Z' }],
    }),
  }))
  const url = `${alice.url}&page=settings&id=connectors`
  if (saved) {
    await keepSavedState(page)
    await page.goto(url)
    await expect.poll(() => page.evaluate(() => Object.keys(localStorage).some((k) => k.startsWith('aether.snapshot.v1:')))).toBe(true)
    const planted = await page.evaluate(() => Object.keys(localStorage).filter((k) => k.startsWith('aether.snapshot.v1:')).map((k) => [k, JSON.stringify({ ...JSON.parse(localStorage.getItem(k) as string), identity: 'previous-member' })]))
    // Written in the incoming document: the old one's pagehide saves the live identity over it.
    await page.addInitScript((entries) => {
      for (const [k, v] of entries) localStorage.setItem(k, v)
    }, planted)
  }
  let release!: () => void
  const held = new Promise<void>((resolve) => { release = resolve })
  await page.route('**/api/v1/server.info', async (route) => {
    await held
    await route.fallback()
  })
  await page.goto(url)
  const section = page.locator('#connectors')
  await expect(section.getByText('Loading…')).toBeVisible()
  if (saved) await expect(page.getByText(/Saved state from/).first()).toBeVisible()
  await expect(section.getByRole('button', { name: /^(Move|Reconnect) / })).toHaveCount(0)
  release()
  const dialog = page.getByRole('alertdialog')
  await section.getByRole('button', { name: 'Reconnect Claude Code (127.0.0.1:53111)' }).click()
  await expect(dialog).toContainText('Reconnect Claude Code (127.0.0.1:53111)?')
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await section.getByRole('button', { name: 'Move Claude Code (127.0.0.1:53111) to the universal URL' }).click()
  await expect(dialog).toContainText(`Add Cloudfield again in Claude Code with ${universal} and sign in.`)
  await dialog.getByRole('button', { name: 'Move' }).click()
  await expect(section.getByText('Waiting for Claude Code to connect…')).toBeVisible()
}
