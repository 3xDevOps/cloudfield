// Launching from a phone against a real server: + New opens the New session
// page on your last session's repository, not the active one, with your saved
// agent, a shared prompt fills it in without launching, and lanes fit the
// screen.


import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { expect, test } from './mobile'

const idleAgent = 'sleep 600'

test('+ New launches on the last session\'s repository with the saved agent', async ({ page, cloudfield }) => {
  test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')
  await page.setViewportSize({ width: 360, height: 760 })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspace: docs } = await alice.api.rpc<{ workspace: { id: string } }>('workspace.add', { name: 'docs', base_branch: 'main', environment: {} })
  await alice.api.local('link.repo', { repo: await cloudfield.seedRepo('docs'), workspace_id: docs.id })
  await alice.api.local('repo.push', { workspace_id: docs.id })
  const id = await memberID(alice)
  cloudfield.installAgent(id, 'claude', idleAgent)
  cloudfield.installAgent(id, 'codex', idleAgent)
  await alice.api.rpc('run.launch', { workspace_id: docs.id, harness: 'codex', task: 'an earlier session' })
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string; name: string }[] }>('workspace.list')
  await alice.api.local('workspace.selection', { workspace_id: workspaces.find((w) => w.name === 'shop')!.id })
  const { revision } = await alice.api.rpc<{ revision: number }>('launch.defaults.get')
  await alice.api.rpc('launch.defaults.set', { defaults: { agent: 'claude' }, revision })

  await page.goto(alice.url)
  const tabs = page.getByRole('navigation', { name: 'Main navigation' })
  await tabs.getByRole('button', { name: 'New session' }).tap()
  const sheet = page.getByRole('region', { name: 'New session' })
  await expect(sheet.getByRole('combobox', { name: 'Workspace' })).toContainText('docs')
  await expect(sheet.getByRole('radiogroup', { name: 'Agent', exact: true }).getByRole('radio', { name: 'Claude Code' })).toBeChecked()
  await sheet.getByRole('button', { name: /^Notes: / }).tap()
  await expect(sheet.getByText('Workspace from your last session.')).toBeVisible()
  await sheet.getByLabel('Task').fill('write the changelog')
  await sheet.getByRole('button', { name: 'Launch', exact: true }).tap()
  await expect(sheet).toBeHidden()

  const { runs } = await alice.api.rpc<{ runs: { task: string; workspace_id: string; harness: string }[] }>('run.list', {})
  expect(runs.find((run) => run.task === 'write the changelog')).toMatchObject({ workspace_id: docs.id, harness: 'claude' })

  // The new session opens full screen over the tab bar; Back leaves it.
  await expect(page.getByRole('heading', { name: 'write the changelog', exact: true })).toBeVisible()
  await expect(tabs).toBeHidden()
  await page.getByRole('button', { name: 'Back', exact: true }).tap()

  await page.setViewportSize({ width: 430, height: 800 })
  await tabs.getByRole('button', { name: 'Sessions' }).tap()
  await page.getByRole('radio', { name: 'Lanes' }).tap()
  // Lanes open on the active workspace, shop; the new session ran in docs.
  await page.getByRole('button', { name: 'Filters' }).tap()
  await page.getByRole('combobox', { name: 'Workspace' }).tap()
  await page.getByRole('option', { name: 'All workspaces' }).tap()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('button', { name: 'Filters, 1 changed' })).toBeVisible()
  await expect(page.getByRole('treeitem', { name: /^write the changelog/ })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
})

test('a shared prompt fills + New without launching and leaves the address', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 360, height: 760 })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'))
  cloudfield.installAgent(await memberID(alice), 'claude')
  const url = new URL(alice.url)
  url.searchParams.set('new', '1')
  url.searchParams.set('prompt', 'hi')
  await page.goto(url.toString())

  const sheet = page.getByRole('region', { name: 'New session' })
  await expect(sheet.getByLabel('Task')).toHaveValue('hi')
  await expect(sheet.getByRole('status').filter({ hasText: 'Shared from another app' })).toContainText('2 characters, 1 line')
  // Launch could start a session now; none starts until it is tapped.
  await expect(sheet.getByRole('button', { name: 'Launch', exact: true })).toBeEnabled()
  await page.waitForTimeout(2000)
  await expect.poll(() => new URL(page.url()).searchParams.has('prompt')).toBe(false)
  expect(new URL(page.url()).searchParams.has('new')).toBe(false)
  const { runs } = await alice.api.rpc<{ runs: unknown[] | null }>('run.list', {})
  expect(runs ?? []).toHaveLength(0)

  await page.reload()
  await expect(page.getByRole('navigation', { name: 'Main navigation' })).toBeVisible()
  // The address keeps New session open; the shared text is not handed over again.
  await expect(sheet).toBeVisible()
  await expect(sheet.getByRole('status').filter({ hasText: 'Shared from another app' })).toHaveCount(0)
})

test('closing New session on a phone keeps the form as a draft to restore', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 360, height: 760 })
  await page.emulateMedia({ colorScheme: 'dark' })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'))
  cloudfield.installAgent(await memberID(alice), 'claude')
  await page.goto(alice.url)

  const open = page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'New session' })
  const sheet = page.getByRole('region', { name: 'New session' })
  await open.tap()
  await sheet.getByLabel('Task').fill('Check the mobile release')
  await sheet.getByRole('button', { name: 'Close', exact: true }).tap()
  await expect(sheet).toBeHidden()
  const closed = () => page.evaluate(() => Object.keys(localStorage).filter((key) => key.startsWith('cloudfield.launch-drafts.closed.v1:')).map((key) => JSON.parse(localStorage.getItem(key)!) as { task: string }[]))
  await expect.poll(closed).toMatchObject([[{ task: 'Check the mobile release' }]])

  await page.reload()
  await open.tap()
  await expect(sheet.getByLabel('Task')).toHaveValue('')
  const offer = sheet.getByRole('region', { name: 'Closed drafts' })
  await expect(offer.getByText('Check the mobile release')).toBeVisible()
  await offer.getByRole('button', { name: 'Restore' }).tap()
  await expect(sheet.getByLabel('Task')).toHaveValue('Check the mobile release')
  await expect(offer).toHaveCount(0)
  await expect(sheet.getByRole('button', { name: 'Delete draft' })).toBeVisible()
  await expect.poll(closed).toEqual([])
})
