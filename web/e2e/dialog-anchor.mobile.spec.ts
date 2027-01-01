import { seedWorkspace } from './harness/setup'
import { expect, shrinkToKeyboardHeight, test } from './mobile'

test('a confirm opens as a sheet along the bottom of a phone screen', async ({
  page,
  cloudfield,
}) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>(
    'workspace.list',
  )
  // A short dialog is the only kind that can tell a sheet from a centred box.
  await alice.api.rpc('template.save', {
    workspace_id: workspaces[0].id,
    name: 'nightly',
    task: 'run the nightly sweep',
    harness: 'fake',
  })

  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'More' }).tap()
  await page.getByRole('dialog', { name: 'More' }).getByRole('button', { name: 'Automations', exact: true }).tap()
  await page.getByRole('option', { name: 'Template nightly' }).tap()
  await page.getByRole('button', { name: 'More for nightly' }).tap()
  await page.getByRole('menuitem', { name: 'Delete' }).tap()

  const confirm = page.getByRole('alertdialog')
  await expect(confirm).toBeVisible()
  const viewport = await page.evaluate(() => ({ width: window.innerWidth, height: window.innerHeight }))
  await expect
    .poll(async () => {
      const box = await confirm.boundingBox()
      return box ? Math.round(box.y + box.height) : -1
    })
    .toBe(viewport.height)
  const box = await confirm.boundingBox()
  if (!box) throw new Error('the confirm did not render')
  expect(Math.round(box.width)).toBe(viewport.width)
  expect(box.y).toBeGreaterThan(viewport.height / 2)
})

test('New session keeps its box and Launch in sight with the keyboard up', async ({
  page,
  cloudfield,
}) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)

  await page.goto(alice.url)
  await shrinkToKeyboardHeight(page)

  await page
    .getByRole('navigation', { name: 'Main navigation' })
    .getByRole('button', { name: 'New session' })
    .tap()

  const launchPage = page.getByRole('region', { name: 'New session' })
  const task = launchPage.getByLabel('Task')
  await expect(task).toBeFocused()
  await expect(task).toBeInViewport()
  await expect(launchPage.getByRole('button', { name: 'Launch' })).toBeInViewport({
    ratio: 1,
  })
})

test('a launch refusal sits under the stations, scrolled into view, not over the box', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)

  await page.goto(alice.url)
  await page
    .getByRole('navigation', { name: 'Main navigation' })
    .getByRole('button', { name: 'New session' })
    .tap()
  const launchPage = page.getByRole('region', { name: 'New session' })
  await launchPage.getByRole('combobox', { name: 'Agent' }).tap()
  await page.getByRole('option', { name: 'custom' }).tap()
  await launchPage.getByLabel('Task').fill('say hello')
  await launchPage.getByRole('button', { name: 'Launch', exact: true }).tap()

  const refusal = launchPage.getByRole('alert').filter({ hasText: 'Launch failed' })
  await expect(refusal).toBeInViewport()
  const callout = await refusal.boundingBox()
  const task = await launchPage.getByLabel('Task').boundingBox()
  const guardrails = await launchPage.getByRole('group', { name: /^Guardrails$/i }).boundingBox()
  if (!task || !callout || !guardrails) throw new Error('New session did not render')
  expect(callout.y).toBeGreaterThanOrEqual(guardrails.y + guardrails.height)
  expect(callout.y).toBeGreaterThanOrEqual(task.y + task.height)
  await expect(launchPage.getByLabel('Task')).toHaveValue('say hello')
})
