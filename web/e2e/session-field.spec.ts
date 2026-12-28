// An empty Enhanced session draws its stream field behind the empty chat. The
// first keystroke in the message box sends it away, and emptying the box
// again does not bring it back.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('the field behind an empty session leaves at the first keystroke and stays gone', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  cloudfield.installClaudeACPMock(await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'claude', mode: 'acp', task: '' })

  await page.goto(`${alice.url}&run=${run.id}`)
  const overview = page.getByRole('region', { name: 'Session overview' })
  const field = page.locator('[data-slot="stream-field"]')
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  await expect(overview).toBeVisible({ timeout: 60_000 })
  await expect(page.locator('[data-slot="stream-field"][data-ready]')).toBeAttached({ timeout: 30_000 })

  await box.click()
  await box.pressSequentially('F')
  await expect(field).toHaveCount(0)
  await box.fill('')
  await expect(overview).toBeVisible()
  await expect(field).toHaveCount(0)

  // The plate under the overview's words never makes it scroll sideways, even on a phone.
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(overview).toBeVisible()
  await expect.poll(() => overview.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0)
})
