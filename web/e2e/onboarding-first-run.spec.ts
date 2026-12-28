// The last step: a real run, in a real container, launched from the wizard.
// The picker offers only the agents this account has installed, so the run
// here is launched by an agent this scenario installs: a shim that runs the
// `agent.sh` the seed repository carries, exits cleanly into the supervisor's
// reusable shell, and reads Agent not running until the member closes it.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, signInAdmin } from './harness/setup'
import { SessionViews } from './pages/session-views'
import { OnboardingWizard } from './pages/wizard'

/** What the installed `claude` shim runs: the seed repository's own script,
 * from the run checkout the scheduler mounts at /workspace. With no input to
 * wait for, the script ends once its work is done. */
const agentShim = 'sh /workspace/agent.sh </dev/null'

test('the first run completes', async ({ page, cloudfield }) => {
  test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')

  await signInAdmin(alice, cloudfield.server)
  const wizard = await OnboardingWizard.open(page, alice.url)
  await wizard.repository.createFromClone('project')
  await wizard.repository.addRemote(repo)
  // Every run forks from the workspace's base branch, so the push is what
  // makes a first run possible at all.
  await wizard.repository.push().click()
  await expect(wizard.repository.section).toContainText('Pushed main to cloudfield')
  await wizard.repository.continue().click()
  // The install a person does in this step's terminal, done to the same
  // directory: the member's environment home, which agent.list reads and
  // the run container mounts.
  cloudfield.installAgent(await memberID(alice), 'claude', agentShim)
  await wizard.agent.skip().click()

  await wizard.expectStep('First session')
  // New session's own form, with the same mode rules.
  await expect(wizard.firstRun.section.getByRole('radiogroup', { name: 'Mode' })).toBeVisible()
  await wizard.firstRun.launch('Claude Code', 'write the result file')

  // Launching leaves the wizard for the run's terminal, which is where the
  // agent is; the run's own state arrives over the event stream from there.
  await expect(
    page.getByRole('heading', { name: 'write the result file', exact: true }),
  ).toBeVisible()
  await new SessionViews(page).expectShown('Terminal')

  // The agent's marker is pre-work output, not completion: only the
  // supervisor's exit line proves that the reusable login shell is ready.
  const terminal = page.locator('.xterm-rows:not([data-cloudfield-frozen-view] *)')
  await expect(terminal).toContainText('[cloudfield] the agent exited with code 0', {
    timeout: 3 * 60 * 1000,
  })

  // Drive the reusable shell through the visible terminal, rather than
  // inferring completion from the agent's earlier output. The octal prefix
  // keeps the response marker out of the echoed command.
  await page.locator('.xterm-screen:not([data-cloudfield-frozen-view] *)').click()
  await page.keyboard.type('printf "\\157nboarding-shell-ready\\n"; cat result.txt\n')
  await expect(terminal).toContainText('onboarding-shell-ready', { timeout: 30_000 })
  await expect(terminal).toContainText('hello-from-agent', { timeout: 30_000 })

  const header = page.locator('header').filter({ hasText: 'write the result file' })
  await expect(header).toContainText('Agent not running')

  // Closing is an explicit user action for an interactive run. The agent
  // committed its work, so record the successful outcome through the real UI.
  await header.getByRole('button', { name: 'More', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Close session…', exact: true }).click()
  const closeDialog = page.getByRole('dialog', { name: 'Close this session?' })
  await expect(closeDialog).toBeVisible()
  await closeDialog.getByRole('button', { name: 'Close as merged', exact: true }).click()
  await expect(header).toContainText('Merged')
  await expect(page.getByRole('complementary', { name: 'Session details' })).toContainText('Last reasonClosed')
})

test('with no agent installed the first run sends you back to Agent', async ({
  page,
  cloudfield,
}) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')

  await signInAdmin(alice, cloudfield.server)
  const wizard = await OnboardingWizard.open(page, alice.url)
  await wizard.repository.createFromClone('project')
  await wizard.repository.addRemote(repo)
  await wizard.repository.continue().click()
  // Skipping the setup is exactly how a member arrives here with nothing
  // installed, which used to offer `claude` and fail after the launch.
  await wizard.agent.skip().click()

  await wizard.expectStep('First session')
  await expect(wizard.firstRun.section).toContainText('No agent is installed yet')
  await expect(
    wizard.firstRun.section.getByRole('combobox', { name: 'Agent' }),
  ).toHaveCount(0)
  await expect(wizard.firstRun.button('Launch')).toHaveCount(0)

  await wizard.firstRun.setUpAgent().click()
  await wizard.expectStep('Agent')
  await expect(wizard.agent.setUp('Claude Code')).toBeVisible()
})
