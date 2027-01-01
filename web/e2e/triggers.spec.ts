// A tool is connected to a template on the Automations page: the real server makes its address and key, and the page
// says what launches the template. No edge answers at edge.example, so no request arrives here;
// internal/edge/edgetest/trigger_test.go sends one through a real edge.

import { expect, test, type Cloudfield } from './fixtures'
import { seedWorkspace } from './harness/setup'

async function template(cloudfield: Cloudfield) {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace_id = workspaces[0].id
  await alice.api.rpc('template.save', { workspace_id, name: 'fix-errors', task: 'Find the cause and fix it.', harness: 'fake', mode: 'headless' })
  return { alice, workspace_id }
}

test.describe('with an edge', () => {
  test.use({ serverOptions: { args: ['--edge-url', 'https://edge.example'] }, permissions: ['clipboard-read', 'clipboard-write'] })

  test('a tool is connected to a template, given its key once, and disconnected', async ({ page, cloudfield }) => {
    const { alice, workspace_id } = await template(cloudfield)
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto(alice.url)
    await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Automations', exact: true }).click()
    const tools = page.getByRole('region', { name: 'Trigger on web request' })
    await tools.getByRole('button', { name: 'Datadog: Connect' }).click()
    const dialog = page.getByRole('dialog', { name: /^Datadog/ })
    await dialog.getByRole('combobox', { name: 'Template' }).click()
    await page.getByRole('option', { name: 'fix-errors', exact: true }).click()
    await dialog.getByRole('button', { name: 'Connect', exact: true }).click()
    await expect(dialog.getByText('Listening for the first request')).toBeVisible()

    const { triggers } = await alice.api.rpc<{ triggers: { id: string; template: string; url: string }[] }>('trigger.list', { workspace_id })
    expect(triggers).toEqual([expect.objectContaining({ template: 'fix-errors', provider: 'datadog', hourly_limit: 5 })])
    await expect(dialog.getByText(triggers[0].url)).toBeVisible()
    await dialog.getByRole('button', { name: /Copy/ }).last().click()
    await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toMatch(/^\{"Authorization":"Bearer \w{20,}"\}$/)
    await dialog.getByRole('button', { name: 'Done' }).click()

    await expect(tools.getByRole('button', { name: 'Datadog: Waiting for a request' })).toBeVisible()
    await page.getByRole('region', { name: 'fix-errors' }).getByRole('button', { name: /^Datadog/ }).click()
    await expect(dialog.getByText('The key was shown once, when it was made.')).toBeVisible()
    await dialog.getByRole('button', { name: 'Disconnect…' }).click()
    await page.getByRole('dialog', { name: 'Disconnect Datadog?' }).getByRole('button', { name: 'Disconnect' }).click()
    await expect(tools.getByRole('button', { name: 'Datadog: Connect' })).toBeVisible()
    expect((await alice.api.rpc<{ triggers: unknown[] }>('trigger.list', { workspace_id })).triggers).toEqual([])
  })
})

test('a server without an edge says why no tool can reach it', async ({ page, cloudfield }) => {
  const { alice } = await template(cloudfield)
  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Automations', exact: true }).click()
  const tools = page.getByRole('region', { name: 'Trigger on web request' })
  await expect(tools.getByText(/This server has no edge/)).toBeVisible()
  await expect(tools.getByRole('button')).toHaveCount(0)
})
