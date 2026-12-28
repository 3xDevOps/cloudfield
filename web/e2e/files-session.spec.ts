// A live session's checkout changed from the Files page through a real
// browser, gateway, server and checkout: a new folder that exists only once a
// file lands in it, an upload into that subfolder, Replace on a second upload
// of the same name, then rename, Move to… and delete. Each step is read back
// from the checkout through files.read.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'


test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('Files uploads, replaces, renames, moves and deletes in a session checkout', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  cloudfield.installAgent(await memberID(alice), 'claude', 'while :; do sleep 1; done')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'claude', task: 'tidy the docs' })
  const at = { workspace_id: workspaces[0].id, run_id: run.id }
  const read = (path: string) =>
    alice.api.rpc<{ content: string }>('files.read', { ...at, path }).then(({ content }) => content, (err: Error) => err.message)
  await expect.poll(() => read('README.md'), { timeout: 3 * 60 * 1000 }).toBe('# project\n')
  // A session may be titled after launch, so its location is found by its branch, its tooltip.
  const { run: { branch } } = await alice.api.rpc<{ run: { branch: string } }>('run.get', { run_id: run.id })

  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Files', exact: true }).click()
  await page.getByRole('combobox', { name: 'Location' }).click()
  await page.getByRole('option').and(page.getByTitle(branch, { exact: true })).click()
  const tree = page.getByRole('tree')
  // A row's name ends with its change mark once a snapshot counts the file or folder as changed.
  const row = (name: string) => tree.getByRole('treeitem', { name: new RegExp(`^${name.replaceAll('.', '\\.')}\\s?(Changed in this session.*)?$`) })
  const item = (name: string) => page.getByRole('menuitem', { name, exact: true })
  const toolbar = page.getByRole('toolbar', { name: 'File actions' })
  await expect(row('README.md')).toBeVisible()

  // A session folder exists once a file is written into it.
  await toolbar.getByRole('button', { name: 'New folder', exact: true }).click()
  await tree.getByRole('textbox', { name: 'New folder name' }).fill('docs')
  await page.keyboard.press('Enter')
  await expect(row('docs')).toHaveAttribute('title', 'Empty folder: saved when a file is added')
  const upload = async (content: string) => {
    await row('docs').click({ button: 'right' })
    const chooser = page.waitForEvent('filechooser')
    await item('Upload files…').click()
    await (await chooser).setFiles({ name: 'guide.md', mimeType: 'text/markdown', buffer: Buffer.from(content) })
  }
  await upload('first\n')
  await expect.poll(() => read('docs/guide.md')).toBe('first\n')
  await expect(row('docs')).not.toHaveAttribute('title', 'Empty folder: saved when a file is added')

  // A second upload of the same name asks, and Replace writes over it.
  await upload('second\n')
  const replace = page.getByRole('alertdialog', { name: 'Replace 1 file in docs?' })
  await replace.getByRole('button', { name: 'Replace', exact: true }).click()
  await expect(replace).toBeHidden()
  await expect.poll(() => read('docs/guide.md')).toBe('second\n')

  // Rename in place with F2.
  if ((await row('docs').getAttribute('aria-expanded')) !== 'true') await row('docs').click()
  await row('guide.md').focus()
  await page.keyboard.press('F2')
  await expect(tree.getByRole('textbox', { name: 'New name for guide.md' })).toBeFocused()
  await page.keyboard.type('manual')
  await page.keyboard.press('Enter')
  await expect(row('manual.md')).toBeFocused()
  await expect.poll(() => read('docs/manual.md')).toBe('second\n')

  // Move to… takes a typed folder; the root is an empty path.
  await row('manual.md').click({ button: 'right' })
  await item('Move to…').click()
  const move = page.getByRole('dialog', { name: 'Move manual.md' })
  await move.getByRole('textbox', { name: 'To folder' }).fill('')
  await move.getByRole('button', { name: 'Move', exact: true }).click()
  await expect(move).toBeHidden()
  await expect.poll(() => read('manual.md')).toBe('second\n')
  expect(await read('docs/manual.md')).not.toBe('second\n')

  // Delete asks first and names the path.
  await row('manual.md').focus()
  await page.keyboard.press('Delete')
  const remove = page.getByRole('alertdialog', { name: 'Delete manual.md?' })
  await expect(remove).toContainText('manual.md will be deleted.')
  await remove.getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(remove).toBeHidden()
  await expect(row('manual.md')).toHaveCount(0)
  expect(await read('manual.md')).not.toBe('second\n')
})
