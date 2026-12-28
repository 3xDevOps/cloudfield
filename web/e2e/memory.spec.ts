// Next session prints what the real server's memory.brief answers, so a
// note pinned from the composer shows there only once the server stored it
// and fitted the pin into its budget.

import { expect, test } from './fixtures'
import { seedWorkspace } from './harness/setup'

test('a note added and pinned on the Memory page enters the brief', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Memory', exact: true }).click()

  const title = 'Use bun in web/; never npm.'
  await page.getByRole('button', { name: 'Add note' }).click()
  const form = page.getByRole('dialog', { name: 'New note' })
  await form.getByRole('radiogroup', { name: 'Kind' }).getByRole('radio', { name: 'Convention' }).click()
  await form.getByRole('textbox', { name: 'Title' }).fill(title)
  await form.getByRole('textbox', { name: 'Details' }).fill('The lockfile is bun.lock.')
  await form.getByRole('checkbox', { name: 'Pin' }).check()
  await form.getByRole('button', { name: 'Add note' }).click()
  await expect(form).toBeHidden()

  const note = page.getByRole('list', { name: 'Conventions' }).getByRole('article').filter({ hasText: title })
  await expect(note).toContainText('Typed by you')
  await expect(note.getByRole('button', { name: 'Unpin' })).toBeVisible()
  await note.getByRole('button', { name: title }).click()
  await expect(page.getByRole('complementary', { name: 'Note' })).toContainText('Pinned by you')

  await page.getByRole('radiogroup', { name: 'Memory view' }).getByRole('radio', { name: 'Next session' }).click()
  await page.getByRole('radio', { name: 'Exact text' }).click()
  const brief = page.getByRole('region', { name: 'Brief', exact: true }).locator('pre')
  await expect(brief).toContainText(/- note-\w+ convention \(.+\): Use bun in web\/; never npm\./)
  const { text } = await alice.api.rpc<{ text: string }>('memory.brief', { workspace_id: workspaces[0].id })
  expect(await brief.textContent()).toBe(text)
  expect(errors).toEqual([])
})

// The server stores the pin and the removal; the route stands in for an
// event publish that failed after the write, which a stock server cannot be
// made to do, by adding the warning the server answers with then.
test('a pin and a removal whose Activity event failed say so beside the action', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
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
  const panel = page.getByRole('complementary', { name: 'Note' })
  await panel.getByRole('button', { name: 'Pin', exact: true }).click()
  await expect(panel.getByRole('status')).toHaveText(`Pinned Activity may not show that ${item.id} was pinned: bus down`)
  await expect(panel.getByRole('button', { name: 'Unpin' })).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('pin-warning.png') })

  await panel.getByRole('button', { name: 'Remove' }).click()
  await expect(page.locator('[data-sonner-toast]').filter({ hasText: `Activity may not show that ${item.id} was removed: bus down` })).toBeVisible({ timeout: 15_000 })
  await page.screenshot({ path: test.info().outputPath('remove-warning.png') })
  const { items } = await alice.api.rpc<{ items: unknown[] }>('memory.search', { workspace_id: workspaces[0].id })
  expect(items).toEqual([])
  expect(errors).toEqual([])
})

test('an add whose Activity event failed says so in a warning toast', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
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
  const form = page.getByRole('dialog', { name: 'New note' })
  await form.getByRole('textbox', { name: 'Title' }).fill(title)
  await form.getByRole('button', { name: 'Add note' }).click()
  await expect(form).toBeHidden()
  await expect(page.locator('[data-sonner-toast]').filter({ hasText: /Activity may not show that note-\w+ was added: bus down/ })).toBeVisible()
  await expect(page.getByRole('list', { name: 'Notes' }).getByRole('button', { name: title })).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('add-warning.png'), animations: 'disabled' })
  expect(errors).toEqual([])
})

test('the map joins notes to where they came from, a note shows what it shares, and the brief shows only included titles', async ({ page, cloudfield }, info) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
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
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  await shot('notes')
  await page.getByRole('button', { name: 'Group by Kind' }).click()
  await page.getByRole('menuitemradio', { name: 'File' }).click()
  await expect(page.getByRole('list', { name: 'web/bun.lock' }).getByRole('article')).toHaveCount(2)
  await shot('files')

  await page.getByRole('radiogroup', { name: 'Memory view' }).getByRole('radio', { name: 'Map' }).click()
  await expect(page.getByRole('radio', { name: 'Topic and file' })).toBeVisible()
  await shot('map')
  await page.getByRole('button', { name: /^Run Bun commands from web\// }).click()
  const panel = page.getByRole('complementary', { name: 'Note' })
  const related = panel.getByRole('list', { name: 'Related notes' })
  await expect(related).toContainText('Earlier version')
  await expect(related).toContainText('web/bun.lock')
  await shot('connections')
  await related.getByRole('button', { name: 'Use npm in web/.', exact: true }).click()
  await expect(panel.getByRole('heading', { name: 'Use npm in web/.' })).toBeVisible()
  await expect(panel).toContainText('Superseded')

  await page.getByRole('radiogroup', { name: 'Memory view' }).getByRole('radio', { name: 'Next session' }).click()
  await expect(page.getByRole('region', { name: 'Brief', exact: true })).toContainText('Run Bun commands from web/.')
  await expect(page.getByRole('region', { name: 'Brief', exact: true })).not.toContainText('Keep search local to each workspace.')
  await shot('next-session')
  await page.getByRole('radiogroup', { name: 'Memory view' }).getByRole('radio', { name: 'Notes' }).click()
  await expect(page.getByRole('searchbox', { name: 'Search notes' })).toBeVisible()
})
