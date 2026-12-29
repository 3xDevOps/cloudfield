// Remote MCP connectors require an edge. On a server without one, Settings, reached
// from the palette, says so with the Edge guide and offers no steps or code.

import type { Page } from '@playwright/test'
import { openConnectorsDialogsAfterLoad } from './connectors-load'
import { expect, test } from './fixtures'
import { signInAdmin } from './harness/setup'

// The harness server has no edge; a case that stubs connector.list as an edge would answer stubs the edge too.
const stubEdge = (page: Page) => page.route('**/api/v1/server.edge', (route) => route.fulfill({
  contentType: 'application/json',
  body: JSON.stringify({ edge_url: 'https://edge.example', server_id: 'srv', owner: null, connected: true, claimed: true }),
}))

test('Settings shows why remote MCP connectors are unavailable without an edge', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await signInAdmin(alice, cloudfield.server)
  await page.goto(alice.url)
  await expect(page.getByRole('navigation', { name: 'Cloudfield' })).toBeVisible()
  await page.keyboard.press('ControlOrMeta+k')
  await page.getByRole('option', { name: 'Connect an MCP client' }).click()
  const section = page.locator('#connectors')
  await expect(section).toBeInViewport()
  await expect(section.getByText('This server has no edge')).toBeVisible()
  await expect(section.getByText('No MCP connectors yet')).toHaveCount(0)
  await expect(section.getByRole('link', { name: 'Edge guide' })).toBeVisible()
  await expect(section.getByRole('tab', { name: 'Claude' })).toHaveCount(0)
  await expect(section.getByRole('button', { name: 'Get a code' })).toHaveCount(0)
})

// Under edge-access account with a GitHub account linked, connector.list
// says signing in replaces the code: Settings shows the universal URL at
// once, mints no code, and offers to move a connector added at the
// server's own URL. The edge is stubbed; the rest is the real server.
test('Settings shows the universal URL without a code and offers to move an older connector', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await signInAdmin(alice, cloudfield.server)
  await stubEdge(page)
  const universal = 'https://edge.example/mcp'
  const own = 'https://edge.example/mcp/srv'
  const minted: string[] = []
  await page.route('**/api/v1/connector.list', (route) => route.fulfill({
    contentType: 'application/json',
    body: JSON.stringify({
      url: universal,
      universal_url: universal,
      sign_in: true,
      connectors: [{ id: 'con-7k2m9q4xbd', member_id: 'mem_1', client_id: 'https://chatgpt.com/oauth/client.json', client_name: 'ChatGPT', redirect_host: 'chatgpt.com', resource: own, scopes: ['read', 'write'], created_at: '2026-10-18T10:00:00Z' }],
    }),
  }))
  await page.route('**/api/v1/connector.code', (route) => {
    minted.push(route.request().url())
    return route.fallback()
  })
  await page.goto(`${alice.url}&page=settings&id=connectors`)
  const section = page.locator('#connectors')
  await expect(section.getByText(universal, { exact: true })).toBeVisible()
  await expect(section.getByText(/Install Cloudfield from the ChatGPT directory where it is listed/)).toBeVisible()
  await expect(section.getByText(/No code is needed/)).toBeVisible()
  await expect(section.getByRole('button', { name: 'Get a code' })).toHaveCount(0)
  await expect(section.getByText(own)).toBeVisible()
  await section.getByRole('button', { name: 'Move ChatGPT (chatgpt.com) to the universal URL' }).click()
  const dialog = page.getByRole('alertdialog')
  await expect(dialog).toContainText(`Add Cloudfield again in ChatGPT with ${universal} and sign in. Once the new connection calls Cloudfield, this connector is revoked`)
  await dialog.getByRole('button', { name: 'Move' }).click()
  await expect(section.getByText('Waiting for ChatGPT to connect…')).toBeVisible()
  expect(minted).toEqual([])
})

test('Settings moves a Claude Code connector with the terminal steps', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await signInAdmin(alice, cloudfield.server)
  await stubEdge(page)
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
  await page.goto(`${alice.url}&page=settings&id=connectors`)
  const section = page.locator('#connectors')
  const dialog = page.getByRole('alertdialog')
  await section.getByRole('button', { name: 'Move Claude Code (127.0.0.1:53111) to the universal URL' }).click()
  await expect(dialog).toContainText(`Add Cloudfield again in Claude Code with ${universal} and sign in.`)
  await dialog.getByRole('button', { name: 'Move' }).click()
  await expect(section.getByText('Waiting for Claude Code to connect…')).toBeVisible()
  const panel = section.getByRole('tabpanel', { name: 'Claude' })
  await expect(panel.getByText(`claude mcp add --transport http cloudfield-con-7k2m9q4xbd ${universal}`)).toBeVisible()
  await expect(panel.getByText(/Add custom connector/)).toHaveCount(0)
})

test('Settings waits for the signed-in identity, then Reconnect and Move dialogs stay open', async ({ page, cloudfield }) => {
  await openConnectorsDialogsAfterLoad(page, cloudfield)
})

test('Settings keeps waiting while a saved state of another member is on screen', async ({ page, cloudfield }) => {
  await openConnectorsDialogsAfterLoad(page, cloudfield, { saved: true })
})
