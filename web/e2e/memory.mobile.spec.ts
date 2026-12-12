import { expect, test } from './fixtures'
import { seedWorkspace } from './harness/setup'

test('a new note leaves the phone filter strip where the reader scrolled it', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  await page.goto(`${alice.url}&page=memory&id=list`)
  const filters = page.getByRole('radiogroup', { name: 'Show' })
  await expect(filters.getByRole('radio', { name: 'All 0' })).toBeVisible()
  const last = filters.getByRole('radio', { name: 'Superseded' })
  await last.scrollIntoViewIfNeeded()
  await expect(last).toBeInViewport({ ratio: 0.95 })

  await alice.api.rpc('memory.add', { workspace_id: workspaces[0].id, kind: 'decision', text: 'Keep the CLI output stable.' })
  await expect(filters.getByRole('radio', { name: 'All 1' })).toBeChecked()
  await expect(last).toBeInViewport({ ratio: 0.95 })
})
