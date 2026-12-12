// /btw on a phone: Ask opens the Side questions bottom sheet with the answer,
// and More opens it again with the question kept.

import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { expect, test } from './mobile'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

for (const harness of ['claude', 'omp']) {
  test(`/btw opens the ${harness} side answer in the bottom sheet, and More opens it again`, async ({ page, aether }) => {
    const alice = await aether.member('alice')
    const repo = await aether.seedRepo('project')
    await seedWorkspace(alice, aether.server, repo)
    const id = await memberID(alice)
    if (harness === 'omp') aether.installOMPACPMock(id)
    else aether.installClaudeACPMock(id)
    const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
    const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness, mode: 'acp', task: 'demo' })

    await page.goto(`${alice.url}&run=${run.id}`)
    await expect(page.getByRole('log', { name: 'Chat' }).getByText(/^Finished/).first()).toBeVisible({ timeout: 60_000 })
    await page.getByRole('combobox', { name: 'Message the agent' }).fill('/btw what is left?')
    await page.getByRole('button', { name: 'Ask', exact: true }).tap()

    const sheet = page.getByRole('dialog', { name: 'Side questions' })
    await expect(sheet.getByRole('listitem')).toContainText('Side answer: what is left?', { timeout: 30_000 })
    const viewport = page.viewportSize()!
    await expect.poll(async () => {
      const box = await sheet.boundingBox()
      return box && { x: box.x, width: box.width, bottom: Math.round(box.y + box.height) }
    }).toEqual({ x: 0, width: viewport.width, bottom: viewport.height })
    await sheet.getByRole('button', { name: 'Close side questions' }).tap()
    await expect(sheet).toBeHidden()

    await page.getByRole('button', { name: 'More', exact: true }).tap()
    await page.getByRole('menuitem', { name: 'Side questions' }).tap()
    await expect(sheet.getByRole('listitem')).toContainText('Side answer: what is left?')
  })
}
