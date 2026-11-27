import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

test.use({ colorScheme: 'dark' })
for (const width of [1440, 412]) {
  test(`switch dialog recovers from an account lookup failure at ${width}px`, async ({ page, aether }, testInfo) => {
    await page.setViewportSize({ width, height: 900 })
    const alice = await aether.member('alice')
    const repo = await aether.seedRepo('project')
    await seedWorkspace(alice, aether.server.addr, repo)
    const owner = await memberID(alice)
    const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
    const now = new Date().toISOString()
    let run = { id: 'run-design', workspace_id: workspaces[0].id, member_id: owner,
      account_member_id: owner, task: 'Tidy the importer', title: 'Tidy the importer',
      harness: 'codex', mode: 'acp', status: 'running', state: 'working', status_seq: 1,
      branch: 'cloudfield/run-design', started_at: now, created_at: now, finished_at: null }
    await page.route('**/api/v1/run.list', async (route) => {
      const list = await (await route.fetch()).json()
      await route.fulfill({ json: { ...list, runs: [...(list.runs ?? []), run] } })
    })
    await page.route('**/api/v1/run.get', async (route) => {
      if (route.request().postDataJSON()?.run_id !== run.id) return route.fallback()
      await route.fulfill({ json: { run } })
    })
    await page.route('**/api/v1/account.list', (route) => route.fulfill({
      json: { accounts: [{ id: owner, display_name: 'Alice' }, { id: 'mem-bob', display_name: 'Bob' }], shared_with: [] },
    }))
    let refuseBob = true
    await page.route('**/api/v1/agent.list', (route) => {
      if (route.request().postDataJSON()?.account_member_id === 'mem-bob' && refuseBob) {
        refuseBob = false
        return route.fulfill({ status: 503, json: { error: { code: -32004, message: 'Could not load Bob’s agents' } } })
      }
      return route.fulfill({ json: { agents: [{ name: 'codex', display_name: 'Codex', enhanced_installed: true }, { name: 'claude', display_name: 'Claude Code', enhanced_installed: true }] } })
    })
    let switched: unknown
    await page.route('**/api/v1/run.agent.switch', (route) => {
      switched = route.request().postDataJSON()
      run = { ...run, harness: 'claude', account_member_id: 'mem-bob' }
      return route.fulfill({ json: { run } })
    })
    await page.goto(`${alice.url}&run=${run.id}`)
    const button = page.getByRole('button', { name: 'Switch agent or account' })
    if (width === 412) {
      await page.getByRole('button', { name: 'More', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Session details' }).click()
    } else if (!(await button.isVisible())) {
      const show = page.getByRole('button', { name: 'Show details', exact: true })
      await show.or(button).first().waitFor()
      if (await show.isVisible()) await show.click()
    }
    await button.click()
    const dialog = page.getByRole('dialog', { name: 'Switch agent or account' })
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(button).toBeFocused()
    await button.click()
    await dialog.getByRole('combobox', { name: 'Account' }).click()
    await page.getByRole('option', { name: 'Bob' }).click()
    await expect(dialog.getByRole('alert')).toContainText('Could not load Bob’s agents')
    await expect(dialog.getByRole('button', { name: 'Switch', exact: true })).toBeDisabled()
    await expect(dialog.getByRole('combobox', { name: 'Agent' })).toBeDisabled()
    await dialog.getByRole('button', { name: 'Retry' }).click()
    await dialog.getByRole('combobox', { name: 'Agent' }).click()
    await page.getByRole('option', { name: 'Claude Code' }).click()
    await dialog.getByRole('textbox', { name: 'Handoff notes (optional)' }).fill('Continue from the importer changes and finish the tests.')
    await page.screenshot({ path: testInfo.outputPath(`agent-switch-dark-${width}.png`), animations: 'disabled' })
    await dialog.getByRole('button', { name: 'Switch', exact: true }).click()
    await expect(dialog).toBeHidden()
    await expect(button).toBeFocused()
    expect(switched).toMatchObject({ run_id: run.id, agent: 'claude', account_member_id: 'mem-bob', handoff: 'Continue from the importer changes and finish the tests.' })
  })
}
