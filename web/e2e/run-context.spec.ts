import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { contextScenario } from './run-context'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('Details shows the context pack a session got, the old brief before the switch, and nothing with the switch off', async ({ page, aether }) => {
  const { alice, workspaceID, before, after, shortRules } = await contextScenario(aether)
  await page.setViewportSize({ width: 1280, height: 900 })
  const context = page.getByRole('complementary', { name: 'Session details' }).getByRole('region', { name: 'Context' })

  await page.goto(`${alice.url}&run=${after}`)
  await expect(context.getByText(/^v1 · given at launch/)).toBeVisible()
  await expect(context.getByText('system prompt', { exact: true })).toBeVisible()
  await expect(context.getByText(/^\d authority items? over budget: named by id or counted, not given in full\.$/)).toBeVisible()
  const authority = context.getByRole('heading', { name: 'Authority', exact: true }).locator('..')
  for (const rule of shortRules) {
    await expect(authority.getByText(rule, { exact: true })).toBeVisible()
  }
  await expect(authority.getByText('always on for this workspace · approved by admin').first()).toBeVisible()
  const held = context.getByRole('heading', { name: 'Held back', exact: true }).locator('..')
  await expect(held.getByText(/^over budget: (named by id|counted only)$/).first()).toBeVisible()
  await context.getByRole('button', { name: 'Show the pack text', exact: true }).click()
  await expect(context.getByText(new RegExp(`^<cloudfield-context session="${after}" version="1"`))).toBeVisible()

  await page.goto(`${alice.url}&run=${before}`)
  await expect(context.getByText(/^This session got the team memory brief, not a context pack\./)).toBeVisible()

  await alice.api.rpc('workspace.settings', { workspace_id: workspaceID, knowledge: false })
  await page.goto(`${alice.url}&run=${after}`)
  await expect(page.getByRole('complementary', { name: 'Session details' }).getByRole('region', { name: 'Details' })).toBeVisible()
  await expect(context).toHaveCount(0)
})
