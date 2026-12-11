// /btw in an Enhanced Claude session against a real server: the question goes
// to a second `claude` (acpmock run as `claude`) beside the conversation, the
// Side questions panel opens with its answer while the agent's turn keeps
// running, and the panel keeps past questions across a reload.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('/btw answers a side question in the Side questions panel while the turn runs, and keeps past questions', async ({ page, aether }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server, repo)
  aether.installClaudeACPMock(await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'claude', mode: 'acp', task: 'demo' })

  await page.goto(`${alice.url}&run=${run.id}`)
  const log = page.getByRole('log', { name: 'Chat' })
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  // A side question resumes the agent's stored conversation, which a finished first turn has.
  await expect(log.getByText(/^Finished/).first()).toBeVisible({ timeout: 60_000 })

  await box.fill('wait')
  await box.press('Enter')
  const interrupt = page.getByRole('button', { name: 'Interrupt the agent' })
  await expect(interrupt).toBeVisible()

  await box.pressSequentially('/')
  await expect(page.getByRole('listbox', { name: 'Suggestions' }).getByRole('option').first()).toHaveText(/^\/btw/)

  const panel = page.getByRole('complementary', { name: 'Side questions' })
  const questions = panel.getByRole('listitem')
  await box.fill('/btw what is left?')
  await expect(page.getByRole('button', { name: 'Ask', exact: true })).toBeVisible()
  await box.press('Enter')
  await expect(questions.first().getByText('what is left?', { exact: true })).toBeVisible()
  await expect(questions.first()).toContainText('Side answer: what is left?', { timeout: 30_000 })
  await expect(box).toHaveValue('')
  await expect(log.getByText('what is left?')).toHaveCount(0)
  await expect(interrupt).toBeVisible()

  await box.fill('/btw fail')
  await box.press('Enter')
  await expect(questions.nth(1)).toContainText("the agent's CLI could not answer: acpmock: the side question failed as asked", { timeout: 30_000 })
  await expect(interrupt).toBeVisible()

  const toggle = page.getByRole('button', { name: 'Side questions', exact: true })
  await expect(toggle).toHaveAttribute('aria-expanded', 'true')
  await panel.getByRole('button', { name: 'Close side questions' }).click()
  await expect(panel).toBeHidden()
  await expect(toggle).toHaveAttribute('aria-expanded', 'false')
  const pastQuestions = async () => {
    await toggle.click()
    await expect(questions).toHaveCount(2)
    await expect(questions.first()).toContainText('Side answer: what is left?')
    await expect(questions.last()).toContainText('acpmock: the side question failed as asked')
  }
  await pastQuestions()

  await page.reload()
  await expect(panel).toBeHidden()
  await pastQuestions()
})
