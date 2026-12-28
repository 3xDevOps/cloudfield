// Home's Overlaps view against a real server and gateway. Two live sessions
// that change the same files cannot be launched without Docker, so their
// records, `run.overlaps` and their `run.diff` snapshots are answered in the
// browser the way the server answers them (session-history.ts); what this
// tests is what the dashboard does with those answers.

import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'
import { history, serveHistory } from './session-history'

test('a file two live sessions change shows in Overlaps, and opening it shows both sessions', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('billing'), 'billing')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const data = history(workspaces[0].id, await memberID(alice))
  await serveHistory(page, data)
  const [[api, search]] = data.overlaps
  const shared = 'internal/billing/ledger/export_00001.go'
  const sizes: Record<string, [number, number]> = { [api.id]: [12, 3], [search.id]: [4, 1] }
  await page.route('**/api/v1/workspace.timeline', (route) => {
    const query = route.request().postDataJSON() as { run_id?: string; types?: string[] }
    const size = query.run_id ? sizes[query.run_id] : undefined
    const events = size && query.types?.includes('run.diff') ? [{
      id: `diff-${query.run_id}`, seq: 1, time: new Date().toISOString(), workspace_id: workspaces[0].id, run_id: query.run_id, actor_id: '', type: 'run.diff',
      payload: { files: ['00000', '00001', '00002'].map((n, i) => ({ path: `internal/billing/ledger/export_${n}.go`, additions: i === 1 ? size[0] : 1, deletions: i === 1 ? size[1] : 0 })) },
    }] : []
    return route.fulfill({ json: { events, next_seq: 2, more: false } })
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(alice.url)
  // The view is kept per workspace, so it is picked once the load has named one; Home's columns show before that.
  await expect(page.getByRole('main').getByRole('button', { name: 'billing', exact: true })).toBeVisible()

  await page.getByRole('tab', { name: 'Overlaps' }).click()
  await expect(page.getByRole('heading', { name: /files are changed by more than one live session$/ })).toBeVisible()
  const table = page.getByRole('region', { name: 'Shared files by session' })
  await expect(table.getByRole('button', { name: `${api.title} changes ${shared}` })).toContainText('+12')
  await expect(table.getByRole('button', { name: `${search.title} changes ${shared}` })).toContainText('+4')

  await table.getByRole('button', { name: new RegExp(`^${shared.replaceAll('.', '\\.')}`) }).click()
  const panel = page.getByRole('complementary', { name: 'Shared file' })
  await expect(panel.getByRole('article', { name: api.title })).toBeVisible()
  await expect(panel.getByRole('article', { name: search.title })).toBeVisible()
  await panel.getByRole('article', { name: search.title }).getByRole('button', { name: 'Open in Changes' }).click()
  await expect(page).toHaveURL(new RegExp(`${search.id}.*changes`))
})
