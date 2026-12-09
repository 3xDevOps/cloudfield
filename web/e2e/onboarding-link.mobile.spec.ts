// The first screen and the repository page on a phone.

import { expect, test } from './mobile'
import { unreachableClaimLink } from './harness/setup'

test('the sign-in screen fits a phone, and its button reaches the gateway', async ({
  page,
  aether,
}) => {
  const alice = await aether.member('alice')
  // A claim link through an address nothing listens on, so the sign-in fails
  // in the gateway's own words instead of reaching a real relay.
  await page.goto(`${alice.url}#claim=${encodeURIComponent(unreachableClaimLink)}`)

  const signIn = page.getByRole('button', { name: 'Sign in with GitHub' })
  await expect(signIn).toBeInViewport({ ratio: 1 })
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBe(0)
  await signIn.tap()
  await expect(page.getByRole('main').getByRole('alert')).toContainText('127.0.0.1:9')
  await expect(page.getByRole('main').getByRole('alert')).toBeInViewport({ ratio: 1 })
})

test('the repository page keeps its content inside the phone after a Git push', async ({
  page,
  aether,
}) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await alice.api.local('link.apply', { addr: aether.server.addr, name: alice.name })
  await alice.api.rpc('workspace.add', {
    name: 'project',
    base_branch: 'main',
    environment: {},
  })
  await page.setViewportSize({ width: 390, height: 600 })
  await page.goto(alice.url)
  await page.getByRole('button', { name: 'Search', exact: true }).tap()
  await page.getByPlaceholder('Search commands, sessions, people, workspaces…').fill('Manage workspaces')
  await page.getByRole('option', { name: 'Manage workspaces' }).tap()
  await page.getByRole('button', { name: 'Settings for project' }).tap()
  await page.getByRole('button', { name: 'Link local repository', exact: true }).tap()

  const main = page.getByRole('main')
  const repository = main.getByRole('region', { name: 'Workspace repository', exact: true })
  await repository.getByLabel('Repository path').fill(repo)
  await repository.getByRole('button', { name: 'Add remote', exact: true }).tap()
  await repository.getByRole('button', { name: 'Push now', exact: true }).tap()
  await expect(repository).toContainText('Pushed main to aether')

  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBe(0)
  for (const text of [
    main.getByRole('heading', { name: 'Local clone', exact: true }),
    repository.locator('p').first(),
  ]) {
    await text.scrollIntoViewIfNeeded()
    await expect(text).toBeInViewport({ ratio: 1 })
    const fits = await text.evaluate((element) => {
      const range = document.createRange()
      range.selectNodeContents(element)
      return Array.from(range.getClientRects()).every((rect) => rect.left >= 0 && rect.right <= window.innerWidth)
    })
    expect(fits).toBe(true)
  }
})
