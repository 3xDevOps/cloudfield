import { expect, test } from './fixtures'
import { seedWorkspace } from './harness/setup'

test('a phone opens a note in a sheet with every action, and a new note lands in its fold', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  await page.goto(`${alice.url}&page=memory&id=list`)
  await expect(page.getByRole('heading', { name: 'No notes yet' })).toBeVisible()

  await alice.api.rpc('memory.add', { workspace_id: workspaces[0].id, kind: 'decision', text: 'Keep the CLI output stable.' })
  const show = page.getByRole('radiogroup', { name: 'Show' })
  await expect(show.getByRole('radio', { name: 'All 1' })).toBeChecked()
  await page.getByRole('list', { name: 'Decisions' }).getByRole('button', { name: 'Keep the CLI output stable.' }).tap()
  const sheet = page.getByRole('dialog', { name: 'Note' })
  await expect(sheet.getByRole('heading', { name: 'Keep the CLI output stable.' })).toBeVisible()
  for (const name of ['Pin', 'Replace…', 'Remove']) await expect(sheet.getByRole('button', { name, exact: true })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
})
