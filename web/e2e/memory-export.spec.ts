// Export and import on Settings → Memory against a real gateway and server:
// the downloaded file imports back as nothing new, a prepared file adds its
// items only after Import, Cancel writes nothing, a name two workspaces
// share is mapped by id, and a made-up sign-in leaves in an encrypted second
// file and comes back as an added login. Data is synthetic.

import { createHash } from 'node:crypto'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

/** Waits for every finite animation, such as a sheet sliding up, to end. */
async function settle(page: Page) {
  await page.evaluate(() => Promise.all(document.getAnimations().filter((a) => a.effect?.getTiming().iterations !== Infinity).map((a) => a.finished)))
}

/** prepare runs after each resize, which closes an open select. */
async function shot(page: Page, name: string, prepare = async () => {}, narrow = false) {
  const dir = process.env.EXPORT_SHOTS
  if (!dir) return
  const size = page.viewportSize()!
  const widths: [number, number, string][] = [[size.width, size.height, 'desktop'], [430, 932, 'phone']]
  if (narrow) widths.push([360, 780, 'phone-360'])
  for (const [width, height, suffix] of widths) {
    await page.setViewportSize({ width, height })
    await settle(page)
    await prepare()
    await settle(page)
    await page.screenshot({ path: `${dir}/${name}-${suffix}.png` })
  }
  await page.setViewportSize(size)
  await settle(page)
}

function exportFile(path: string, preferences: object[], notes: object[]) {
  writeFileSync(path, `${JSON.stringify({
    format: 'cloudfield-export',
    version: 1,
    exported_at: '2026-12-01T10:00:00Z',
    server_version: 'v0.0.0-test',
    scan: { scanner: 'gitleaks', version: '8.30.1' },
    preferences,
    notes,
    left_out: [],
    never_included: ['agent logins'],
  }, null, 2)}\n`)
}

const memoryPage = (url: string) => `${url}&page=settings&id=memory`

test('a downloaded export imports back on the same server as nothing new', async ({ page, cloudfield }, testInfo) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  await alice.api.rpc('preference.add', { text: 'Prefer table output for lists' })
  await alice.api.rpc('preference.add', { text: 'Run the unit tests before saying done', workspace_id: workspaces[0].id })
  await alice.api.rpc('memory.add', { workspace_id: workspaces[0].id, kind: 'convention', text: 'Use bun in web/; never npm.' })
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(memoryPage(alice.url))
  const section = page.getByRole('region', { name: 'Export and import' })
  await expect(section).toContainText('One file with your preferences, the team-memory notes you typed and your environment recipe')
  await shot(page, 'section', () => section.scrollIntoViewIfNeeded())

  await section.getByRole('button', { name: 'Export…' }).click()
  const dialog = page.getByRole('dialog', { name: 'Export' })
  const sections = dialog.getByRole('list', { name: 'Sections' })
  await expect(sections.getByRole('listitem').filter({ hasText: 'Preferences' })).toContainText('2 preferences')
  await expect(sections.getByRole('listitem').filter({ hasText: 'Your team-memory notes' })).toContainText('1 note in 1 workspace')
  await expect(dialog).toContainText('Never in the JSON file: agent logins, tokens, signing keys, workspace secrets, notes other members wrote.')
  await expect(dialog).toContainText(/Secret scan: gitleaks\b.*, 0 items left out\./)
  await expect(dialog).toContainText(/cloudfield-export-\d{4}-\d{2}-\d{2}\.json, \d+ B/)
  await shot(page, 'export', undefined, true)

  const [download] = await Promise.all([page.waitForEvent('download'), dialog.getByRole('button', { name: 'Download' }).click()])
  expect(download.suggestedFilename()).toMatch(/^cloudfield-export-\d{4}-\d{2}-\d{2}\.json$/)
  const saved = testInfo.outputPath(download.suggestedFilename())
  await download.saveAs(saved)
  const bytes = readFileSync(saved)
  const file = JSON.parse(bytes.toString()) as { format: string; preferences: unknown[]; notes: unknown[] }
  expect([file.format, file.preferences.length, file.notes.length]).toEqual(['cloudfield-export', 2, 1])
  await expect(section.getByRole('status')).toContainText(createHash('sha256').update(bytes).digest('hex'))
  await shot(page, 'section-saved', () => section.scrollIntoViewIfNeeded())

  const [chooser] = await Promise.all([page.waitForEvent('filechooser'), section.getByRole('button', { name: 'Import…' }).click()])
  await chooser.setFiles(saved)
  const preview = page.getByRole('dialog', { name: 'Import' })
  await expect(preview.getByRole('list', { name: 'Preferences' }).getByRole('listitem')).toHaveCount(2)
  await expect(preview.getByRole('list', { name: 'Team-memory notes' })).toContainText('Already here')
  await expect(preview.getByRole('list', { name: 'Preferences' }).getByRole('listitem').filter({ hasText: 'Already here' })).toHaveCount(2)
  await expect(preview).toContainText('Nothing new: every item is already here.')
  await expect(preview.getByRole('button', { name: /^Import/ })).toHaveCount(0)
  await preview.getByRole('button', { name: 'Close' }).click()
  await expect(preview).toBeHidden()

  const other = testInfo.outputPath('not-an-export.json')
  writeFileSync(other, '{"format":"something-else","version":1}\n')
  await page.getByLabel('Export file to import').setInputFiles(other)
  await expect(preview.getByRole('alert')).toHaveText('not a Cloudfield export file: its format is not "cloudfield-export"')
  await expect(preview.getByRole('button')).toHaveText(['Close'])
  await shot(page, 'import-error')
  await preview.getByRole('button', { name: 'Close' }).click()
  expect(errors).toEqual([])
})

test('a prepared file adds its items only after Import, into the workspace it is mapped to', async ({ page, cloudfield }, testInfo) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  await alice.api.rpc('preference.add', { text: 'Keep commit summaries under 60 characters' })
  const prepared = testInfo.outputPath('cloudfield-export-2026-12-01.json')
  exportFile(prepared, [
    { text: 'Prefer table output for lists', enabled: true, workspace: '' },
    { text: 'Use British spelling in docs', enabled: false, workspace: 'old-project' },
    { text: 'Keep commit summaries under 60 characters', enabled: true, workspace: '' },
  ], [
    { workspace: 'old-project', kind: 'gotcha', text: 'Integration tests need Docker running.', files: ['Makefile'], scope: 'workspace', pinned_for_me: false },
    { workspace: 'docs', kind: 'convention', text: 'Write guides in the second person.', files: [], scope: 'workspace', pinned_for_me: false },
  ])
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(memoryPage(alice.url))
  const input = page.getByLabel('Export file to import')
  const preview = page.getByRole('dialog', { name: 'Import' })

  await input.setInputFiles(prepared)
  await expect(preview).toContainText('No workspace you reach has this name.')
  await expect(preview.getByRole('list', { name: 'Team-memory notes' }).getByRole('listitem').filter({ hasText: 'Docker' })).toContainText('Choose it under Workspaces in the file.Needs a workspace')
  await expect(preview).toContainText('Choose a workspace for 2 names under Workspaces in the file to import their items.')
  await expect(preview.getByRole('button', { name: 'Import 1 item' })).toBeEnabled()
  await preview.getByRole('button', { name: 'Cancel' }).click()
  await expect(preview).toBeHidden()
  const untouched = await alice.api.rpc<{ preferences: unknown[] }>('preference.list', { include_disabled: true })
  expect(untouched.preferences).toHaveLength(1)

  await input.setInputFiles(prepared)
  await preview.getByRole('combobox', { name: /"old-project"/ }).click()
  await page.getByRole('option', { name: '"project"', exact: true }).click()
  await preview.getByRole('combobox', { name: /"docs"/ }).click()
  await page.getByRole('option', { name: 'Leave its items out' }).click()
  await expect(preview.getByRole('button', { name: 'Import 3 items' })).toBeEnabled()
  const docs = await alice.api.rpc<{ workspace: { id: string } }>('workspace.add', { name: 'docs', base_branch: 'main', environment: {} })
  await expect(preview.getByRole('list', { name: 'Preferences' })).toContainText('Already here')
  await expect(preview.getByRole('list', { name: 'Team-memory notes' })).toContainText('you chose to leave out workspace "docs"')
  await expect(preview).toContainText('Imported notes are yours, unpinned, and readable by everyone in their workspace.')
  await expect(preview.getByRole('list', { name: 'Preferences' })).toContainText('Off')
  await shot(page, 'import-preview')
  await preview.getByRole('button', { name: 'Import 3 items' }).click()

  const done = page.getByRole('dialog', { name: 'Imported' })
  await expect(done).toContainText('Added 2 preferences and 1 note.')
  await shot(page, 'import-result')
  await done.getByRole('button', { name: 'Close' }).click()

  const list = page.getByRole('list', { name: 'Preferences' })
  await expect(list.getByRole('listitem')).toHaveCount(3)
  await expect(list.getByRole('listitem').filter({ hasText: 'Use British spelling in docs' })).toContainText('Imported')
  await shot(page, 'imported-list')
  const { preferences } = await alice.api.rpc<{ preferences: { text: string; enabled: boolean; workspace_id?: string; source: string }[] }>('preference.list', { include_disabled: true })
  expect(preferences.map((p) => [p.text, p.enabled, p.workspace_id ?? '', p.source]).sort()).toEqual([
    ['Keep commit summaries under 60 characters', true, '', 'settings'],
    ['Prefer table output for lists', true, '', 'import'],
    ['Use British spelling in docs', false, workspaces[0].id, 'import'],
  ])
  const left = await alice.api.rpc<{ items: { body: string }[] }>('memory.search', { workspace_id: docs.workspace.id, words: 'second person' })
  expect(left.items.map((n) => n.body)).not.toContain('Write guides in the second person.')
  const { items } = await alice.api.rpc<{ items: { body: string }[] }>('memory.search', { workspace_id: workspaces[0].id, words: 'Docker' })
  expect(items.map((n) => n.body)).toContain('Integration tests need Docker running.')
  expect(errors).toEqual([])
})

test('a name two of your workspaces share is mapped to one of them by id', async ({ page, cloudfield }, testInfo) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const { workspace: twin } = await alice.api.rpc<{ workspace: { id: string } }>('workspace.add', { name: 'project', base_branch: 'release', environment: {} })
  const prepared = testInfo.outputPath('cloudfield-export-2026-12-01.json')
  exportFile(prepared, [], [{ workspace: 'project', kind: 'decision', text: 'Releases go out on Tuesdays.', files: [], scope: 'workspace', pinned_for_me: false }])
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(memoryPage(alice.url))
  await page.getByLabel('Export file to import').setInputFiles(prepared)
  const preview = page.getByRole('dialog', { name: 'Import' })
  const choice = page.getByRole('option', { name: `"project" (${twin.id}), release, Owner: you`, exact: true })
  await expect(preview).toContainText('2 workspaces you reach have this name. Choose one.')
  await expect(preview.getByRole('list', { name: 'Team-memory notes' })).toContainText('Needs a workspace')
  await expect(preview.getByRole('button', { name: 'Import', exact: true })).toBeDisabled()
  const open = async () => {
    if (await page.getByRole('listbox').count() === 0) await preview.getByRole('combobox', { name: /"project"/ }).click()
    await expect(choice).toContainText(twin.id)
  }
  await shot(page, 'mapping-duplicates', open)
  await open()
  await choice.click()
  await expect(preview.getByRole('combobox', { name: /"project"/ })).toHaveText(`"project" (${twin.id}), release, Owner: you`)
  await preview.getByRole('button', { name: 'Import 1 item' }).click()
  await expect(page.getByRole('dialog', { name: 'Imported' })).toContainText('Added 1 note.')
  const { items } = await alice.api.rpc<{ items: { body: string }[] }>('memory.search', { workspace_id: twin.id, words: 'Tuesdays' })
  expect(items.map((n) => n.body)).toEqual(['Releases go out on Tuesdays.'])
  expect(errors).toEqual([])
})

test('a sign-in leaves in an encrypted second file with a made passphrase and imports back as an added login', async ({ page, cloudfield }, testInfo) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const id = await memberID(alice)
  const login = path.join(cloudfield.server.memberHome(id), '.claude', '.credentials.json')
  mkdirSync(path.dirname(login), { recursive: true })
  writeFileSync(login, `${JSON.stringify({ claudeAiOauth: { refreshToken: 'made-up-refresh', subscriptionType: 'max' } })}\n`, { mode: 0o600 })
  await alice.api.rpc('preference.add', { text: 'Prefer table output for lists' })
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(memoryPage(alice.url))
  const section = page.getByRole('region', { name: 'Export and import' })
  await expect(section).toContainText('Last sign-ins export: none')

  await section.getByRole('button', { name: 'Export…' }).click()
  const dialog = page.getByRole('dialog', { name: 'Export' })
  await dialog.getByRole('checkbox', { name: /Sign-ins/ }).click()
  await expect(dialog.getByRole('list', { name: 'Sign-ins in the file' }).getByRole('listitem')).toHaveText(['claude / defaultsubscription, maxMoves'])
  await dialog.getByRole('button', { name: 'Make one for me' }).click()
  const words = (await dialog.getByText(/^[a-z]+(-[a-z]+){9}$/).textContent())!
  await shot(page, 'export-signins', undefined, true)
  const [readable] = await Promise.all([page.waitForEvent('download'), dialog.getByRole('button', { name: 'Download both files' }).click()])
  expect(readable.suggestedFilename()).toMatch(/^cloudfield-export-.*\.json$/)
  const [sealed] = await Promise.all([page.waitForEvent('download'), dialog.getByRole('button', { name: 'Save the sign-ins file' }).click()])
  expect(sealed.suggestedFilename()).toMatch(/^cloudfield-logins-.*\.age$/)
  await shot(page, 'export-signins-ready', undefined, true)
  await dialog.getByRole('button', { name: 'Done' }).click()
  await expect(section.getByRole('status')).toContainText('encrypted; age -d opens it too.')
  const file = testInfo.outputPath(sealed.suggestedFilename())
  await sealed.saveAs(file)
  const bytes = readFileSync(file)
  expect(bytes.toString()).toMatch(/^-----BEGIN AGE ENCRYPTED FILE-----\n/)
  expect(bytes.toString()).not.toContain('made-up-refresh')
  await expect(section.getByRole('status')).toContainText(createHash('sha256').update(bytes).digest('hex'))
  await expect(section).toContainText(/Last sign-ins export: .+, from a Cloudfield client/)
  await expect(section).not.toContainText(words)

  await page.getByLabel('Export file to import').setInputFiles(file)
  const preview = page.getByRole('dialog', { name: 'Import sign-ins' })
  await preview.getByLabel('Passphrase').fill(words)
  await preview.getByRole('button', { name: 'Preview' }).click()
  await expect(preview.getByRole('list', { name: 'Sign-ins in the file' }).getByRole('listitem')).toHaveText(['claude / importedsubscription; the file says maxWould add as login "imported"Moves'])
  await expect(preview.getByRole('status')).toHaveText('Import only a file you made: a sign-in from someone else runs your sessions on their account.')
  await shot(page, 'import-signins')
  await preview.getByRole('button', { name: 'Import 1 sign-in' }).click()
  const done = page.getByRole('dialog', { name: 'Imported sign-ins' })
  await expect(done).toContainText('Added as logins: imported (claude).')
  await shot(page, 'import-signins-done')
  await done.getByRole('button', { name: 'Close' }).click()
  await expect(section).toContainText(/Last sign-ins import: .+, from a Cloudfield client/)
  const { logins } = await alice.api.rpc<{ logins: { name: string }[] }>('agent.login.list', { agent: 'claude' })
  expect(logins.map((l) => l.name)).toContain('imported')
  expect(errors).toEqual([])
})
