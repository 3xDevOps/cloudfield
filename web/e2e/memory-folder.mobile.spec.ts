// A phone opens Memory as files from the Memory list, exports the memory
// as a zip, and pushes a zip back with an edit and a new file: the edit is
// saved, the new file is kept apart for review. Data is made up.

import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { strFromU8, strToU8, unzipSync, zipSync } from 'fflate'
import { expect, test } from './mobile'
import { signInAdmin } from './harness/setup'
import { MemorySettings } from './pages/memory-settings'

test.use({ colorScheme: 'dark', serverOptions: { args: ['--assistant-memory', '--assistant-access', '--assistant-actions'] }, viewport: { width: 390, height: 844 } })

test('a phone exports its memory and pushes a zip with an edit and a new file', async ({ page, cloudfield }) => {
  const a = await cloudfield.member('member-a')
  await signInAdmin(a, cloudfield.server)
  const { entry } = await a.api.rpc<{ entry: { id: string } }>('assistant.memory.edit', { path: 'procedures/release.md', body: 'Tag after two green runs.', expected_version: 0 })
  await MemorySettings.open(page, a.url)

  await page.getByRole('list', { name: 'Memory as files' }).getByRole('button').tap()
  const section = page.locator('#memory-files')
  await expect(section.getByRole('heading', { name: 'Memory as files' })).toBeVisible()
  const download = page.waitForEvent('download')
  await section.getByRole('button', { name: 'Export as .zip' }).tap()
  const files = unzipSync(readFileSync(await (await download).path()))
  const release = strFromU8(files['procedures/release.md']!)

  const zip = join(mkdtempSync(join(tmpdir(), 'memory-folder-')), 'memory.zip')
  writeFileSync(zip, zipSync({
    'procedures/release.md': strToU8(release.replace('Tag after two green runs.', 'Tag after three green runs.')),
    'context/rollback.md': strToU8('---\n---\nRoll back before you debug.'),
  }))
  await section.getByTestId('memory-folder-picker').setInputFiles(zip)
  const dialog = page.getByRole('dialog', { name: 'Push a folder' })
  await expect(dialog.getByText('0 unchanged / 1 edit / 1 new / 0 refused')).toBeVisible()
  await expect(dialog.getByText('Tag after three green runs.')).toBeAttached()
  const push = dialog.getByRole('button', { name: 'Push' })
  await expect(push).toBeInViewport()
  await push.tap()

  await expect(section.getByText('Pushed: 1 edit saved, 1 new entry kept apart in Quarantined for your review.')).toBeVisible()
  const { entry: edited } = await a.api.rpc<{ entry: { body: string; source: string; trust: string } }>('assistant.memory.read', { id: entry.id })
  expect(edited).toMatchObject({ body: 'Tag after three green runs.', source: 'import', trust: 'person' })
  await section.getByRole('button', { name: 'Review 1 new entry' }).tap()
  await expect(page.getByRole('heading', { name: 'Quarantined', exact: true })).toBeVisible()
  const pushed = page.getByRole('button', { name: /context\/rollback\.md/ })
  await expect(pushed).toBeVisible()
  await expect(pushed).toContainText('from a pushed folder')
})
