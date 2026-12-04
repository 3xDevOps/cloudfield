// The sign-in dialog on Agents adds a Claude Code login through the real
// server: its sign-in runs the stand-in `claude` in a container of its own,
// so every case needs Docker. See sign-in.ts for the stand-in's endings.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { claudeRow, expectLink, memberWithStandIn, openAgents, pasteCode, signInDialog, startAdd, storedText } from './sign-in'

test.skip(!dockerReachable(), 'a sign-in runs in a container of its own')

test.use({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })

test('adds a subscription login and shows what was added with its switches live', async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  await openAgents(page, alice)
  await startAdd(page, 'team-max')
  const dialog = signInDialog(page)
  await expect(dialog.getByText(/If you do not finish, it stops in about 1[45] minutes and adds nothing\./)).toBeVisible()
  await pasteCode(dialog, 'sub-ada')
  await expect(dialog.getByRole('heading', { name: 'Added team-max' })).toBeVisible({ timeout: 60_000 })
  await expect(dialog.getByRole('status').first()).toHaveText('Subscription · max · ada@example.com · Test Org')
  await expect(dialog.getByText('Added as number 2 in your order.')).toBeVisible()
  const share = dialog.getByRole('switch', { name: 'Use for shares' })
  await expect(share).toBeChecked()
  await share.click()
  await expect(share).not.toBeChecked()
  await dialog.getByRole('button', { name: 'Done' }).click()
  await expect(dialog).toBeHidden()
  const row = claudeRow(page).getByRole('listitem', { name: 'Login team-max' })
  await expect(row).toContainText('ada@example.com · Test Org')
  await expect(row.getByRole('switch', { name: 'Use for shares' })).not.toBeChecked()
})

test('cancels a sign-in midway and adds nothing', async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  await openAgents(page, alice)
  await startAdd(page, 'spare')
  const dialog = signInDialog(page)
  await dialog.getByRole('button', { name: 'Cancel sign-in' }).click()
  await expect(dialog).toBeHidden({ timeout: 60_000 })
  await expect(claudeRow(page)).not.toContainText('still running')
  const { logins, sign_in } = await alice.api.rpc<{ logins: { name: string }[]; sign_in?: unknown }>('agent.login.list', { agent: 'claude' })
  expect(logins.map((login) => login.name)).toEqual(['default'])
  expect(sign_in).toBeUndefined()
})

test('a dialog opened after the sign-in printed its link still offers Open sign-in page and Copy link', async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  await openAgents(page, alice)
  await startAdd(page, 'late')
  const dialog = signInDialog(page)
  await dialog.getByRole('button', { name: 'Close' }).last().click()
  await expect(dialog).toBeHidden()
  await claudeRow(page).getByRole('button', { name: 'Return to the sign-in' }).click()
  await expect(dialog.getByRole('heading', { name: 'Sign in to late' })).toBeVisible()
  await expectLink(dialog)
  await dialog.getByRole('button', { name: 'Cancel sign-in' }).click()
  await expect(dialog).toBeHidden({ timeout: 60_000 })
})

test('a sign-in left running is offered again after a reload, and returns to it', async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  await openAgents(page, alice)
  await startAdd(page, 'later')
  const dialog = signInDialog(page)
  await dialog.getByRole('button', { name: 'Close' }).last().click()
  await expect(dialog).toBeHidden()
  await expect(claudeRow(page)).toContainText('Sign-in for later is still running')
  await page.reload()
  await expect(claudeRow(page)).toContainText('Sign-in for later is still running')
  await expect(claudeRow(page)).toContainText(/If you do not finish, it stops in about \d+ minutes? and adds nothing\./)

  await claudeRow(page).getByRole('button', { name: 'Add login' }).click()
  await expect(dialog.getByRole('status').filter({ hasText: 'Sign-in for later is still running' })).toBeVisible()
  await expect(dialog.getByRole('textbox', { name: 'Name' })).toHaveCount(0)
  await dialog.getByRole('button', { name: 'Return to the sign-in' }).click()
  await expect(dialog.getByRole('heading', { name: 'Sign in to later' })).toBeVisible()
  await expect(dialog.locator('.xterm-rows')).toContainText('Paste code here if prompted')
  await expectLink(dialog)
  await pasteCode(dialog, 'sub-later')
  await expect(dialog.getByRole('heading', { name: 'Added later' })).toBeVisible({ timeout: 60_000 })
})

test('a Console login is added unshared and says why', async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  await openAgents(page, alice)
  await startAdd(page, 'api')
  const dialog = signInDialog(page)
  await pasteCode(dialog, 'console-api')
  await expect(dialog.getByRole('heading', { name: 'Added api' })).toBeVisible({ timeout: 60_000 })
  await expect(dialog.getByRole('status').first()).toContainText('Console · api@example.com · Test Org')
  await expect(dialog.getByRole('switch', { name: 'Use for shares' })).not.toBeChecked()
  await expect(dialog.getByText(/^Off, because a teammate's session here would be charged per use to Test Org\./)).toBeVisible()
})

for (const [ending, text] of [
  ['apikey-key', 'the sign-in saved an Anthropic Console API key, which Cloudfield does not keep as an added login'],
  ['none-nothing', 'nothing was added'],
] as const) {
  test(`a sign-in ending ${ending.split('-')[0]} shows the server's refusal in the dialog and adds nothing`, async ({ page, aether }) => {
    const alice = await memberWithStandIn(aether, 'alice')
    await openAgents(page, alice)
    await startAdd(page, 'refused')
    const dialog = signInDialog(page)
    await pasteCode(dialog, ending)
    const alert = dialog.getByRole('alert').filter({ hasText: 'nothing was added' })
    await expect(alert).toContainText(text, { timeout: 60_000 })
    if (ending.startsWith('apikey')) {
      await expect(alert.getByRole('link', { name: 'docs/harnesses.md#use-an-api-key' })).toHaveAttribute('href', 'https://github.com/3xDevOps/cloudfield/blob/main/docs/harnesses.md#use-an-api-key')
    }
    await expect(dialog.getByRole('button', { name: 'Start again' })).toBeVisible()
    const { logins } = await alice.api.rpc<{ logins: { name: string }[] }>('agent.login.list', { agent: 'claude' })
    expect(logins.map((login) => login.name)).toEqual(['default'])
  })
}

test('nothing pasted into the sign-in is kept in the browser', async ({ page, aether }) => {
  const sentinel = 'zq7sentinel4k2'
  const alice = await memberWithStandIn(aether, 'alice')
  await openAgents(page, alice)
  await startAdd(page, 'leak')
  const dialog = signInDialog(page)
  await pasteCode(dialog, `none-${sentinel}`)
  await expect(dialog.getByRole('alert').filter({ hasText: 'nothing was added' })).toBeVisible({ timeout: 60_000 })
  expect(await storedText(page)).not.toContain(sentinel)
  await dialog.getByRole('button', { name: 'Close' }).last().click()
  await page.reload()
  await expect(claudeRow(page)).toBeVisible()
  expect(await storedText(page)).not.toContain(sentinel)
})
