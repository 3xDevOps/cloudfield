// A session's tool in a window of its own: it moves there and back without
// being in two places, its links lead to the dashboard, a reloaded dashboard
// still knows of it, and a terminal is typed in where it is.

import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { expect, test } from './fixtures'
import { SessionViews } from './pages/session-views'

test.skip(!dockerReachable(), 'A session needs a running container')

test('a panel moves into its own window and back', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  await cloudfield.installACPMock(alice, await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'mock', mode: 'acp', task: 'Look at the files' })
  await page.goto(`${alice.url}&run=${run.id}`)
  const views = new SessionViews(page)
  await views.show('Files')

  const [files] = await Promise.all([page.waitForEvent('popup'), views.panel('Files').getByRole('button', { name: 'Open Files in its own window' }).click()])
  await expect(files.getByRole('heading', { name: 'Files', exact: true })).toBeVisible()
  await expect(files.getByRole('treeitem', { name: /README\.md/ })).toBeVisible()
  await expect(files).toHaveTitle('Files: Look at the files')
  await expect(views.panel('Files')).toHaveCount(0)

  // Its chip and a link into it lead to the window, not to a second copy.
  await views.toggle('Files').click()
  await expect(views.panel('Files')).toHaveCount(0)
  expect(page.context().pages()).toHaveLength(2)

  await page.reload()
  await expect(views.toggle('Files')).toHaveAttribute('aria-pressed', 'false')
  // The window says every two seconds that it is there.
  await expect(async () => {
    await views.toggle('Files').hover()
    await expect(page.getByRole('tooltip')).toContainText('its own window', { timeout: 500 })
  }).toPass()

  await Promise.all([files.waitForEvent('close'), files.getByRole('button', { name: 'Move back' }).click()])
  await expect(views.panel('Files')).toBeVisible()
})

test('a Standard session is typed in where its terminal is', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'fake', task: 'Type in the window' })
  await page.goto(`${alice.url}&run=${run.id}`)
  const type = async (where: typeof page, text: string) => {
    await where.locator('.xterm').click()
    // Control follows the terminal once the window it left has let go of it.
    await expect(async () => {
      await where.keyboard.type(`${text} `)
      await expect(where.locator('.xterm')).toContainText(text, { timeout: 1000 })
    }).toPass()
  }
  await type(page, 'dashboard')
  const [terminal] = await Promise.all([page.waitForEvent('popup'), page.getByRole('button', { name: 'Open Terminal in its own window' }).click()])
  await expect(page.getByRole('heading', { name: 'Terminal is in its own window' })).toBeVisible()
  await expect(page.locator('.xterm')).toHaveCount(0)
  await type(terminal, 'window')
  await terminal.close()
  await type(page, 'again')
})
