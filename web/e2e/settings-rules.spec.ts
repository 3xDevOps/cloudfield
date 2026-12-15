// Settings → Rules against a real gateway and server, with the member's
// rules answered by rules-script.ts until the server serves
// assistant.memory.rules.*: the page's groups, the params its buttons send,
// the Lift confirmation, the Assistant-off add, a missing link and the
// Waiting on you line. Which member a row belongs to and what a rule makes
// wait are the server's (internal/store member_rules tests).

import { expect, test } from './fixtures'
import { join, signInAdmin } from './harness/setup'
import { RulesSettings } from './pages/rules-settings'
import { assistantStatus, lapsedRule, rule, scriptRules } from './rules-script'

test.use({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })

test('a rule said in the Assistant shows with its words, until date and Enforced (acceptance 2)', async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const said = rule()
  await scriptRules(page, [said])
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  const row = rules.rule(said.words)
  await expect(rules.group('Enforced')).toContainText(said.words)
  await expect(row.getByText('Enforced', { exact: true })).toBeVisible()
  await expect(row).toContainText(`until ${new Date(said.until_at!).toLocaleDateString('en-GB', { day: 'numeric', month: 'short' })}`)
  await expect(row).toContainText('because we are mid-freeze')
  await expect(row).toContainText('Enforced as: Asks you before anything in shop that changes files under db/migrations/.')
  await expect(rules.toggle(said.words)).toHaveAttribute('aria-checked', 'true')
})

test('after its end the rule is listed as lapsed and Remove takes it off (acceptance 25)', async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const ended = lapsedRule()
  const server = await scriptRules(page, [ended])
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  const row = rules.rule(ended.words)
  await expect(rules.group('Lapsed')).toContainText(ended.words)
  await expect(row.getByText(/^Ended /)).toBeVisible()
  await expect(row.getByText('Enforced', { exact: true })).toHaveCount(0)
  await expect(row).toContainText('It no longer applies.')
  await expect(row.getByRole('button', { name: 'Keep…' })).toBeVisible()
  await row.getByRole('button', { name: 'Remove' }).click()
  await expect.poll(() => server.sent.filter((s) => s.method === 'assistant.memory.rules.remove').map((s) => s.params)).toEqual([{ id: ended.id }])
  await expect(row).toHaveCount(0)
  await expect(rules.group('Lapsed')).toHaveCount(0)
})

test("forgetting a narrowing rule's words keeps the restriction until lifted", async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const said = rule({ sentence: 'Asks you before closing any session in shop.', words: 'never close a session in shop without me' })
  const server = await scriptRules(page, [said])
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()
  await expect(rules.rule(said.words)).toBeVisible()

  // Forget of the words (Settings → Memory) holds the rule: no words, the restriction stays.
  server.set([{ ...said, words: '', reason: '', held: true, held_at: new Date().toISOString() }])
  await page.reload()
  const hold = rules.hold('Asks you before closing any session in shop.')
  await expect(hold).toBeVisible()
  await expect(hold).not.toContainText(said.words)
  await expect(hold.getByRole('button', { name: 'Review restriction: Asks you before closing any session in shop.' })).toBeVisible()

  await hold.getByRole('button', { name: 'Lift restriction: Asks you before closing any session in shop.' }).click()
  const confirm = page.getByRole('alertdialog', { name: 'Lift this restriction?' })
  await expect(confirm).toContainText('Your Assistant will no longer ask you before closing any session in shop because of it. Your other rules and the default still apply.')
  await confirm.getByRole('button', { name: 'Cancel' }).click()
  expect(server.sent.some((s) => s.method === 'assistant.memory.rules.lift_hold')).toBe(false)
  await expect(hold).toBeVisible()

  await hold.getByRole('button', { name: /^Lift restriction/ }).click()
  await confirm.getByRole('button', { name: 'Lift', exact: true }).click()
  await expect.poll(() => server.sent.filter((s) => s.method === 'assistant.memory.rules.lift_hold').map((s) => s.params)).toEqual([{ id: said.id }])
  await expect(hold).toHaveCount(0)
})

test('a rule typed on the page with the Assistant off is saved judged and listed', async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const server = await scriptRules(page, [], assistantStatus({ use_assistant: false }))
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  await expect(page.getByText('The Assistant is off. Your rules are kept and wait. When you turn it on, it lists what resumes before anything passes.')).toBeVisible()
  await expect(rules.add.getByRole('button', { name: 'Ask for an enforced rule' })).toHaveCount(0)
  await rules.add.getByRole('textbox', { name: 'Add a rule' }).fill('ask me before touching the billing service')
  await rules.add.getByRole('button', { name: 'Add', exact: true }).click()
  await expect.poll(() => server.sent.filter((s) => s.method === 'assistant.memory.rules.add').map((s) => s.params)).toEqual([{ words: 'ask me before touching the billing service' }])
  const row = rules.rule('ask me before touching the billing service')
  await expect(rules.group('Judged')).toContainText('ask me before touching the billing service')
  await expect(row.getByText('Judged', { exact: true })).toBeVisible()
  await expect(row).toContainText('You wrote this on')
})

test("member-b's Rules page holds none of member-a's rules and a link to one reads as missing", async ({ page, browser, aether }) => {
  const memberA = await aether.member('member-a')
  const memberB = await aether.member('member-b')
  await signInAdmin(memberA, aether.server)
  await join(memberA, memberB, aether.server, 'member-b')
  const own = rule()
  await scriptRules(page, [own])
  await page.goto(memberA.url)
  const rulesA = new RulesSettings(page)
  await rulesA.open()
  await expect(rulesA.rule(own.words)).toBeVisible()

  const contextB = await browser.newContext({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })
  const pageB = await contextB.newPage()
  await scriptRules(pageB, [])
  const link = new URL(memberB.url)
  link.searchParams.set('page', 'settings')
  link.searchParams.set('id', 'rules')
  link.searchParams.set('entry', own.id)
  await pageB.goto(link.toString())
  await expect(pageB.getByText('That rule does not exist. It may have been forgotten.')).toBeVisible()
  await expect(pageB.getByText('No rules yet')).toBeVisible()
  await expect(pageB.getByText(own.words)).toHaveCount(0)
  await contextB.close()
})

test('keyboard alone switches a rule off, edits it and opens its history; the switch is named by its words', async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const said = rule()
  const server = await scriptRules(page, [said])
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  const toggle = rules.toggle(said.words)
  await toggle.focus()
  await page.keyboard.press('Space')
  await expect.poll(() => server.sent.find((s) => s.method === 'assistant.memory.rules.set_state')?.params).toMatchObject({ id: said.id, state: 'off' })
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await expect(toggle).toBeFocused()
  await page.keyboard.press('Space')
  await expect(toggle).toHaveAttribute('aria-checked', 'true')

  const row = rules.rule(said.words)
  await page.keyboard.press('Tab')
  await expect(row.getByRole('button', { name: 'Edit' })).toBeFocused()
  await page.keyboard.press('Enter')
  const words = page.getByRole('textbox', { name: 'Rule words' })
  await words.press('End')
  await page.keyboard.type(' this week')
  await page.getByRole('button', { name: 'Save', exact: true }).focus()
  await page.keyboard.press('Enter')
  await expect.poll(() => server.sent.find((s) => s.method === 'assistant.memory.rules.edit')?.params).toMatchObject({ words: `${said.words} this week` })

  const edited = rules.rule(`${said.words} this week`)
  await edited.getByRole('button', { name: /^History/ }).focus()
  await page.keyboard.press('Enter')
  await expect(rules.detail).toBeVisible()
  await expect(rules.detail).toContainText(`${said.words} this week`)
  await page.keyboard.press('Escape')
  await expect(rules.detail).toBeHidden()
})

test("an enforced rule's card is linked from its row and the line leaves once it is approved", async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const since = new Date(Date.now() - 80 * 60_000).toISOString()
  const card = { id: 'conf-rule', method: 'run.close', summary: 'Close session run-scripted', params: { run_id: 'run-scripted' }, created_at: since, expires_at: new Date(Date.now() + 600_000).toISOString() }
  const said = rule({ waiting: { count: 1, oldest_at: since, items: [{ kind: 'card', id: card.id, run_id: 'run-scripted', since }] } })
  const server = await scriptRules(page, [said], assistantStatus({ confirmations: [card] }))
  await page.route('**/api/v1/assistant.confirm', (route) => {
    server.set([{ ...said, waiting: { count: 0, oldest_at: since, items: [] } }])
    server.status(assistantStatus())
    return route.fulfill({ json: {} })
  })
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  const row = rules.rule(said.words)
  await expect(row).toContainText('Waiting on you: 1 · oldest 1 h 20 min')
  await row.getByRole('button', { name: 'Card on run-scripted' }).click()
  const assistant = page.getByRole('complementary', { name: 'Assistant' })
  const pending = assistant.getByRole('group', { name: /^Approve this action\?/ })
  await pending.getByRole('button', { name: 'Approve', exact: true }).click()
  await expect(row).not.toContainText('Waiting on you')
})
