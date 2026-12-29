// Codex's async questions, as codex-acp 2.13.0 sends them, are dismissed
// (#1928): the session shows a notice saying why and what to do, then the
// questions, and the agent is told they went unanswered.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('a Codex async question is dismissed with a notice', async ({ page, cloudfield }, testInfo) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  await cloudfield.installACPMock(alice, await memberID(alice))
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
  await box.fill('ask an async question')
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(log.getByText('async: cancel')).toBeVisible({ timeout: 30_000 })
  await expect(log.getByText('Codex questions dismissed')).toBeVisible()
  // Codex writes its own questions, so the reason comes first and the
  // notice is never clamped, at any width.
  const detail = log.getByText(/^Cloudfield cannot yet answer questions Codex asks while it keeps working/)
  await expect(detail).toContainText('To answer, send your answer as a message.')
  await expect(detail).toContainText('Codex asked:')
  await expect(detail).toContainText('Should I run the pending database migrations before deploying')
  // The text sits in an inline span; the clamp, if any, is on its block
  // container, which must hold the span's last line.
  const fits = await detail.evaluate((span) => {
    let box = span.parentElement!
    while (getComputedStyle(box).display === 'inline') box = box.parentElement!
    const text = span.getBoundingClientRect()
    return box.clientHeight > 0 && box.scrollHeight <= box.clientHeight + 1 && text.bottom <= box.getBoundingClientRect().bottom + 1
  })
  expect(fits).toBe(true)
  await page.screenshot({ path: testInfo.outputPath('codex-async-question.png') })
})
