import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
import type { RepoPushResult, WorkspaceMirrorResult } from '../src/lib/types'
import { expect, test } from './fixtures'
import type { WorkspaceResult } from './harness/client'
import { join, seedWorkspace, signInAdmin } from './harness/setup'
import { OnboardingWizard } from './pages/wizard'

const exec = promisify(execFile)

test('a collaborator seeds an empty local-only workspace without mirror management', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await signInAdmin(alice, cloudfield.server, 'Alice')
  const { workspace } = await alice.api.rpc<WorkspaceResult>('workspace.add', {
    name: 'project', base_branch: 'main', environment: {},
  })
  const repo = await cloudfield.seedRepo('project')

  const bob = await cloudfield.member('bob')
  await join(alice, bob, cloudfield.server, 'Bob')
  const clone = await cloudfield.cloneRepo(repo, 'project-clone')
  const commit = (await exec('git', ['-C', clone, 'rev-parse', 'HEAD'])).stdout.trim()
  const wizard = await OnboardingWizard.open(page, bob.url)

  // The workspace is already there, so this step picks rather than creates,
  // and a collaborator is offered no way to add one.
  await wizard.expectStep('Repository')
  await expect(wizard.repository.button('Create from local clone')).toHaveCount(0)
  await wizard.repository.use('project').click()
  await expect(wizard.repository.section.getByRole('status', { name: 'Source mirror status' })).toContainText('No remote repository connected.')
  await expect(wizard.repository.section.getByRole('button', { name: /Choose from GitHub|Use Git URL|Manage source|Review commit|Finish setup/ })).toHaveCount(0)
  await wizard.repository.localClone().click()
  await wizard.repository.addRemote(clone)
  await expect(wizard.repository.section.getByLabel('Push command', { exact: true })).toHaveValue('git push -u cloudfield main')

  const pushedResponse = page.waitForResponse((response) =>
    response.url().endsWith('/local/v1/repo.push') && response.request().method() === 'POST',
  )
  await wizard.repository.push().click()
  const response = await pushedResponse
  expect(response.ok()).toBe(true)
  const pushed = await response.json() as RepoPushResult
  expect(pushed.state).toBe('pushed')
  expect(pushed.local_commit).toBe(commit)
  expect(pushed.workspace_commit).toBe('')
  await expect(wizard.repository.section).toContainText('Pushed main to cloudfield')
  await expect(wizard.repository.gitOutput()).toContainText('[new branch]      main -> main')

  // Recompare through the real gateway: the server now has this exact base,
  // rather than merely trusting that the UI displayed a successful response.
  const current = await bob.api.local<RepoPushResult>('repo.push', { workspace_id: workspace.id })
  expect(current.state).toBe('up-to-date')
  expect(current.workspace_commit).toBe(commit)
  await expect(wizard.repository.section.getByRole('button', { name: /Choose from GitHub|Use Git URL|Manage source|Review commit|Finish setup/ })).toHaveCount(0)
  await page.screenshot({ path: test.info().outputPath('collaborator-local-only-pushed.png'), fullPage: true })
  await wizard.repository.continue().click()
  await wizard.expectStep('Agent')
})

test('a collaborator links a mirrored workspace without pushing or managing its source', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspaceID = workspaces[0].id
  // Configure real server ownership without fetching a public service.
  const sourceURL = 'https://github.com/cloudfield-e2e/source-ownership.git'
  const source = await alice.api.rpc<WorkspaceMirrorResult>('workspace.mirror.configure', {
    workspace_id: workspaceID, source_url: sourceURL, branch: 'main', auth: 'public',
  })
  expect(source.enabled).toBe(true)
  const bob = await cloudfield.member('bob')
  await join(alice, bob, cloudfield.server, 'Bob')
  const clone = await cloudfield.cloneRepo(repo, 'project-clone')
  const pushes: string[] = []
  page.on('request', (request) => {
    if (request.url().endsWith('/local/v1/repo.push')) pushes.push(request.url())
  })
  const wizard = await OnboardingWizard.open(page, bob.url)
  await wizard.expectStep('Repository')
  await wizard.repository.use('project').click()

  await expect(wizard.repository.section).toContainText('Ask a workspace admin to finish setup')
  const status = wizard.repository.section.getByRole('status', { name: 'Source mirror status' })
  await expect(status).toContainText('Fetch required')
  await expect(status).toContainText('cloudfield-e2e/source-ownership')
  await expect(wizard.repository.section.getByRole('button', { name: /Choose from GitHub|Use Git URL|Manage source|Review commit|Finish setup/ })).toHaveCount(0)
  await wizard.repository.localClone().click()
  await wizard.repository.addRemote(clone)
  await expect(wizard.repository.section).toContainText(`Connected ${clone}`)
  await expect(wizard.repository.continue()).toBeEnabled()
  await expect(wizard.repository.push()).toHaveCount(0)
  await expect(wizard.repository.section.getByLabel('Push command', { exact: true })).toHaveCount(0)
  await page.screenshot({ path: test.info().outputPath('collaborator-mirrored-link-only.png'), fullPage: true })
  await wizard.repository.continue().click()
  await wizard.expectStep('Agent')
  expect(pushes).toEqual([])
  const current = await bob.api.rpc<WorkspaceMirrorResult>('workspace.mirror.status', { workspace_id: workspaceID })
  expect(current.enabled).toBe(true)
  expect(current.source_url).toBe(sourceURL)
  expect(current.status).toBe('pending')
  expect(current.generation).toBe(source.generation)
  expect(current.accepted_commit ?? '').toBe('')
})
