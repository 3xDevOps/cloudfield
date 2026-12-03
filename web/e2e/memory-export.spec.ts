// Export and import on Settings → Memory against a real gateway and server:
// the downloaded file imports back as nothing new, a prepared file adds its
// items only after Import, and Cancel writes nothing. Data is synthetic.

import { createHash } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'
import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { seedWorkspace } from './harness/setup'

async function shot(page: Page, name: string) {
  const dir = process.env.EXPORT_SHOTS
  if (!dir) return
  const size = page.viewportSize()!
  await page.screenshot({ path: `${dir}/${name}-desktop.png` })
  await page.setViewportSize({ width: 430, height: 932 })
  await page.screenshot({ path: `${dir}/${name}-phone.png` })
  await page.setViewportSize(size)
}

const memoryPage = (url: string) => `${url}&page=settings&id=memory`

test('a downloaded export imports back on the same server as nothing new', async ({ page, aether }, testInfo) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  await alice.api.rpc('preference.add', { text: 'Prefer table output for lists' })
  await alice.api.rpc('preference.add', { text: 'Run the unit tests before saying done', workspace_id: workspaces[0].id })
  await alice.api.rpc('memory.add', { workspace_id: workspaces[0].id, kind: 'convention', text: 'Use bun in web/; never npm.' })
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(memoryPage(alice.url))
  const section = page.getByRole('region', { name: 'Export and import' })
  await expect(section).toContainText('One file with your preferences and the team-memory notes you typed')
  await shot(page, 'section')

  await section.getByRole('button', { name: 'Export…' }).click()
  const dialog = page.getByRole('dialog', { name: 'Export' })
  const sections = dialog.getByRole('list', { name: 'Sections' })
  await expect(sections.getByRole('listitem').filter({ hasText: 'Preferences' })).toContainText('2')
  await expect(sections.getByRole('listitem').filter({ hasText: 'Your team-memory notes' })).toContainText('1 in 1 workspace')
  await expect(dialog).toContainText('Never included: agent logins, tokens, signing keys, workspace secrets, notes other members wrote.')
  await expect(dialog).toContainText(/Secret scan: gitleaks\b.*, 0 items left out\./)
  await shot(page, 'export')

  const [download] = await Promise.all([page.waitForEvent('download'), dialog.getByRole('button', { name: /^Download cloudfield-export-\d{4}-\d{2}-\d{2}\.json/ }).click()])
  expect(download.suggestedFilename()).toMatch(/^cloudfield-export-\d{4}-\d{2}-\d{2}\.json$/)
  const saved = testInfo.outputPath(download.suggestedFilename())
  await download.saveAs(saved)
  const bytes = readFileSync(saved)
  const file = JSON.parse(bytes.toString()) as { format: string; preferences: unknown[]; notes: unknown[] }
  expect([file.format, file.preferences.length, file.notes.length]).toEqual(['cloudfield-export', 2, 1])
  await expect(section.getByRole('status')).toContainText(createHash('sha256').update(bytes).digest('hex'))

  await page.getByLabel('Export file to import').setInputFiles(saved)
  const preview = page.getByRole('dialog', { name: 'Import' })
  await expect(preview.getByRole('list', { name: 'Preferences' }).getByRole('listitem')).toHaveCount(2)
  await expect(preview.getByRole('list', { name: 'Team-memory notes' })).toContainText('already a note')
  await expect(preview.getByRole('list', { name: 'Preferences' })).toContainText('already saved')
  await expect(preview.getByRole('button', { name: 'Import 0 items' })).toBeDisabled()
  await preview.getByRole('button', { name: 'Cancel' }).click()
  await expect(preview).toBeHidden()
  expect(errors).toEqual([])
})

test('a prepared file adds its items only after Import, into the workspace it is mapped to', async ({ page, aether }, testInfo) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const prepared = testInfo.outputPath('cloudfield-export-2026-12-01.json')
  writeFileSync(prepared, `${JSON.stringify({
    format: 'cloudfield-export',
    version: 1,
    exported_at: '2026-12-01T10:00:00Z',
    server_version: 'v0.0.0-test',
    scan: { scanner: 'gitleaks', version: '8.30.1' },
    preferences: [
      { text: 'Prefer table output for lists', enabled: true, workspace: '' },
      { text: 'Use British spelling in docs', enabled: false, workspace: 'old-project' },
    ],
    notes: [{ workspace: 'old-project', kind: 'gotcha', text: 'Integration tests need Docker running.', files: [], scope: 'workspace', pinned_for_me: false }],
    left_out: [],
    never_included: ['agent logins'],
  }, null, 2)}\n`)
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(memoryPage(alice.url))
  const input = page.getByLabel('Export file to import')
  const preview = page.getByRole('dialog', { name: 'Import' })

  await input.setInputFiles(prepared)
  await expect(preview).toContainText('No workspace you reach has this name.')
  await expect(preview).toContainText('no workspace named "old-project" that you reach')
  await expect(preview.getByRole('button', { name: 'Import 1 item' })).toBeEnabled()
  await preview.getByRole('button', { name: 'Cancel' }).click()
  await expect(preview).toBeHidden()
  const untouched = await alice.api.rpc<{ preferences: unknown[] }>('preference.list', { include_disabled: true })
  expect(untouched.preferences).toEqual([])

  await input.setInputFiles(prepared)
  await preview.getByRole('combobox', { name: /“old-project”/ }).click()
  await page.getByRole('option', { name: 'project', exact: true }).click()
  await expect(preview.getByRole('button', { name: 'Import 3 items' })).toBeEnabled()
  await expect(preview).toContainText('Imported notes are yours, unpinned, and readable by everyone in their workspace.')
  await expect(preview.getByRole('list', { name: 'Preferences' })).toContainText('turned off')
  await shot(page, 'import-preview')
  await preview.getByRole('button', { name: 'Import 3 items' }).click()

  const done = page.getByRole('dialog', { name: 'Imported' })
  await expect(done).toContainText('Added 2 preferences and 1 note.')
  await shot(page, 'import-result')
  await done.getByRole('button', { name: 'Done' }).click()

  const list = page.getByRole('list', { name: 'Preferences' })
  await expect(list.getByRole('listitem')).toHaveCount(2)
  await expect(list.getByRole('listitem').filter({ hasText: 'Use British spelling in docs' })).toContainText('Imported')
  await shot(page, 'imported-list')
  const { preferences } = await alice.api.rpc<{ preferences: { text: string; enabled: boolean; workspace_id?: string; source: string }[] }>('preference.list', { include_disabled: true })
  expect(preferences.map((p) => [p.text, p.enabled, p.workspace_id ?? '', p.source]).sort()).toEqual([
    ['Prefer table output for lists', true, '', 'import'],
    ['Use British spelling in docs', false, workspaces[0].id, 'import'],
  ])
  const { items } = await alice.api.rpc<{ items: { body: string }[] }>('memory.search', { workspace_id: workspaces[0].id, words: 'Docker' })
  expect(items.map((n) => n.body)).toContain('Integration tests need Docker running.')
  expect(errors).toEqual([])
})
