import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { contextScenario } from './run-context'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('Details shows the context pack a session got, no pack before the switch, and nothing with the switch off', async ({ page, cloudfield }) => {
  const { alice, workspaceID, before, after, shortRules } = await contextScenario(cloudfield)
  await page.setViewportSize({ width: 1280, height: 900 })
  const context = page.getByRole('complementary', { name: 'Session details' }).getByRole('region', { name: 'Context' })

  await page.goto(`${alice.url}&run=${after}`)
  await expect(context.getByText(/^v1\s\/\sbuilt at launch, [^.]+(ago|now)$/)).toBeVisible()
  await expect(context.getByText('given', { exact: true })).toBeVisible()
  await expect(context.getByText('system prompt', { exact: true })).toBeVisible()
  await expect(context.getByText(/^\d authority items? did not fit the pack's size limit\./)).toBeVisible()
  const authority = context.getByRole('heading', { name: /^Authority \d+$/ }).locator('../..')
  for (const rule of shortRules) {
    await expect(authority.getByText(rule, { exact: true })).toBeVisible()
  }
  await expect(authority.getByText(/^v1 \/ always on for this workspace \/ approved by admin/).first()).toBeVisible()
  const held = context.getByRole('heading', { name: /^Not given in full \d+$/ }).locator('../..')
  await expect(held.getByText(/ \/ (id only|counted only: the pack did not name its id)$/).first()).toBeVisible()
  await context.getByRole('button', { name: 'Show the pack text', exact: true }).click()
  await expect(context.getByText(new RegExp(`^<cloudfield-context session="${after}" version="1"`))).toBeVisible()

  await page.goto(`${alice.url}&run=${before}`)
  await expect(context.getByText('No context pack is recorded for this session.', { exact: true })).toBeVisible()

  await alice.api.rpc('workspace.settings', { workspace_id: workspaceID, knowledge: false })
  await page.goto(`${alice.url}&run=${after}`)
  await expect(page.getByRole('complementary', { name: 'Session details' }).getByRole('region', { name: 'Details' })).toBeVisible()
  await expect(context).toHaveCount(0)
})
