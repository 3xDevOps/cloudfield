// The Agent step's Agent config files section through a real browser,
// gateway and server: the prompt copies byte for byte, and Open remote files
// lands on Files showing My files, where the agent's uploads show.

import { expect, test } from './fixtures'
import { signInAdmin } from './harness/setup'
import { OnboardingWizard } from './pages/wizard'

test('the Agent step copies the config prompt and opens the uploads in Files', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')

  await signInAdmin(alice, cloudfield.server)
  const wizard = await OnboardingWizard.open(page, alice.url)
  await wizard.repository.createFromClone('project')
  await wizard.repository.addRemote(repo)
  await wizard.repository.continue().click()
  await wizard.expectStep('Agent')

  const prompt = wizard.agent.configuration.getByLabel('Prompt', { exact: true })
  await expect(prompt).toBeVisible()
  await expect(prompt).toContainText('https://cloudfield.ai/agent-settings.md')
  const configPrompt = await prompt.textContent()

  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], {
    origin: new URL(alice.url).origin,
  })
  await wizard.agent.button('Copy settings prompt').click()
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(configPrompt)

  // Stands in for the agent's `cloudfield config push`.
  await alice.api.rpc('config.write', {
    harness: 'claude',
    path: 'settings.json',
    content: '{"theme":"dark"}\n',
    revision: '',
  })
  await wizard.agent.button('Open remote files').click()
  await expect(page.getByRole('heading', { name: 'Files', exact: true })).toBeAttached()
  const tree = page.getByRole('tree', { name: 'My files' })
  await tree.getByRole('treeitem', { name: '.claude', exact: true }).click()
  await expect(tree.getByRole('treeitem', { name: 'settings.json', exact: true })).toBeVisible()
})
