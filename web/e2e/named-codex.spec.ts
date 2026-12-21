import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

test.use({ colorScheme: 'dark' })

for (const width of [390, 1440]) {
  test(`private Codex logins at ${width}px stay explicit from Agents to Launch`, async ({ page, aether }) => {
    const member = await aether.member('alice')
    await seedWorkspace(member, aether.server, await aether.seedRepo('project'))
    const owner = await memberID(member)
    await page.setViewportSize({ width, height: 844 })
    const agent = { name: 'codex', display_name: 'Codex', source: 'shipped', installed: true, login_found: false, api_key_login: true, login_command: 'codex login --device-auth' }
    const work = { id: 'lgn-work0000001', name: 'work', kind: 'subscription', automatic: false, shared: false, position: 1 }
    const project = { ...work, id: 'lgn-project0001', name: 'project', kind: 'api_key', per_use: true, position: 2 }
    await page.route('**/api/v1/agent.list', (route) => route.fulfill({ json: { agents: [agent] } }))
    await page.route('**/api/v1/agent.models', (route) => route.fulfill({ json: { models: [] } }))
    await page.route('**/api/v1/agent.login.list', (route) => route.fulfill({ json: {
      agent: 'codex', logins: [{ id: 'default', name: 'default', automatic: true, shared: true, position: 0 }, work, project],
    } }))
    await page.route('**/api/v1/account.usage', (route) => route.fulfill({ json: {
      account_member_id: owner, login: work.id,
      providers: [{ provider: 'codex', status: 'ok', checked_at: new Date().toISOString(), windows: [{ id: 'primary', label: 'Primary', used_percent: 30 }] }],
    } }))
    await page.route('**/api/v1/run.launch', (route) => route.fulfill({ status: 409, json: { error: { code: -32003, message: 'Fixture launch refused' } } }))
    const url = new URL(member.url)
    url.searchParams.set('page', 'agents')
    await page.goto(url.toString())
    await page.getByRole('button', { name: 'Add private login for Codex' }).click()
    const add = page.getByRole('dialog', { name: 'Add a private Codex login' })
    await expect(add.getByLabel('Name', { exact: true })).toBeVisible()
    await add.getByRole('button', { name: 'Cancel' }).click()
    const manage = page.getByRole('button', { name: /Manage private Codex logins/ })
    await manage.click()
    const panel = page.getByRole('region', { name: 'Private Codex logins' })
    await expect(panel.getByRole('meter', { name: 'Login work Primary used' })).toBeVisible()
    await expect(panel.getByRole('switch')).toHaveCount(0)
    await expect(panel.getByRole('button', { name: 'Replace API key for project' })).toBeVisible()
    await panel.getByRole('button', { name: 'All agents' }).click()
    await expect(manage).toBeFocused()
    if (width === 390) {
      await manage.click()
      await panel.getByRole('button', { name: 'New session' }).click()
    } else await page.getByRole('button', { name: 'Run Codex' }).click()
    const launch = page.getByRole('dialog', { name: 'New session' })
    await launch.getByLabel('Task', { exact: true }).fill('Check the example project')
    await launch.getByRole('button', { name: /^More options/ }).click()
    const login = launch.getByRole('combobox', { name: 'Login' })
    await expect(login).toHaveText('Default login')
    await login.click()
    await page.getByRole('option', { name: /^project/ }).click()
    await expect(launch.getByText(/Private login \/ API key \/ billed per use/)).toBeVisible()
    await expect(launch.getByRole('meter')).toHaveCount(0)
    const sent = page.waitForRequest('**/api/v1/run.launch')
    await launch.getByRole('button', { name: 'Launch', exact: true }).click()
    expect((await sent).postDataJSON()).toMatchObject({ harness: 'codex', login: project.id, no_fallback: true })
    await expect(launch.getByText('Launch failed')).toBeVisible()
  })
}
