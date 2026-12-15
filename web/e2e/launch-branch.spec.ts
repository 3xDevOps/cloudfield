// A branch name typed in the launch panel reaches run.launch, and a name the
// server refuses is shown in its own words under Launch failed, with the
// task kept for another try.

import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

test('a protected branch name is refused in the server\'s words and a free one is sent', async ({ browser, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('shop')
  await seedWorkspace(alice, aether.server, repo)
  aether.installAgent(await memberID(alice), 'claude')

  const page = await (await browser.newContext({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })).newPage()
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' }).click()
  const dialog = page.getByRole('dialog', { name: 'New session' })
  await expect(dialog.getByLabel('New branch name')).toHaveAttribute('placeholder', 'Leave blank to let the agent name it')
  await expect(dialog.locator('#launch-branch-help')).toHaveText('A new branch off main, named exactly this. The agent cannot rename it.')
  await dialog.getByLabel('Task').fill('fix the login redirect')
  await dialog.getByLabel('New branch name').fill('main')
  await dialog.getByRole('button', { name: 'Launch', exact: true }).click()
  await expect(dialog.getByRole('alert').filter({ hasText: 'Launch failed' })).toContainText('cannot name the branch "main": it is a protected branch name. Choose another name.')
  await expect(dialog.getByLabel('Task')).toHaveValue('fix the login redirect')
  await expect(dialog.getByLabel('New branch name')).toHaveAttribute('aria-invalid', 'true')

  await dialog.getByLabel('New branch name').fill('fix/Login-redirect')
  await expect(dialog.getByLabel('New branch name')).not.toHaveAttribute('aria-invalid')
  const answered = page.waitForResponse((response) => response.url().endsWith('/api/v1/run.launch'))
  await dialog.getByRole('button', { name: 'Launch', exact: true }).click()
  const response = await answered
  expect(response.request().postDataJSON()).toMatchObject({ branch: 'fix/Login-redirect' })
  const result = await response.json()
  expect(response.ok(), JSON.stringify(result)).toBe(true)
  if (result.waiting) expect(result.waiting.state).toBe('waiting')
  else expect(result.run).toMatchObject({ branch: 'fix/Login-redirect', branch_source: 'launch' })
})
