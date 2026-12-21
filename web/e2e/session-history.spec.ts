// What a dashboard shows of a long-lived server, against a real server and
// gateway: every count is the server's, and every session is one control
// away, though a load reads only the open sessions and a page of finished
// ones. The sessions are answered in the browser (session-history.ts).

import type { Page } from '@playwright/test'
import { type Aether, expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'
import { type History, history, serveHistory } from './session-history'

async function setUp(page: Page, aether: Aether, query = ''): Promise<{ data: History; asked: Record<string, unknown>[] }> {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('billing'), 'billing')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const data = history(workspaces[0].id, await memberID(alice))
  const asked: Record<string, unknown>[] = []
  await serveHistory(page, data, asked)
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(alice.url + query)
  return { data, asked }
}

/** The number a control names, as in "Show older (961)" or "296 finished". */
const count = async (control: ReturnType<Page['getByRole']>) => Number(/\d[\d,]*/.exec((await control.textContent()) ?? '')![0].replace(',', ''))

test('the Board counts every finished row and reads older ones on request', async ({ page, aether }) => {
  const { asked } = await setUp(page, aether)
  const finished = page.getByRole('region', { name: 'Finished' })
  const older = finished.getByRole('button', { name: /^Show older \(\d+\)$/ })
  await expect(older).toBeVisible()
  expect(asked[0]).toEqual({ top_level: true, ancestors: true })

  // 1,160 finished rows and the success awaiting review: the header counts them all, past 99 as 99+, the footer the ones not read.
  await expect(finished.getByRole('heading', { name: /^Finished\s*99\+$/ })).toBeVisible()
  await expect(older).toHaveText('Show older (961)')
  // A subsession is counted on its lead's card, never a card of its own.
  await expect(finished.getByText(/^Port .* batch \d+$/)).toHaveCount(0)
  const lead = page.getByRole('region', { name: 'Working' }).getByRole('article').filter({ hasText: 'Lead the billing migration' })
  await expect(lead.getByText('300 subsessions')).toBeVisible()
  await expect(lead.getByRole('img', { name: '4 working' })).toBeVisible()
  await expect(lead.getByRole('img', { name: '6 failed' })).toBeVisible()
  await expect(lead.getByRole('img', { name: '290 done' })).toBeVisible()

  await older.click()
  await expect(older).toHaveText('Show older (861)')
  await expect(finished.getByRole('heading', { name: /^Finished\s*99\+$/ })).toBeVisible()

  await finished.getByRole('button', { name: 'Show archived (60)' }).click()
  await expect(finished.getByRole('heading', { name: /^Archived\s*60$/ })).toBeVisible()
  await expect(finished.getByRole('article').filter({ hasText: 'Retire the ledger export shim v60' })).toBeVisible()
  await expect(finished.getByRole('button', { name: 'Back to Finished' })).toBeVisible()
  expect(asked.at(-1)).toMatchObject({ archived: true, top_level: true })
})

test('the sidebar lists a lead\'s finished subsessions a page at a time', async ({ page, aether }) => {
  await setUp(page, aether)
  const sessions = page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('region', { name: 'Sessions' })
  await expect(sessions.getByRole('button', { name: /^Finished\s*1160$/ })).toBeVisible()
  await expect(sessions.getByRole('button', { name: 'Show older (961)' })).toBeVisible()

  const lead = sessions.getByRole('list', { name: 'Sessions in Lead the billing migration' })
  await expect(sessions.getByRole('button', { name: /Lead the billing migration · .*300 subsessions \/ 4 working \/ 6 failed \/ 290 done/ })).toBeVisible()
  await lead.getByRole('button', { name: '296 finished' }).click()
  await expect(lead.getByRole('button', { name: 'Show older (196)' })).toBeVisible()
  await expect(lead.getByRole('button', { name: /Port ledger export batch 1 / })).toBeVisible()
  // The page starts with the subsessions that failed, however old: each is a row of its own above the finished ones.
  await expect(lead.getByRole('button', { name: /Port .* batch 258 / })).toBeVisible()
  await lead.getByRole('button', { name: 'Show older (196)' }).click()
  await expect(lead.getByRole('button', { name: 'Show older (96)' })).toBeVisible()
})

test('the Map counts each family\'s subsessions and reads them from the family', async ({ page, aether }) => {
  await setUp(page, aether)
  // The view is kept per workspace, so it is chosen once the load has named one.
  await expect(page.getByRole('region', { name: 'Finished' }).getByRole('button', { name: /^Show older/ })).toBeVisible()
  await page.getByRole('tab', { name: 'Map' }).click()
  await expect(page.getByRole('tab', { name: 'Map' })).toHaveAttribute('aria-selected', 'true')
  const family = page.getByRole('group', { name: 'Session with subsessions: Lead the billing migration, 300 subsessions' })
  // Opening the Map reads the newest page of subsessions across the families in view.
  await expect(family.getByRole('button', { name: 'Show older (196)' })).toBeVisible()
  await expect(family.getByRole('article')).toHaveCount(105)
  await expect(page.getByRole('heading', { name: /^Sessions \d+ shown$/ })).toBeVisible()
  // Every failure in the workspace is counted, and read ahead of the successes: 44 rows and the lead's 6 subsessions.
  await expect(page.getByRole('button', { name: '50 failed' })).toBeVisible()
  const shown = await count(page.getByRole('heading', { name: /^Sessions \d+ shown$/ }))

  await family.getByRole('button', { name: 'Show older (196)' }).click()
  await expect(family.getByRole('button', { name: 'Show older (96)' })).toBeVisible()
  await expect(page.getByRole('heading', { name: `Sessions ${shown + 100} shown` })).toBeVisible()
})

test('a conflict chip lists every shared file, past the first ones the overlap list names', async ({ page, aether }) => {
  await setUp(page, aether)
  const card = page.getByRole('region', { name: 'Working' }).getByRole('article').filter({ hasText: 'Cache the pricing table per region' })
  await card.getByRole('button', { name: '1 overlap' }).click()
  const shared = page.getByRole('dialog', { name: 'Shared files' })
  const table = shared.getByRole('region', { name: 'Shared files by session' })
  const path = 'internal/billing/ledger/export_00000.go'
  await expect(table.getByRole('button', { name: `Open ${path} in this session’s changes` })).toBeVisible()
  await expect(table.getByRole('button', { name: `Open ${path} in admin’s changes` })).toBeVisible()
  // The pair's own read names all 400 shared files; the overlap list names 3.
  await expect(table.getByRole('button', { name: /in admin’s changes$/ })).toHaveCount(400)
  await expect(shared.getByText(/^Showing \d+ of 400 shared files$/)).toHaveCount(0)
  await expect(shared.getByText('aether/run-lead')).toBeVisible()
  await expect(shared.getByRole('button', { name: 'Open in Overlaps' })).toBeVisible()
})

test('search and a link reach a finished session the load left out', async ({ page, aether }) => {
  const { data } = await setUp(page, aether)
  const old = data.runs.find((run) => run.id === 'run-done-1100')!
  await expect(page.getByRole('region', { name: 'Finished' }).getByRole('button', { name: /^Show older/ })).toBeVisible()
  await page.getByRole('button', { name: 'Search', exact: true }).click()
  const palette = page.getByRole('dialog', { name: 'Command Palette' })
  await palette.getByRole('combobox').fill('regression #2900')
  await expect(palette.getByRole('option', { name: new RegExp(old.title) })).toBeVisible()
  await page.keyboard.press('Escape')
  // A hit belongs to the palette: the list behind it gains no row from typing.
  await expect(page.getByRole('region', { name: 'Finished' }).getByText(old.title)).toHaveCount(0)

  // A subsession opened by its link comes with the lead it sits under, so no list gains a stray row.
  await page.goto(`${new URL(page.url()).origin}/?run=run-lead-done-250`)
  await expect(page.getByRole('heading', { name: 'Port tax tables batch 251', exact: true })).toBeVisible()
  await expect(page.getByRole('navigation', { name: 'Session lineage' }).getByRole('button', { name: 'Lead the billing migration' })).toBeVisible()
  const sessions = page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('region', { name: 'Sessions' })
  await expect(sessions.getByRole('button', { name: /^Finished\s*1160$/ })).toBeVisible()
})
