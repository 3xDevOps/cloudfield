import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.use({ colorScheme: 'dark' })
test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('an Enhanced session switches agents in place and keeps its conversation history', async ({ page, aether }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server.addr, repo)
  await aether.installACPMock(alice, await memberID(alice))
  await alice.api.rpc('agent.register', {
    definition: { name: 'second', executable: 'acp-mock', tui_args: ['acp-mock'], headless_args: ['acp-mock'], acp_args: ['acp-mock'] },
  })
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string; branch: string } }>('run.launch', {
    workspace_id: workspaces[0].id, harness: 'mock', mode: 'acp', task: 'First conversation',
  })
  await page.goto(`${alice.url}&run=${run.id}`)
  const log = page.getByRole('log', { name: 'Chat' })
  await expect(log.getByText('pong', { exact: true }).first()).toBeVisible({ timeout: 60_000 })

  await page.getByRole('button', { name: /^Mode:/ }).click()
  await page.getByRole('menuitemradio', { name: /^Plan/ }).click()
  await expect(page.getByRole('button', { name: 'Mode: Plan', exact: true })).toBeVisible()

  const change = page.getByRole('button', { name: 'Switch agent or account' })
  if (!(await change.isVisible())) await page.getByRole('button', { name: 'Show details' }).click()
  await change.click()
  const dialog = page.getByRole('dialog', { name: 'Switch agent or account' })
  await dialog.getByRole('combobox', { name: 'Agent', exact: true }).click()
  await page.getByRole('option', { name: 'second', exact: true }).click()
  await dialog.getByRole('textbox', { name: 'Handoff notes (optional)' }).fill('Continue with the second adapter')
  await page.screenshot({ path: testInfo.outputPath('agent-switch-desktop-dark.png') })
  await dialog.getByRole('button', { name: 'Switch', exact: true }).click()
  await expect(dialog).toBeHidden({ timeout: 60_000 })
  await expect(log.getByText('Continue with the second adapter', { exact: false })).toBeVisible()
  await expect(log.getByText('pong', { exact: true })).toHaveCount(2)
  const updated = await alice.api.rpc<{ run: { id: string; branch: string; harness: string } }>('run.get', { run_id: run.id })
  expect(updated.run).toMatchObject({ id: run.id, branch: run.branch, harness: 'second' })
})
