#!/usr/bin/env bun
// features/export-and-import.md, the dashboard journey: export through the
// dialog and download, import that file back as nothing new, then import a
// prepared file that adds items after a workspace mapping, with second
// views through rpc and the CLI. Files live only in the run's files/.
// Run: control-cloudfield drive <run> drives/export-import.ts [--viewport phone]

import { createHash } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'

export default async function ({ page, open, step, shot, rpc, cli, file, note, expect, viewport, state }) {
  const phone = viewport === 'phone'
  const press = async (locator) => (phone ? locator.tap() : locator.click())
  // New texts per drive, so a re-run on the same instance tells its own items apart.
  const stamp = `${viewport} ${Date.now().toString(36)}`
  const kept = `Prefer table output for lists ${stamp}`
  const scoped = `Run the unit tests before saying done ${stamp}`
  const typed = `Use bun in web/; never npm. ${stamp}`
  const imported = `Use British spelling in docs ${stamp}`
  const importedNote = `Integration tests need Docker running. ${stamp}`
  const section = page.getByRole('region', { name: 'Export and import' })
  const audited = async (method) => (await rpc('audit.list', { limit: 200 })).entries.filter((e) => e.method === method)
  const choose = async () => {
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), press(section.getByRole('button', { name: 'Import…' }))])
    return chooser
  }

  await step('setup: two preferences over rpc and a note from the CLI', async () => {
    await rpc('preference.add', { text: kept })
    await rpc('preference.add', { text: scoped, workspace_id: state.workspace_id })
    const added = cli('memory', 'add', '--kind', 'convention', typed)
    if (added.code !== 0) throw new Error(`cloudfield memory add: ${added.stdout}${added.stderr}`)
  })

  await step('open Settings → Memory → Export and import', async () => {
    await open('page=settings&id=memory')
    await expect(section).toContainText('One file with your preferences and the team-memory notes you typed')
    await section.scrollIntoViewIfNeeded()
  })
  await shot('section')

  const dialog = page.getByRole('dialog', { name: 'Export' })
  await step('Export…: the dialog counts each section and names what it never includes', async () => {
    await press(section.getByRole('button', { name: 'Export…' }))
    const sections = dialog.getByRole('list', { name: 'Sections' })
    await expect(sections.getByRole('listitem').filter({ hasText: 'Preferences' })).toContainText(/\d+ preferences?/)
    await expect(sections.getByRole('listitem').filter({ hasText: 'Your team-memory notes' })).toContainText(/\d+ notes? in \d+ workspaces?/)
    await expect(dialog).toContainText('Never included: agent logins, tokens, signing keys, workspace secrets, notes other members wrote.')
    await expect(dialog).toContainText(/Secret scan: gitleaks\b.*, 0 items left out\./)
  })
  await shot('export-dialog')

  const saved = file(`export-${stamp.replace(' ', '-')}.json`)
  let sha = ''
  await step('Download: the browser saves the file and the section shows its SHA-256', async () => {
    await expect(dialog).toContainText(/cloudfield-export-\d{4}-\d{2}-\d{2}\.json · \d/)
    const button = dialog.getByRole('button', { name: 'Download', exact: true })
    const [download] = await Promise.all([page.waitForEvent('download'), press(button)])
    if (!/^cloudfield-export-\d{4}-\d{2}-\d{2}\.json$/.test(download.suggestedFilename())) throw new Error(`suggested ${download.suggestedFilename()}`)
    await download.saveAs(saved)
    const bytes = readFileSync(saved)
    sha = createHash('sha256').update(bytes).digest('hex')
    await expect(dialog).toBeHidden()
    await expect(section.getByRole('status')).toContainText(sha)
    const content = JSON.parse(bytes.toString())
    const texts = [...content.preferences.map((p) => p.text), ...content.notes.map((n) => n.text)]
    for (const want of [kept, scoped, typed]) if (!texts.includes(want)) throw new Error(`the file lacks ${JSON.stringify(want)}: ${JSON.stringify(texts)}`)
    note('export', { file: saved, sha256: sha, format: content.format, version: content.version, preferences: content.preferences.length, notes: content.notes.length })
  })
  await shot('export-saved')

  await step('second view: audit.list records the export with the file\'s SHA-256', async () => {
    await expect.poll(async () => (await audited('member.export')).some((e) => e.target === sha && e.outcome === 'ok')).toBe(true)
  })

  const preview = page.getByRole('dialog', { name: 'Import' })
  const before = (await rpc('preference.list', { include_disabled: true })).preferences.length
  await step('Import… the same file: every item is Already here, and there is no Import button', async () => {
    await (await choose()).setFiles(saved)
    await expect(preview).toContainText('Nothing new: every item is already here.')
    await expect(preview.getByRole('list', { name: 'Preferences' })).toContainText(/already here/i)
    await expect(preview.getByRole('list', { name: 'Team-memory notes' })).toContainText(/already here/i)
    await expect(preview.getByRole('button', { name: /^Import/ })).toHaveCount(0)
  })
  await shot('reimport-already-here')
  await step('close it; preference.list did not grow', async () => {
    await press(preview.getByRole('button', { name: 'Close', exact: true }))
    await expect(preview).toBeHidden()
    const after = (await rpc('preference.list', { include_disabled: true })).preferences.length
    if (after !== before) throw new Error(`preference.list went from ${before} to ${after}`)
  })

  const prepared = file(`prepared-${stamp.replace(' ', '-')}.json`)
  writeFileSync(prepared, `${JSON.stringify({
    format: 'cloudfield-export',
    version: 1,
    exported_at: '2026-12-01T10:00:00Z',
    server_version: 'v0.0.0-test',
    scan: { scanner: 'gitleaks', version: '8.30.1' },
    preferences: [
      { text: kept, enabled: true, workspace: '' },
      { text: imported, enabled: false, workspace: 'old-project' },
    ],
    notes: [
      { workspace: 'old-project', kind: 'gotcha', text: importedNote, files: ['Makefile'], scope: 'workspace', pinned_for_me: false },
      { workspace: 'docs', kind: 'convention', text: `Write guides in the second person. ${stamp}`, files: [], scope: 'workspace', pinned_for_me: false },
    ],
    left_out: [],
    never_included: ['agent logins'],
  }, null, 2)}\n`)
  note('prepared', prepared)

  await step('Import… a prepared file: map old-project to project, leave docs out', async () => {
    await (await choose()).setFiles(prepared)
    await expect(preview.getByRole('list', { name: 'Workspaces in the file' })).toContainText('No workspace you reach has this name.')
    await press(preview.getByRole('combobox', { name: /"old-project"/ }))
    await press(page.getByRole('option', { name: 'project', exact: true }))
    await press(preview.getByRole('combobox', { name: /"docs"/ }))
    await press(page.getByRole('option', { name: 'Leave its items out' }))
    const prefs = preview.getByRole('list', { name: 'Preferences' })
    await expect(prefs.getByRole('listitem').filter({ hasText: imported })).toContainText('New')
    await expect(prefs.getByRole('listitem').filter({ hasText: imported })).toContainText('Off')
    await expect(prefs.getByRole('listitem').filter({ hasText: kept })).toContainText('Already here')
    const notes = preview.getByRole('list', { name: 'Team-memory notes' })
    await expect(notes.getByRole('listitem').filter({ hasText: importedNote })).toContainText('New')
    await expect(notes).toContainText('Left out')
    await expect(notes).toContainText("you chose to leave this workspace's items out")
    await expect(preview).toContainText('Imported notes are yours, unpinned, and readable by everyone in their workspace.')
    await expect(preview.getByRole('button', { name: 'Import 2 items' })).toBeEnabled()
  })
  await shot('import-preview')

  await step('Import 2 items: the dialog becomes Imported with what was added', async () => {
    await press(preview.getByRole('button', { name: 'Import 2 items' }))
    const done = page.getByRole('dialog', { name: 'Imported' })
    await expect(done).toContainText('Added 1 preference and 1 note.')
    await expect(done.getByRole('list', { name: 'Preferences' }).getByRole('listitem').filter({ hasText: imported })).toContainText('Added')
  })
  await shot('import-result')

  await step('Close: the list labels the new preference Imported', async () => {
    const done = page.getByRole('dialog', { name: 'Imported' })
    await press(done.getByRole('button', { name: 'Close', exact: true }))
    await expect(done).toBeHidden()
    const row = page.getByRole('list', { name: 'Preferences' }).getByRole('listitem').filter({ hasText: imported })
    await expect(row).toContainText('Imported')
    await row.scrollIntoViewIfNeeded()
  })
  await shot('imported-label')

  await step('second views: preference.list, cloudfield memory search and audit.list', async () => {
    const { preferences } = await rpc('preference.list', { include_disabled: true })
    const got = preferences.find((p) => p.text === imported)
    note('imported_preference', got)
    if (!got || got.source !== 'import' || got.enabled !== false || got.workspace_id !== state.workspace_id) throw new Error(`preference.list: ${JSON.stringify(got)}`)
    const found = cli('memory', 'search', 'Docker')
    if (found.code !== 0 || !found.stdout.includes(importedNote.slice(0, 40))) throw new Error(`cloudfield memory search Docker: ${found.stdout}${found.stderr}`)
    note('memory_search', found.stdout)
    const sum = createHash('sha256').update(readFileSync(prepared)).digest('hex')
    await expect.poll(async () => (await audited('member.import')).some((e) => e.target === sum && e.outcome === 'ok')).toBe(true)
    note('audit_import', (await audited('member.import')).filter((e) => e.target === sum))
  })
}
