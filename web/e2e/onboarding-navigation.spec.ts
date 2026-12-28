// Back, from every screen the wizard has. Going back must never lose what a
// step already settled: the workspace that was created, the clone that was
// connected.

import { expect, test } from './fixtures'
import { signInAdmin } from './harness/setup'
import { OnboardingWizard } from './pages/wizard'

test('back walks the steps without losing what they settled', async ({
  page,
  cloudfield,
}) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')

  await signInAdmin(alice, cloudfield.server)
  const wizard = await OnboardingWizard.open(page, alice.url)

  // Signing in comes before the wizard, so its first step has nowhere to go back to.
  await wizard.expectStep('Repository')
  await expect(wizard.back()).toHaveCount(0)

  await wizard.repository.createFromClone('project')
  await wizard.repository.addRemote(repo)
  await wizard.repository.continue().click()
  await wizard.expectStep('Agent')
  await wizard.back().click()
  await wizard.expectStep('Repository')
  await expect(wizard.repository.section).toContainText(`Connected ${repo}`)

  // The workspace list is one click away, and picking the same workspace
  // again keeps its clone.
  await wizard.repository.change().click()
  await wizard.repository.use('project').click()
  await expect(wizard.repository.section).toContainText(`Connected ${repo}`)

  await wizard.repository.continue().click()
  await wizard.agent.skip().click()
  await wizard.expectStep('First session')
  await wizard.back().click()
  await wizard.expectStep('Agent')

  // A step already reached is one click away in the header.
  await page.getByRole('list', { name: 'Steps' }).getByRole('button', { name: /Repository, visited/ }).click()
  await wizard.expectStep('Repository')
})
