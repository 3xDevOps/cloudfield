// The mobile file browser swaps the tree and the editor in place, both kept
// mounted, so another file can be opened without losing the editor. Every control here
// is reached by tap: the phone has no mouse, and a control that only answers
// mouse events would still pass a click-driven test.

import { seedWorkspace } from './harness/setup'
import { expect, test } from './mobile'

test('mobile Files opens a second file from the tree swapped in for the editor', async ({
  page,
  cloudfield,
}) => {
  const alice = await cloudfield.member('alice')
  // seedRepo provides two committed text files: README.md and agent.sh.
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)

  await page.goto(alice.url)

  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'More' }).tap()
  await page.getByRole('dialog', { name: 'More' }).getByRole('button', { name: 'Files', exact: true }).tap()
  await expect(page.getByRole('dialog', { name: 'More' })).toBeHidden()

  await expect(page.getByRole('heading', { name: 'Files', exact: true })).toBeAttached()
  const tree = page.getByRole('complementary', { name: 'Files' })
  const readme = tree.getByRole('treeitem', { name: 'README.md', exact: true })
  await expect(readme).toBeVisible()
  expect((await readme.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(40)
  await readme.tap()

  const viewer = page.getByRole('article')
  await expect(viewer.locator('header')).toContainText('README.md')
  await expect(viewer.getByRole('heading', { name: 'project', exact: true })).toBeVisible()
  await expect(tree).toBeHidden()
  const browse = viewer.getByRole('button', { name: 'Files', exact: true })
  expect((await browse.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(40)
  await browse.tap()

  await expect(tree).toBeVisible()
  await expect(viewer).toBeHidden()
  const agent = tree.getByRole('treeitem', { name: 'agent.sh', exact: true })
  await expect(agent).toBeVisible()
  await agent.tap()
  await expect(tree).toBeHidden()
  await expect(viewer.locator('header')).toContainText('agent.sh')
  await expect(viewer.locator('.cm-content')).toContainText('echo agent-ready')
})

for (const colorScheme of ['dark', 'light'] as const) {
  test(`the editor's line numbers are opaque in ${colorScheme} and stand clear of text scrolled sideways under them`, async ({ page, cloudfield }) => {
    const alice = await cloudfield.member('alice')
    await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
    // The dashboard follows the system only once its Theme setting says so.
    await page.addInitScript(() => localStorage.setItem('cloudfield.ui', JSON.stringify({ state: { theme: 'system' }, version: 15 })))
    await page.emulateMedia({ colorScheme })
    await page.goto(alice.url)
    await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'More' }).tap()
    await page.getByRole('dialog', { name: 'More' }).getByRole('button', { name: 'Files', exact: true }).tap()
    await page.getByRole('complementary', { name: 'Files' }).getByRole('treeitem', { name: 'agent.sh', exact: true }).tap()
    const editor = page.getByRole('article').locator('.cm-editor')
    await expect(editor.locator('.cm-content')).toContainText('echo agent-ready')
    const background = (selector: string) => page.getByRole('article').locator(selector).evaluate((el) => getComputedStyle(el).backgroundColor)
    expect(await page.evaluate(() => document.documentElement.dataset.theme)).toBe(colorScheme)
    expect(await background('.cm-gutters')).toBe(await background('.cm-editor'))
    expect(await background('.cm-gutters')).not.toBe('rgba(0, 0, 0, 0)')
    // Room between the numbers and the first glyph of text scrolled under them.
    const room = await page.getByRole('article').locator('.cm-lineNumbers .cm-gutterElement').last().evaluate((el) => Number.parseFloat(getComputedStyle(el).paddingRight))
    expect(room).toBeGreaterThanOrEqual(6)
  })
}
