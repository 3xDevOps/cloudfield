import { agentLabels } from '../src/routes/agents/labels'
// The sign-in dialog on Agents adds a Claude Code login through the real
// server: its sign-in runs the stand-in `claude` in a container of its own,
// so every case needs Docker. See sign-in.ts for the stand-in's endings.

import { mkdirSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import type { Page } from '@playwright/test'

import { expect, test, type Aether, type Member } from './fixtures'
import { dockerReachable } from './harness/server'
import { join, memberID } from './harness/setup'
import { chooseKind, claudeRow, expectLink, memberWithStandIn, openAgents, pasteCode, signInDialog, startAdd, storedText } from './sign-in'

test.skip(!dockerReachable(), 'a sign-in runs in a container of its own')

test.use({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })

test('adds a subscription login and shows what was added with its switches live', async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  await openAgents(page, alice)
  await startAdd(page, 'team-max')
  const dialog = signInDialog(page)
  await expect(dialog.locator('.xterm-rows')).toContainText('stand-in claude: started as: claude auth login')
  await expect(dialog.locator('.xterm-rows')).not.toContainText('--console')
  await expect(dialog.getByText(/If you do not finish, it stops in about 1[45] minutes and adds nothing\./)).toBeVisible()
  await pasteCode(dialog, 'sub-ada')
  await expect(dialog.getByRole('heading', { name: 'Added team-max' })).toBeVisible({ timeout: 60_000 })
  await expect(dialog.getByRole('status').first()).toHaveText('Subscription / max / ada@example.com / Test Org')
  await expect(dialog.getByText('Added second in your Claude Code login order.')).toBeVisible()
  const share = dialog.getByRole('switch', { name: 'Use for shares' })
  await expect(share).toBeChecked()
  await share.click()
  await expect(share).not.toBeChecked()
  await dialog.getByRole('button', { name: 'Done' }).click()
  await expect(dialog).toBeHidden()
  await claudeRow(page).getByRole('button', { name: /^Manage logins, / }).click()
  await expect(page.getByRole('heading', { name: 'Claude Code logins' })).toBeFocused()
  const row = page.getByRole('listitem', { name: 'Login team-max' })
  await expect(row).toContainText('ada@example.com / Test Org')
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

  await claudeRow(page).getByRole('button', { name: agentLabels.addLogin }).click()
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
  await startAdd(page, 'api', 'Anthropic Console')
  const dialog = signInDialog(page)
  await expect(dialog.locator('.xterm-rows')).toContainText('stand-in claude: started as: claude auth login --console')
  await pasteCode(dialog, 'console-api')
  await expect(dialog.getByRole('heading', { name: 'Added api' })).toBeVisible({ timeout: 60_000 })
  await expect(dialog.getByRole('status').first()).toContainText('Console / api@example.com / Test Org')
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
    await startAdd(page, 'refused', ending.startsWith('apikey') ? 'Anthropic Console' : 'Claude subscription')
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

type Listed = { logins: { id: string; name: string; shared: boolean; problem?: string }[]; share_new: boolean }

/** Adds a login through the dialog with `code`, leaving its Use for shares as `shared` on the Name step, and closes Done. */
async function addLogin(page: Page, name: string, code: string, shared?: boolean) {
  await claudeRow(page).getByRole('button', { name: agentLabels.addLogin }).click()
  const dialog = signInDialog(page)
  await dialog.getByRole('textbox', { name: 'Name' }).fill(name)
  const share = dialog.getByRole('switch', { name: 'Use for shares' })
  if (shared !== undefined && (await share.getAttribute('aria-checked') === 'true') !== shared) await share.click()
  await dialog.getByRole('button', { name: 'Start sign-in' }).click()
  await expectLink(dialog)
  await pasteCode(dialog, code)
  await expect(dialog.getByRole('heading', { name: `Added ${name}` })).toBeVisible({ timeout: 60_000 })
  await dialog.getByRole('button', { name: 'Done' }).click()
  await expect(dialog).toBeHidden()
}

/** Signs member's added login out as an expired sign-in with no refresh token would: only its made-up credentials file changes. */
async function signOut(aether: Aether, member: Member, id: string) {
  const file = path.join(aether.server.dataDir, 'logins', await memberID(member), 'claude', id, 'credentials.json')
  writeFileSync(file, JSON.stringify({ claudeAiOauth: { accessToken: 'test-access', expiresAt: Date.now() - 60_000, scopes: ['user:inference'], subscriptionType: 'max' } }) + '\n', { mode: 0o600 })
}

test('a login is set to use usage credits and back, and shows what its sessions reported', async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  await openAgents(page, alice)
  await addLogin(page, 'work', 'sub-work')
  await claudeRow(page).getByRole('button', { name: /^Manage logins, / }).click()
  const row = page.getByRole('listitem', { name: 'Login work' })
  const credits = row.getByRole('switch', { name: 'Use usage credits' })
  type Credits = { logins: { name: string; usage_credits?: boolean }[] }
  const saved = async () => (await alice.api.rpc<Credits>('agent.login.list', { agent: 'claude' })).logins.find((login) => login.name === 'work')?.usage_credits
  await expect(credits).not.toBeChecked()
  await credits.click()
  await expect(credits).toBeChecked()
  expect(await saved()).toBe(true)
  await expect(row).not.toContainText('Claude refused at the limit')
  await expect(row).not.toContainText('Using usage credits')

  // Only a real Claude Code session reports either, so the server's list gets them here.
  const planted = { credits_refused_until: new Date(Date.now() + 20 * 60_000).toISOString(), using_credits_at: new Date().toISOString() }
  await page.route('**/api/v1/agent.login.list', async (route) => {
    const response = await route.fetch()
    const list = await response.json() as Credits
    await route.fulfill({ response, json: { ...list, logins: list.logins.map((login) => (login.name === 'work' ? { ...login, ...planted } : login)) } })
  })
  await page.reload()
  await claudeRow(page).getByRole('button', { name: /^Manage logins, / }).click()
  await expect(row).toContainText(/Claude refused at the limit\. Passed over until .+\./)
  await expect(row.getByText('Using usage credits', { exact: true })).toBeVisible()
  await expect(row).toContainText(/A session on this login reported using usage credits at .+\./)
  await page.unroute('**/api/v1/agent.login.list')

  await credits.click()
  await expect(credits).not.toBeChecked()
  expect(await saved()).toBeUndefined()
})

test('the share choice made on one add is where the next add starts', async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  const bob = await aether.member('bob')
  await join(alice, bob, aether.server, 'bob')
  await alice.api.rpc('account.share', { member_id: await memberID(bob) })
  await openAgents(page, alice)
  await addLogin(page, 'first', 'sub-first', false)
  expect((await alice.api.rpc<Listed>('agent.login.list', { agent: 'claude' })).share_new).toBe(false)

  await claudeRow(page).getByRole('button', { name: agentLabels.addLogin }).click()
  const dialog = signInDialog(page)
  const share = dialog.getByRole('switch', { name: 'Use for shares' })
  await expect(share).not.toBeChecked()
  await expect(share).toBeEnabled()
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await addLogin(page, 'second', 'sub-second')
  const { logins } = await alice.api.rpc<Listed>('agent.login.list', { agent: 'claude' })
  expect(logins.filter((login) => login.name !== 'default').map((login) => [login.name, login.shared])).toEqual([['first', false], ['second', false]])
})

test('Sign in again of a signed-out added login keeps it in place', async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  await openAgents(page, alice)
  await addLogin(page, 'work', 'sub-work')
  const before = (await alice.api.rpc<Listed>('agent.login.list', { agent: 'claude' })).logins.find((login) => login.name === 'work')!
  await signOut(aether, alice, before.id)
  await page.reload()
  await claudeRow(page).getByRole('button', { name: /^Manage logins, / }).click()
  const row = page.getByRole('listitem', { name: 'Login work' })
  await row.getByRole('button', { name: 'Sign in again to work' }).click()
  const dialog = signInDialog(page)
  await expect(dialog.getByRole('heading', { name: 'Sign in to work again' })).toBeVisible()
  await dialog.getByRole('button', { name: 'Start sign-in' }).click()
  await expectLink(dialog)
  await pasteCode(dialog, 'sub-work')
  await expect(dialog.getByRole('heading', { name: 'Signed in again: work' })).toBeVisible({ timeout: 60_000 })
  await expect(dialog.getByText('Kept second in your Claude Code login order.')).toBeVisible()
  const after = (await alice.api.rpc<Listed>('agent.login.list', { agent: 'claude' })).logins.find((login) => login.id === before.id)!
  expect(after.name).toBe('work')
  expect(after.problem).toBeUndefined()
})

test("Sign in again to another account shows the server's refusal and leaves the login as it was", async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  await openAgents(page, alice)
  await addLogin(page, 'work', 'sub-work')
  const before = (await alice.api.rpc<Listed>('agent.login.list', { agent: 'claude' })).logins.find((login) => login.name === 'work')!
  await signOut(aether, alice, before.id)
  await page.reload()
  await claudeRow(page).getByRole('button', { name: /^Manage logins, / }).click()
  await page.getByRole('listitem', { name: 'Login work' }).getByRole('button', { name: 'Sign in again to work' }).click()
  const dialog = signInDialog(page)
  await dialog.getByRole('button', { name: 'Start sign-in' }).click()
  await expectLink(dialog)
  await pasteCode(dialog, 'sub-other')
  await expect(dialog.getByRole('alert')).toHaveText(
    'agent.login.result: this sign-in is other@example.com in organisation Test Org, not work@example.com in organisation Test Org, the account your login "work" holds, so it was not signed in again; add it as a new login',
    { timeout: 60_000 },
  )
  await expect(dialog.getByRole('heading', { name: 'Not signed in again: work' })).toBeVisible()
  const after = (await alice.api.rpc<Listed>('agent.login.list', { agent: 'claude' })).logins.find((login) => login.id === before.id)!
  expect(after.problem).toBeDefined()
})

test('Switch account beside Run signs a signed-in default login in with the Console, and Done says when the subscription file still signs it in', async ({ page, aether }) => {
  const alice = await memberWithStandIn(aether, 'alice')
  const credentials = path.join(aether.server.memberHome(await memberID(alice)), '.claude', '.credentials.json')
  mkdirSync(path.dirname(credentials), { recursive: true })
  const expiresAt = Date.now() + 365 * 24 * 60 * 60 * 1000
  writeFileSync(credentials, JSON.stringify({ claudeAiOauth: { accessToken: 'fixture-access', refreshToken: 'fixture-refresh', expiresAt, subscriptionType: 'max' } }) + '\n', { mode: 0o600 })
  await openAgents(page, alice)
  // console- leaves the subscription file, which Claude Code uses first; consoleclear- empties it in place.
  for (const code of ['console-ivy', 'consoleclear-ivy']) {
    await claudeRow(page).getByRole('button', { name: 'Run Claude Code' }).waitFor()
    await claudeRow(page).getByRole('button', { name: 'Switch the account of Claude Code' }).click()
    const dialog = signInDialog(page)
    await expect(dialog.getByRole('heading', { name: 'Switch Claude Code account' })).toBeVisible()
    await chooseKind(dialog, 'Anthropic Console')
    await dialog.getByRole('button', { name: 'Start sign-in' }).click()
    await expectLink(dialog)
    await expect(dialog.locator('.xterm-rows')).toContainText('stand-in claude: started as: claude auth login --console')
    await pasteCode(dialog, code)
    await expect(dialog.getByRole('button', { name: 'Done' })).toBeVisible({ timeout: 60_000 })
    if (code === 'console-ivy') {
      await expect(dialog.getByRole('alert')).toHaveText(/^Claude Code may still use your Claude subscription: ~\/\.claude\/\.credentials\.json still holds it, though you chose Anthropic Console\. /)
      await expect(dialog.getByRole('status').first()).toHaveText('Subscription / max')
    } else {
      await expect(dialog.getByRole('status').first()).toHaveText('Console / ivy@example.com / Test OrgBilled per useBilled per use to Test Org')
      await expect(dialog.getByRole('alert')).toHaveCount(0)
    }
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(dialog).toBeHidden()
  }
  const logins = (await alice.api.rpc<{ logins: { id: string; kind?: string }[] }>('agent.login.list', { agent: 'claude' })).logins
  expect(logins.find((login) => login.id === 'default')?.kind).toBe('console')
})
