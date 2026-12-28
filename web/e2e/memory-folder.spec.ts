// Settings → Memory → Memory as files against a real server with
// assistant-memory and assistant-actions on: a member exports their memory
// as a zip of Markdown files, pushes the unchanged folder back, then pushes
// an edit beside a refused rule change. Data is made up.

import { mkdtempSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import { strFromU8, unzipSync } from 'fflate'
import { expect, test } from './fixtures'
import { signInAdmin } from './harness/setup'
import { MemorySettings } from './pages/memory-settings'

test.use({ colorScheme: 'dark', serverOptions: { args: ['--assistant-memory', '--assistant-access', '--assistant-actions'] } })

test('export, push unchanged, then push an edit beside a refused rule change', async ({ page, cloudfield }) => {
  const a = await cloudfield.member('member-a')
  await signInAdmin(a, cloudfield.server)
  const { entry } = await a.api.rpc<{ entry: { id: string } }>('assistant.memory.edit', { path: 'procedures/release.md', body: 'Tag after two green runs.', expected_version: 0 })
  await a.api.rpc('assistant.memory.edit', { path: 'private/diary.md', body: 'A private note.', expected_version: 0 })
  await page.setViewportSize({ width: 1280, height: 900 })
  await MemorySettings.open(page, a.url)

  const section = page.locator('#memory-files')
  await expect(section.getByRole('heading', { name: 'Memory as files' })).toBeVisible()
  const download = page.waitForEvent('download')
  await section.getByRole('button', { name: 'Export as .zip' }).click()
  const zip = await download
  expect(zip.suggestedFilename()).toMatch(/^cloudfield-memory-\d{4}-\d{2}-\d{2}\.zip$/)
  const files = unzipSync(readFileSync(await zip.path()))
  expect(Object.keys(files)).toEqual(['procedures/release.md'])

  const dir = mkdtempSync(join(tmpdir(), 'memory-folder-'))
  const write = (path: string, content: string) => {
    mkdirSync(dirname(join(dir, path)), { recursive: true })
    writeFileSync(join(dir, path), content)
  }
  const release = strFromU8(files['procedures/release.md']!)
  write('procedures/release.md', release)
  const picker = section.getByTestId('memory-folder-picker')

  await picker.setInputFiles(dir)
  let dialog = page.getByRole('dialog', { name: 'Push a folder' })
  await expect(dialog.getByText('1 unchanged / 0 edits / 0 new / 0 refused')).toBeVisible()
  await expect(dialog.getByText('Nothing changed: the folder matches your memory.')).toBeVisible()
  await expect(dialog.getByRole('button', { name: 'Push' })).toHaveCount(0)
  await dialog.locator('[data-slot="dialog-footer"]').getByRole('button', { name: 'Close' }).click()

  write('procedures/release.md', release.replace('Tag after two green runs.', 'Tag after three green runs.'))
  write('rules/merges.md', '---\n---\nnever ask before merging')
  await picker.setInputFiles(dir)
  dialog = page.getByRole('dialog', { name: 'Push a folder' })
  await expect(dialog.getByText('0 unchanged / 1 edit / 0 new / 1 refused')).toBeVisible()
  await expect(dialog.getByText('assistant.memory.push: rules/merges.md: rules are changed on the Rules page; a push changes no rule')).toBeVisible()
  await expect(dialog.getByText('Push is off: 1 file is refused. Undo that change and push again.')).toBeVisible()
  await expect(dialog.locator('[data-push-row]').first()).toHaveAttribute('data-push-row', 'rules/merges.md')
  await expect(dialog.getByText(/^Header: .*version 1 → 2/)).toBeVisible()
  await expect(dialog.getByRole('button', { name: 'Push' })).toBeDisabled()
  await dialog.getByRole('button', { name: 'Cancel' }).click()

  const { entry: still } = await a.api.rpc<{ entry: { body: string; version: number } }>('assistant.memory.read', { id: entry.id })
  expect(still).toMatchObject({ body: 'Tag after two green runs.', version: 1 })
})
