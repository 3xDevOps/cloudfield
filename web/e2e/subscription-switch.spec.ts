import { agentLabels } from '../src/routes/agents/labels'
import { mkdirSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID } from './harness/setup'
import { chooseKind, claudeRow, expectLink, memberWithStandIn, openAgents, pasteCode, signInDialog } from './sign-in'

test.skip(!dockerReachable(), 'a subscription switch needs Docker to replace the sandbox')
test.use({ colorScheme: 'dark' })

for (const viewport of [{ width: 1440, height: 900 }, { width: 412, height: 839 }]) {
  test(`switch a live session's subscription at ${viewport.width}px`, async ({ page, cloudfield }, info) => {
    await page.setViewportSize(viewport)
    const alice = await memberWithStandIn(cloudfield, 'alice', await cloudfield.seedRepo('project'))
    const id = await memberID(alice)
    const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
    const file = path.join(cloudfield.server.memberHome(id), '.claude', '.credentials.json')
    mkdirSync(path.dirname(file), { recursive: true })
    writeFileSync(file, JSON.stringify({ claudeAiOauth: {
      accessToken: 'fixture-default', refreshToken: 'fixture-refresh',
      expiresAt: Date.now() + 86_400_000, scopes: ['user:inference'],
    } }), { mode: 0o600 })

    await openAgents(page, alice)
    await claudeRow(page).getByRole('button', { name: agentLabels.addLogin }).click()
    const signIn = signInDialog(page)
    await chooseKind(signIn, 'Claude subscription')
    const start = signIn.getByRole('button', { name: 'Start sign-in' })
    await expect(async () => {
      await signIn.getByRole('textbox', { name: 'Name' }).fill('work')
      await expect(start).toBeEnabled({ timeout: 1000 })
    }).toPass()
    await start.click()
    await expectLink(signIn)
    await pasteCode(signIn, 'sub-work')
    await expect(signIn.getByRole('heading', { name: 'Added work' })).toBeVisible({ timeout: 60_000 })
    await signIn.getByRole('button', { name: 'Done' }).click()
    cloudfield.installClaudeACPMock(id)

    const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
      workspace_id: workspaces[0].id, harness: 'claude', mode: 'acp', task: 'demo', login: 'default',
    })
    await page.goto(`${alice.url}&run=${run.id}`)
    const chat = page.getByRole('log', { name: 'Chat' })
    await expect(chat.getByText(/^Finished/).first()).toBeVisible({ timeout: 60_000 })
    const more = page.getByRole('button', { name: 'More', exact: true }).first()
    await more.click()
    await page.getByRole('menuitem', { name: 'Switch subscription…' }).click()
    const dialog = page.getByRole('dialog', { name: 'Switch subscription' })
    const pick = dialog.getByRole('combobox', { name: 'New subscription' })
    await expect(pick).toBeEnabled()
    await pick.click()
    await page.getByRole('option', { name: /\(work\)/ }).click()
    await page.screenshot({ path: info.outputPath('switch-subscription.png') })
    await dialog.getByRole('button', { name: 'Switch subscription' }).click()
    await expect(dialog).toBeHidden({ timeout: 60_000 })
    await expect(more).toBeFocused()
    await expect(chat.getByText(/^Finished/).first()).toBeVisible()
    const updated = await alice.api.rpc<{ run: { id: string; account_login_name: string } }>('run.get', { run_id: run.id })
    expect(updated.run).toMatchObject({ id: run.id, account_login_name: 'work' })
  })
}
