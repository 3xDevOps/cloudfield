import type { Page } from '@playwright/test'
import { expect, type Member } from './fixtures'

export async function openConnections(page: Page, member: Member, admin: boolean) {
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.route('**/api/v1/server.info', async (route) => {
    const info = await (await route.fetch()).json()
    await route.fulfill({ json: { ...info, features: [...(info.features ?? []), 'assistant-connections'] } })
  })
  await page.route('**/api/v1/assistant.settings', (route) => route.fulfill({ json: {
    auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: false,
    use_assistant: true, connections_enabled: true,
  } }))
  const tools = [{
    name: 'find_book', description: 'Look up a book by title.', input_schema_text: JSON.stringify({ type: 'object', description: 'chapter'.repeat(500) }),
    reviewed: false, class: 'write', pin: 'book', tool_revision: 1, review_revision: 0,
  }]
  let connected = false
  await page.route('**/api/v1/connection.*', async (route) => {
    const params = route.request().postDataJSON()
    const method = route.request().url().split('/').pop()
    if (method === 'connection.signin.token') {
      expect(params.token).toEqual(member.name)
      expect(params.connection_id).toEqual('books')
      connected = true
    } else if (method === 'connection.review') {
      expect(admin).toBe(true)
      expect(params.epoch).toBe(member.name)
      expect(params.review_revision).toBe(tools[0].review_revision)
      expect(params.pin).toBe('book')
      tools[0].class = params.class
      tools[0].reviewed = true
      tools[0].review_revision++
    } else if (method === 'connection.catalog') {
      const connections = ['books', 'tracker'].map((id) => ({
        id, generation: 1, label: id === 'books' ? 'Books' : 'Tracker', transport: 'http',
        endpoint: `https://${id}.example/mcp`, auth_kind: 'bearer', signed_in: connected && id === 'books',
        epoch: connected && id === 'books' ? member.name : undefined,
        disabled: false, list_revision: 1, reviewed: Number(tools[0].reviewed), awaiting_review: Number(!tools[0].reviewed),
      }))
      await route.fulfill({ json: params.id ? { tools } : { connections, admin } })
      return
    }
    await route.fulfill({ json: {} })
  })
  await page.goto(`${member.url}&page=settings`)
  await page.getByRole('searchbox', { name: 'Search settings' }).fill('Tools for your Assistant')
  await page.getByRole('button', { name: /^Tools for your Assistant/ }).click()
  const books = page.locator('#connection-books')
  await expect(books).toContainText('Signed out')
  await books.getByText('Sign in', { exact: true }).click()
  await books.getByLabel('Bearer token').fill(member.name)
  await books.getByText('Connect', { exact: true }).click()
  await expect(books).toContainText('Signed in')
  await expect(page.locator('#connection-tracker')).toContainText('Signed out')
  await books.getByText(admin ? 'Review tools' : 'Tools', { exact: true }).click()
  await expect(books.getByText('Look up a book by title.')).toBeVisible()
  expect(await books.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true)
  await expect(books.locator('pre')).toContainText('chapter'.repeat(500))
  return books
}
