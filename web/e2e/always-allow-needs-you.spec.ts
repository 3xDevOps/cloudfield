// Always allow from the Needs you page against a real server: the acpmock
// agent asks to run a command, the page's card answers it with "Always allow
// in this session", and the server answers the session's next request itself.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('Always allow in this session on Needs you answers the request and the next one without a card', async ({ page, aether }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('project'))
  await aether.installACPMock(alice, await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id,
    harness: 'mock',
    mode: 'acp',
    task: 'demo',
  })

  await page.goto(`${alice.url}&run=${run.id}&view=session`)
  const log = page.getByRole('log', { name: 'Chat' })
  await expect(log.getByText('pong').first()).toBeVisible({ timeout: 60_000 })
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  await box.fill('ask permission')
  await box.press('Enter')
  const docked = page.locator('[id^="session-request-docked"]')
  await expect(docked.getByText('rm -rf build')).toBeVisible()

  await page.goto(`${alice.url}&page=needs-you`)
  const card = page.getByRole('list', { name: 'Needs you' }).getByRole('listitem').filter({ hasText: 'rm -rf build' })
  await expect(card).toBeVisible()
  await expect(card.getByRole('button', { name: 'No', exact: true })).toBeVisible()
  await expect(card.getByRole('button', { name: 'Yes', exact: true })).toBeVisible()
  await expect(card.getByRole('button', { name: 'Review in session' })).toBeVisible()
  const always = card.getByRole('group', { name: 'Always allow' })
  await expect(always.getByRole('button', { name: 'Always allow in all my sessions' })).toBeVisible()
  await expect(card.getByText('Sudo requests, plan approvals, questions and link requests still ask you.')).toBeVisible()

  await always.getByRole('button', { name: 'Always allow in this session' }).click()
  await expect(page.getByText('Answered. Always allow is on in this session.')).toBeVisible()
  await expect(card).toHaveCount(0)

  await page.goto(`${alice.url}&run=${run.id}&view=session`)
  await expect(log.getByText('permission: allow')).toHaveCount(1)
  await expect(page.getByRole('main').getByText('Always allow on', { exact: true }).first()).toBeVisible()

  await box.fill('ask permission')
  await box.press('Enter')
  // The server answers it: the agent hears allow and no card is docked for it.
  await expect(log.getByText('permission: allow')).toHaveCount(2)
  await expect(docked).toHaveCount(0)
  const { items } = await alice.api.rpc<{ items: { run_id: string; kind: string }[] }>('attention.list')
  expect(items.filter((item) => item.run_id === run.id && item.kind === 'permission')).toHaveLength(0)
})
