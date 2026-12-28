// Go to file, find in files and a file changed on disk under unsaved edits,
// through a real browser, gateway, server and session checkout.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('Files opens a file by name, finds text in every file, and asks before overwriting a newer file', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  cloudfield.installAgent(await memberID(alice), 'claude', 'while :; do sleep 1; done')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'claude', task: 'tidy the docs' })
  const at = { workspace_id: workspaces[0].id, run_id: run.id }
  const read = (path: string) =>
    alice.api.rpc<{ content: string; revision: string }>('files.read', { ...at, path }).then((file) => file, (err: Error) => ({ content: err.message, revision: '' }))
  await expect.poll(async () => (await read('README.md')).content, { timeout: 3 * 60 * 1000 }).toBe('# project\n')
  await alice.api.rpc('files.write', { ...at, path: 'app.ts', content: 'export const answer = 42 // TODO ship\n', revision: '' })
  const { run: { branch } } = await alice.api.rpc<{ run: { branch: string } }>('run.get', { run_id: run.id })

  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Files', exact: true }).click()
  await page.getByRole('combobox', { name: 'Location' }).click()
  await page.getByRole('option').and(page.getByTitle(branch, { exact: true })).click()
  const tabs = page.getByRole('tablist', { name: 'Open files' })
  await page.getByRole('tree').getByRole('treeitem', { name: 'README.md', exact: true }).click()
  await expect(tabs.getByRole('tab', { name: /README\.md/ })).toHaveClass(/italic/)

  // Go to file takes the name and opens the file as a kept tab.
  await page.keyboard.press('ControlOrMeta+P')
  const finder = page.getByRole('dialog', { name: 'Go to file' })
  await finder.getByRole('combobox').fill('app')
  await expect(finder.getByRole('option').first()).toContainText('app.ts')
  await page.keyboard.press('Enter')
  await expect(finder).toBeHidden()
  await expect(tabs.getByRole('tab', { name: /app\.ts/ })).not.toHaveClass(/italic/)
  await expect(page.locator('.cm-content')).toContainText('export const answer')

  // Search finds the line and opens it with the match selected.
  await page.keyboard.press('ControlOrMeta+Shift+F')
  const query = page.getByRole('searchbox', { name: 'Search in files' })
  await expect(query).toBeFocused()
  await query.fill('TODO')
  await expect(page.getByRole('status').filter({ hasText: '1 result in 1 file' })).toBeVisible()
  await page.getByRole('group', { name: 'app.ts' }).getByTitle('app.ts:1').click()
  await expect.poll(() => page.evaluate(() => document.getSelection()?.toString())).toBe('TODO')

  // An agent's write under unsaved edits asks; Save mine saves over it.
  await page.keyboard.press('End')
  await page.keyboard.type(' mine')
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeVisible()
  const disk = await read('app.ts')
  await alice.api.rpc('files.write', { ...at, path: 'app.ts', content: 'export const answer = 43\n', revision: disk.revision })
  await expect(page.getByText('This file changed on disk since you started editing.')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeHidden()
  await page.getByRole('button', { name: 'Compare', exact: true }).click()
  await expect(page.getByText('On disk, read-only')).toBeVisible()
  await expect(page.getByRole('textbox', { name: 'On disk' })).toContainText('answer = 43')
  await page.getByRole('button', { name: 'Save mine', exact: true }).click()
  await expect(page.getByText('This file changed on disk since you started editing.')).toBeHidden()
  await expect.poll(async () => (await read('app.ts')).content).toBe('export const answer = 42 // TODO ship mine\n')
})
