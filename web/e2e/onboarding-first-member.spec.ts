// The first screen, then the first member on a fresh server the rest of the
// way: create the workspace, point a clone at it, push, and read what git said.
//
// The suite runs no relay, so signing in with GitHub goes only as far as the
// gateway's own answer; the harness signs the member in for the rest.

import { expect, test } from './fixtures'
import { signInAdmin, unreachableClaimLink } from './harness/setup'
import { OnboardingWizard } from './pages/wizard'

test('an unlinked computer opens on one sign-in screen, whose button reaches the gateway', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await page.goto(alice.url)

  await expect(page.getByRole('heading', { level: 1, name: 'Sign in to Cloudfield' })).toBeVisible()
  await expect(page.getByText('Use your GitHub account to find your servers.')).toBeVisible()
  await expect(page.getByRole('button')).toHaveText(['Sign in with GitHub'])
  await expect(page.getByRole('navigation', { name: 'Cloudfield' })).toHaveCount(0)
  expect(await page.locator('body').innerText()).not.toMatch(/relay|edge|tailnet|SSH/i)

  // A claim link through an address nothing listens on: the sign-in starts
  // there and fails in the gateway's own words.
  await page.goto(`${alice.url}#claim=${encodeURIComponent(unreachableClaimLink)}`)
  await expect(page.getByText('Sign in with GitHub to claim your new server. You become its admin.')).toBeVisible()
  await page.getByRole('button', { name: 'Sign in with GitHub' }).click()
  await expect(page.getByRole('main').getByRole('alert')).toContainText('127.0.0.1:9')
  await expect(page.getByRole('button', { name: 'Sign in again' })).toBeEnabled()
})

test('the first member creates a workspace and seeds it', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  cloudfield.giveGitIdentity(alice, 'Alice Local', 'alice@local.invalid')
  await signInAdmin(alice, cloudfield.server)
  const wizard = await OnboardingWizard.open(page, alice.url)

  await wizard.expectStep('Repository')
  await expect(wizard.page.getByRole('list', { name: 'Steps' })).toHaveText(/Repository.*Agent.*First session/)

  // What every commit made in this member's runs is authored as, offered
  // from this machine's own git config.
  await expect(wizard.repository.identity.form.getByLabel('Name', { exact: true })).toHaveValue('Alice Local')
  await expect(wizard.repository.identity.form.getByLabel('Email', { exact: true })).toHaveValue('alice@local.invalid')
  await wizard.repository.identity.save('Alice Lovelace', 'alice@example.com')

  await expect(wizard.repository.section).toContainText('A workspace is a repository and the base branch')
  await wizard.repository.createFromClone('project')
  await wizard.repository.addRemote(repo)
  await expect(wizard.repository.section).toContainText(`Connected ${repo}`)
  await expect(wizard.repository.section).toContainText('ssh://cloudfield@')

  await wizard.repository.push().click()
  await expect(wizard.repository.section).toContainText('Pushed main to cloudfield')
  // git's own answer, not a summary of it.
  await expect(wizard.repository.gitOutput()).toContainText('[new branch]      main -> main')

  await wizard.repository.continue().click()
  await wizard.expectStep('Agent')
})
