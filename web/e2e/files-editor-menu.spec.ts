// Word wrap and the editor's right-click menu, through a real browser,
// gateway, server and session checkout.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('the Files editor wraps long lines and answers a right click with text actions', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  cloudfield.installAgent(await memberID(alice), 'claude', 'while :; do sleep 1; done')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'claude', task: 'tidy the docs' })
  const at = { workspace_id: workspaces[0].id, run_id: run.id }
  const read = (path: string) =>
    alice.api.rpc<{ content: string }>('files.read', { ...at, path }).then((file) => file.content, (err: Error) => err.message)
  await expect.poll(() => read('README.md'), { timeout: 3 * 60 * 1000 }).toBe('# project\n')
  const content = `export const answer = 42\n// ${'a long comment '.repeat(30)}\n`
  await alice.api.rpc('files.write', { ...at, path: 'wide.ts', content, revision: '' })
  const { run: { branch } } = await alice.api.rpc<{ run: { branch: string } }>('run.get', { run_id: run.id })
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])

  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Files', exact: true }).click()
  await page.getByRole('combobox', { name: 'Location' }).click()
  await page.getByRole('option').and(page.getByTitle(branch, { exact: true })).click()
  await page.getByRole('tree').getByRole('treeitem', { name: 'wide.ts', exact: true }).click()
  const editor = page.locator('.cm-content')
  await expect(editor).toContainText('export const answer')

  // The header button and Alt+Z turn word wrap on and off.
  const wrap = page.getByRole('button', { name: 'Word wrap', exact: true })
  await expect(wrap).toHaveAttribute('aria-pressed', 'false')
  await expect(editor).not.toHaveClass(/cm-lineWrapping/)
  await wrap.click()
  await expect(wrap).toHaveAttribute('aria-pressed', 'true')
  await expect(editor).toHaveClass(/cm-lineWrapping/)
  await editor.click()
  await page.keyboard.press('Alt+z')
  await expect(editor).not.toHaveClass(/cm-lineWrapping/)

  // The right-click menu selects, copies, pastes, finds and wraps.
  const menu = page.getByRole('menu', { name: 'Text actions' })
  const choose = async (name: string) => {
    await editor.click({ button: 'right' })
    await menu.getByRole('menuitem', { name: new RegExp(`^${name}`) }).click()
    await expect(menu).toBeHidden()
  }
  await editor.click({ button: 'right' })
  await expect(menu.getByRole('menuitem', { name: /^Copy/ })).toBeDisabled()
  await expect(menu.getByRole('menuitem', { name: /^Undo/ })).toBeDisabled()
  await page.keyboard.press('Escape')
  await choose('Select all')
  await choose('Copy')
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(content)
  await page.evaluate(() => navigator.clipboard.writeText('export const answer = 43\n'))
  await choose('Paste')
  await expect(editor).toContainText('answer = 43')
  await expect(editor).not.toContainText('a long comment')
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeVisible()
  await choose('Undo')
  await expect(editor).toContainText('a long comment')
  await choose('Find and replace')
  await expect(page.getByRole('textbox', { name: 'Find', exact: true })).toBeFocused()
  await page.keyboard.press('Escape')
  await editor.click({ button: 'right' })
  await menu.getByRole('menuitemcheckbox', { name: /^Word wrap/ }).click()
  await expect(editor).toHaveClass(/cm-lineWrapping/)
  await expect(wrap).toHaveAttribute('aria-pressed', 'true')
})
