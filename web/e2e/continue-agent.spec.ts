// Continue in another agent: a Claude Code session stopped on its usage limit
// is carried on by another agent from its work, with a handoff the server
// writes, and closes once the new session starts.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'the sessions need a reachable Docker daemon')

interface RunRow {
  id: string
  continued_from?: string
  status: string
  harness: string
  task: string
  base_commit?: string
  last_commit?: string
}

test('a session out of usage continues in another agent from its work', async ({ page, aether }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.emulateMedia({ colorScheme: 'dark' })
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  const id = await memberID(alice)
  aether.installClaudeACPMock(id)
  await aether.installACPMock(alice, id)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run: old } = await alice.api.rpc<{ run: RunRow }>('run.launch', { workspace_id: workspaces[0].id, harness: 'claude', mode: 'acp', task: 'hit the usage limit' })
  const get = async (run: string) => (await alice.api.rpc<{ run: RunRow }>('run.get', { run_id: run })).run
  await expect.poll(async () => (await get(old.id)).status, { timeout: 90_000 }).not.toMatch(/^(provisioning|running)$/)

  await page.goto(`${alice.url}&run=${old.id}`)
  await page.getByRole('button', { name: 'More' }).first().click()
  await page.getByRole('menuitem', { name: /^Continue in another agent…/ }).click()
  const dialog = page.getByRole('dialog', { name: 'New session' })
  await expect(dialog.getByLabel('Task')).toHaveValue(/^You are continuing Cloudfield session /)
  await expect(dialog.getByText('Continues', { exact: false }).first()).toBeVisible()
  await dialog.getByRole('radio', { name: /^mock/ }).click()
  await expect(dialog.getByRole('button', { name: 'Launch', exact: true })).toBeEnabled()
  await page.screenshot({ path: testInfo.outputPath('continue-desktop.png') })
  await dialog.getByRole('button', { name: 'Launch', exact: true }).click()
  await expect(dialog).toBeHidden()

  await expect.poll(async () => (await get(old.id)).status, { timeout: 60_000 }).toBe('completed')
  const { runs } = await alice.api.rpc<{ runs: RunRow[] }>('run.list', { workspace_id: workspaces[0].id })
  const next = runs.find((r) => r.id !== old.id)
  expect(next?.harness).toBe('mock')
  expect(next?.task).toContain('hit the usage limit')
  const closed = await get(old.id)
  expect(closed.last_commit).toBeTruthy()
  const continued = await get(next!.id)
  expect(continued.base_commit).toBe(closed.last_commit)
  expect(continued.continued_from).toBe(old.id)
  await expect(page.getByRole('navigation', { name: 'Continued from' })).toBeVisible()
  await page.screenshot({ path: testInfo.outputPath('continued-desktop.png') })
})
