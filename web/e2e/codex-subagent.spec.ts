// A Codex subagent as codex-acp 2.13.0 reports it: the parent announces the
// child and sends it the task as a message, which the child also reports. The
// subagent's page shows that task as its prompt. A second child is
// interrupted while the parent keeps working, and shows stopped at once.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('a Codex subagent shows the task it was given', async ({ page, aether }, testInfo) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server.addr, repo)
  await aether.installACPMock(alice, await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id,
    harness: 'mock',
    mode: 'acp',
    task: 'demo',
  })

  await page.goto(`${alice.url}&run=${run.id}`)
  const log = page.getByRole('log', { name: 'Chat' })
  await expect(log.getByText('pong').first()).toBeVisible({ timeout: 60_000 })
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  await box.fill('codex subagent, keep working')
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(log.getByText('The audit is done.')).toBeVisible({ timeout: 30_000 })

  await log.getByRole('button', { name: /^Delegated 2 tasks/ }).click()
  await log.getByRole('button', { name: /^Explorer/ }).click()
  const transcript = page.getByRole('log', { name: 'Subagent transcript' })
  await expect(transcript.getByText('Reading the billing module.')).toBeVisible()
  await expect(transcript.getByText('Map the billing module')).toBeVisible()

  await page.goBack()
  // The parent's turn is still open.
  await expect(page.getByRole('button', { name: 'Interrupt the agent' })).toBeVisible()
  await log.getByRole('button', { name: /^Reviewer/ }).click()
  await expect(transcript.getByText('Review the diff')).toBeVisible()
  await expect(page.getByText('Stopped', { exact: true }).first()).toBeVisible()
  await page.screenshot({ path: testInfo.outputPath('codex-subagent.png') })
})
