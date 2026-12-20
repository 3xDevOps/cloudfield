// The Brief panel prints what the real server's memory.brief answers, so a
// note pinned from the composer shows there only once the server stored it
// and fitted the pin into its budget.

import { expect, test } from './fixtures'
import { seedWorkspace } from './harness/setup'

test('a note added and pinned on the Memory page enters the brief', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server, repo)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Memory', exact: true }).click()

  const title = 'Use bun in web/; never npm.'
  await page.getByRole('button', { name: 'Add note' }).click()
  const form = page.getByRole('region', { name: 'Add a note' })
  await form.getByRole('radiogroup', { name: 'Kind' }).getByRole('radio', { name: 'Convention' }).click()
  await form.getByLabel('Note', { exact: true }).fill(`${title}\nThe lockfile is bun.lock.`)
  await form.getByRole('checkbox', { name: 'Pin' }).check()
  await form.getByRole('button', { name: 'Add note' }).click()
  await expect(form).toBeHidden()

  const note = page.getByRole('list', { name: 'Notes' }).getByRole('article').filter({ hasText: title })
  await expect(note).toContainText('Pinned by you')
  await expect(note).toContainText('Convention')
  await expect(note).toContainText('Member note')

  await page.getByRole('button', { name: 'Preview exact brief' }).click()
  const brief = page.getByRole('region', { name: 'Brief' }).locator('pre')
  await expect(brief).toContainText(/- note-\w+ convention \(.+\): Use bun in web\/; never npm\./)
  const { text } = await alice.api.rpc<{ text: string }>('memory.brief', { workspace_id: workspaces[0].id })
  expect(await brief.textContent()).toBe(text)
  expect(errors).toEqual([])
})

// The server stores the pin and the removal; the route stands in for an
// event publish that failed after the write, which a stock server cannot be
// made to do, by adding the warning the server answers with then.
test('a pin and a removal whose Activity event failed say so beside the action', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const title = 'The CI runner needs Docker.'
  const { item } = await alice.api.rpc<{ item: { id: string } }>('memory.add', { workspace_id: workspaces[0].id, kind: 'gotcha', text: title })
  for (const [method, done] of [['memory.pin', 'pinned'], ['memory.rm', 'removed']] as const) {
    await page.route(`**/api/v1/${method}`, async (route) => {
      const response = await route.fetch()
      const json = { ...(await response.json()), warnings: [`Activity may not show that ${item.id} was ${done}: bus down`] }
      await route.fulfill({ response, json })
    })
  }
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))
  await page.goto(`${alice.url}${alice.url.includes('?') ? '&' : '?'}page=memory`)

  await page.getByRole('list', { name: 'Notes' }).getByRole('button', { name: title }).click()
  const dialog = page.getByRole('dialog', { name: title })
  await dialog.getByRole('button', { name: 'Pin', exact: true }).click()
  await expect(dialog.getByRole('status')).toHaveText(`Pinned Activity may not show that ${item.id} was pinned: bus down`)
  await expect(dialog.getByRole('button', { name: 'Unpin' })).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('pin-warning.png') })

  await dialog.getByRole('button', { name: 'Remove' }).click()
  await expect(page.locator('[data-sonner-toast]').filter({ hasText: `Activity may not show that ${item.id} was removed: bus down` })).toBeVisible({ timeout: 15_000 })
  await page.screenshot({ path: test.info().outputPath('remove-warning.png') })
  const { items } = await alice.api.rpc<{ items: unknown[] }>('memory.search', { workspace_id: workspaces[0].id })
  expect(items).toEqual([])
  expect(errors).toEqual([])
})

test('an add whose Activity event failed says so in a warning toast', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  await page.route('**/api/v1/memory.add', async (route) => {
    const response = await route.fetch()
    const stored = await response.json()
    await route.fulfill({ response, json: { ...stored, warnings: [`Activity may not show that ${stored.item.id} was added: bus down`] } })
  })
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))
  await page.goto(`${alice.url}${alice.url.includes('?') ? '&' : '?'}page=memory`)

  const title = 'The CI runner needs Docker.'
  await page.getByRole('button', { name: 'Add note' }).click()
  const form = page.getByRole('region', { name: 'Add a note' })
  await form.getByLabel('Note', { exact: true }).fill(title)
  await form.getByRole('button', { name: 'Add note' }).click()
  await expect(form).toBeHidden()
  await expect(page.locator('[data-sonner-toast]').filter({ hasText: /Activity may not show that note-\w+ was added: bus down/ })).toBeVisible()
  await expect(page.getByRole('list', { name: 'Notes' }).getByRole('button', { name: title })).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('add-warning.png'), animations: 'disabled' })
  expect(errors).toEqual([])
})

test('the atlas follows file citations and replacements while the brief shows only included titles', async ({ page, aether }, info) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace_id = workspaces[0].id
  const add = (kind: string, text: string, params = {}) => alice.api.rpc<{ item: { id: string } }>('memory.add', { workspace_id, kind, text, ...params })
  const files = ['web/bun.lock']
  const old = await add('decision', 'Use npm in web/.')
  await add('preference', 'Use sentence case in the dashboard.')
  await add('decision', 'Keep search local to each workspace.\nThe index stays on the server.')
  await add('convention', 'Put accessible names on icon buttons.')
  await add('decision', 'Keep the command line output stable.\nScripts depend on the column order.')
  await add('gotcha', 'Rebuild the dashboard before running browser tests.\nThe CLI serves the copy embedded at build time.', { files })
  await add('decision', 'Use SQLite for full-text search.', { scope: 'member', pin: true })
  await add('convention', 'Run Bun commands from web/.\nUse bun install --frozen-lockfile to keep the lockfile intact.', { pin: true, files, supersedes: old.item.id })

  await page.goto(`${alice.url}&page=memory`)
  const shot = async (name: string) => {
    await page.screenshot({ path: info.outputPath(`${name}.png`), animations: 'disabled', scale: 'css' })
  }
  await expect(page.getByRole('button', { name: /Open pin from team brief \(Your pins\): Use SQLite/ })).toBeVisible()
  await expect(page.getByRole('button', { name: /Open pin from team brief \(Workspace pins\): Run Bun/ })).toBeVisible()
  await page.evaluate(() => document.fonts.ready)
  const panel = page.getByRole('tabpanel', { name: 'Overview' })
  expect(await panel.evaluate((el) => el.firstElementChild!.scrollWidth <= el.clientWidth)).toBe(true)
  await shot('overview')
  await page.getByRole('button', { name: 'Preview exact brief' }).scrollIntoViewIfNeeded()
  await shot('context')
  await page.getByRole('button', { name: 'Full map' }).click()
  await expect(page.getByRole('radio', { name: 'By file' })).toBeVisible()
  await shot('groups')
  await page.getByRole('radio', { name: 'By file' }).click()
  await shot('files')
  await page.getByRole('button', { name: 'web/bun.lock 2 notes' }).click()
  await shot('cluster')
  await page.getByRole('button', { name: 'Run Bun commands from web/. Convention' }).click()
  const related = page.getByRole('list', { name: 'Related notes' })
  await expect(related).toContainText('Earlier version')
  await expect(related).toContainText('web/bun.lock')
  await shot('connections')
  await related.getByRole('button', { name: 'Use npm in web/.', exact: true }).click()
  const detail = page.getByRole('dialog', { name: 'Use npm in web/.' })
  await expect(detail).toContainText('Superseded')
  await page.keyboard.press('Escape')
  await page.getByRole('tab', { name: 'Timeline' }).click()
  await expect(page.getByRole('radio', { name: 'Decisions' })).toBeVisible()
  await shot('timeline')
  await page.getByRole('tab', { name: 'List' }).click()
  await expect(page.getByRole('searchbox', { name: 'Search notes' })).toBeVisible()
})
