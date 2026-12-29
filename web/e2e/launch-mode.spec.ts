// A run starts in Enhanced where the agent's Enhanced mode is installed: a
// run.launch that names no mode, as cloudfield run and the MCP connector send,
// starts in it, and New run lists it first and chosen.
// A Standard picked in New run stays Standard.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'the sessions need a reachable Docker daemon')

test('a run starts in Enhanced unless Standard is picked', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  cloudfield.installClaudeACPMock(await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0].id
  const { run } = await alice.api.rpc<{ run: { mode: string } }>('run.launch', { workspace_id: workspace, harness: 'claude', task: 'demo' })
  expect(run.mode).toBe('acp')

  const modeOf = async (task: string) => {
    const { runs } = await alice.api.rpc<{ runs: { task: string; mode: string }[] }>('run.list', { workspace_id: workspace })
    return runs.find((r) => r.task === task)?.mode
  }
  const launch = async (task: string, pick?: string) => {
    await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' }).click()
    const dialog = page.getByRole('region', { name: 'New session' })
    await expect(dialog.getByRole('radiogroup', { name: 'Agent', exact: true }).getByRole('radio', { name: 'Claude Code' })).toBeChecked()
    const mode = (name: string) => dialog.getByRole('radiogroup', { name: 'Mode', exact: true }).getByRole('radio', { name, exact: true })
    await expect(mode('Enhanced')).toBeChecked()
    if (pick) {
      await mode(pick).click()
      await expect(mode(pick)).toBeChecked()
    }
    await dialog.getByLabel('Task').fill(task)
    await dialog.getByRole('button', { name: 'Launch', exact: true }).click()
    await expect(dialog).toBeHidden()
    await expect(page.getByRole('heading', { name: task, exact: true }).first()).toBeVisible()
  }

  await page.goto(alice.url)
  await launch('demo from the dialog')
  expect(await modeOf('demo from the dialog')).toBe('acp')
  await launch('a standard session', 'Standard')
  expect(await modeOf('a standard session')).toBe('tui')
})
