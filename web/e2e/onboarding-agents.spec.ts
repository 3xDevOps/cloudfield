// The Agent step's setup: the Standard and Enhanced comparison, the
// server-side install through agent.install, the sign-in choices and
// the check that reads agent.list back. A stub `npm`
// in the member's environment home stands in for the registry; the install
// command, the container it runs in and everything agent.list reports are
// real.

import { existsSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import path from 'node:path'

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, signInAdmin } from './harness/setup'
import { OnboardingWizard } from './pages/wizard'

test.skip(!dockerReachable(), 'agent.install and the environment terminal need a reachable Docker daemon')

async function toAgentStep(page: import('@playwright/test').Page, cloudfield: import('./fixtures').Cloudfield) {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await signInAdmin(alice, cloudfield.server)
  const wizard = await OnboardingWizard.open(page, alice.url)
  await wizard.repository.createFromClone('project')
  await wizard.repository.addRemote(repo)
  await wizard.repository.continue().click()
  await wizard.expectStep('Agent')
  const id = await memberID(alice)
  return { wizard, id, home: cloudfield.server.memberHome(id) }
}

test('setting an agent up installs it, opens its login, and checks it', async ({ page, cloudfield }) => {
  const { wizard, id, home } = await toAgentStep(page, cloudfield)
  const agent = wizard.agent
  cloudfield.installStubNpm(id)

  await expect(agent.row('Codex')).toContainText('Not installed')
  await agent.setUp('Codex').click()
  // Codex prefers Enhanced (agent.list's enhanced_default) before its adapter
  // is installed.
  await expect(agent.mode('Enhanced')).toHaveAttribute('aria-checked', 'true')
  await agent.mode('Standard').click()
  await expect(agent.mode('Standard')).toHaveAttribute('aria-checked', 'true')
  await expect(agent.section).toContainText('Codex: supported through an adapter')
  await expect(agent.section).toContainText('Chosen when the session starts')

  await agent.install('Codex').click()
  await expect(agent.section.getByRole('button', { name: 'ChatGPT device code' })).toBeVisible({ timeout: 5 * 60 * 1000 })
  await agent.section.getByRole('button', { name: 'OpenAI API key' }).click()
  const dialog = page.getByRole('dialog', { name: 'Sign in to Codex' })
  await expect(dialog.locator('input[type=password]')).toBeVisible()
  await dialog.getByRole('radio', { name: 'ChatGPT device code' }).click()
  await expect(dialog).toContainText('codex login --device-auth')
  await expect(page.locator('[data-sign-in-terminal]')).toHaveCount(0)
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  const status = agent.status('Codex')
  await expect(status).toContainText('Installed')
  await expect(status).toContainText('No login found')
  await expect(agent.section).not.toContainText(/signed in/i)
  await expect(agent.done()).toHaveCount(0)
  expect(readFileSync(path.join(home, 'npm-calls.log'), 'utf8')).toBe('install -g --force --prefix /root/.local @openai/codex\n')

  // Stand in for a completed sign-in outside the dashboard.
  cloudfield.giveCodexLogin(id)
  await agent.check().click()
  await expect(status).toContainText('Login found')
  await agent.done().click()

  await expect(agent.row('Codex')).toContainText('Installed / Login found')
  await expect(agent.section.getByRole('button', { name: 'Run Codex', exact: true })).toBeVisible()
  await agent.continue().click()
  await wizard.expectStep('First session')
  await expect(wizard.firstRun.section.getByRole('combobox', { name: 'Agent' })).toContainText('Codex')
})

test('Claude Code starts on Enhanced, and Standard says what it leaves out', async ({ page, cloudfield }) => {
  const { wizard } = await toAgentStep(page, cloudfield)
  const agent = wizard.agent

  await agent.setUp('Claude Code').click()
  await expect(agent.mode('Enhanced')).toHaveAttribute('aria-checked', 'true')
  await expect(agent.mode('Enhanced')).toContainText('Recommended')
  await agent.mode('Standard').click()
  await expect(agent.section).toContainText('Standard leaves out parts of Cloudfield')
  await agent.section.getByRole('button', { name: 'Use Enhanced' }).click()
  await expect(agent.mode('Enhanced')).toHaveAttribute('aria-checked', 'true')
  await expect(agent.section).not.toContainText('Standard leaves out parts of Cloudfield')
})

test('choosing Enhanced installs the adapter with the agent and seeds the first run', async ({ page, cloudfield }) => {
  const { wizard, id, home } = await toAgentStep(page, cloudfield)
  const agent = wizard.agent
  cloudfield.installStubNpm(id)
  cloudfield.giveCodexLogin(id)

  await agent.setUp('Codex').click()
  await expect(agent.mode('Enhanced')).toHaveAttribute('aria-checked', 'true')
  await agent.install('Codex').click()

  const status = agent.status('Codex')
  await expect(status).toContainText('Enhanced installed', { timeout: 5 * 60 * 1000 })
  await expect(status).toContainText('Login found')
  const calls = readFileSync(path.join(home, 'npm-calls.log'), 'utf8').trim().split('\n')
  expect(calls).toHaveLength(2)
  expect(calls[1]).toMatch(/^install -g --force --prefix \/root\/\.local @agentclientprotocol\/codex-acp@\d+\.\d+\.\d+$/)
  await agent.done().click()

  await agent.continue().click()
  await wizard.expectStep('First session')
  const modes = wizard.firstRun.section.getByRole('radiogroup', { name: 'Mode' })
  await expect(modes.getByRole('radio', { name: /^Enhanced/ })).toHaveAttribute('aria-checked', 'true')
})

test('a failed install shows the command error and its output', async ({ page, cloudfield }) => {
  const { wizard, id } = await toAgentStep(page, cloudfield)
  const agent = wizard.agent

  // No stub npm: the real install command finds none in the environment.
  await agent.setUp('Codex').click()
  await agent.mode('Standard').click()
  await agent.install('Codex').click()
  const failure = agent.section.getByRole('alert').filter({ hasText: 'Install failed' })
  await expect(failure).toContainText('the install command exited 1', { timeout: 5 * 60 * 1000 })
  await expect(agent.section.getByRole('group', { name: 'Install output' })).toContainText("npm is not in this environment's PATH")

  // Back closes the setup before it leaves the step.
  await wizard.back().click()
  await wizard.expectStep('Agent')
  await expect(agent.row('Codex')).toContainText('Not installed')

  // The failure is still there on the way back in.
  cloudfield.installStubNpm(id)
  await agent.setUp('Codex').click()
  await expect(failure).toContainText('the install command exited 1')
  await agent.section.getByRole('button', { name: 'Try again' }).click()
  await expect(agent.section.getByRole('button', { name: /^Installed in/ })).toBeVisible({ timeout: 60_000 })
  await expect(failure).toHaveCount(0)
})

test('an install shows its output while it runs, also after a reload', async ({ page, cloudfield }) => {
  const { wizard, id, home } = await toAgentStep(page, cloudfield)
  const agent = wizard.agent
  cloudfield.installStubNpm(id)
  const hold = path.join(home, 'npm-hold')
  writeFileSync(hold, '')

  await agent.setUp('Codex').click()
  await agent.install('Codex').click()
  const output = agent.section.getByRole('group', { name: 'Install output' })
  await expect(output).toContainText('npm http fetch GET 200', { timeout: 5 * 60 * 1000 })
  await expect(output).toContainText('$ if command -v npm')
  await expect(agent.section.getByRole('status').filter({ hasText: 'Installing Codex' })).toBeVisible()

  await page.reload()
  await agent.setUp('Codex').click()
  await expect(output).toContainText('npm http fetch GET 200')
  rmSync(hold)
  await expect(agent.section.getByRole('button', { name: /^Installed in/ })).toBeVisible({ timeout: 60_000 })
  await expect(agent.status('Codex')).toContainText('Enhanced installed')
})

test('removing an agent deletes its links and agent.list reports it not installed', async ({ cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await signInAdmin(alice, cloudfield.server)
  const id = await memberID(alice)
  cloudfield.installClaudeACPMock(id)
  const bin = path.join(cloudfield.server.memberHome(id), '.local', 'bin')
  const installed = async () =>
    (await alice.api.rpc<{ agents: { name: string; installed: boolean }[] }>('agent.list')).agents.find((a) => a.name === 'claude')?.installed
  expect(await installed()).toBe(true)

  const result = await alice.api.rpc<{ removed: string[] }>('agent.remove', { name: 'claude' })
  expect(result.removed).toEqual(['~/.local/bin/claude', '~/.local/bin/claude-agent-acp'])
  expect(existsSync(path.join(bin, 'claude'))).toBe(false)
  expect(await installed()).toBe(false)
})
