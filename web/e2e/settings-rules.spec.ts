// Settings → Rules against a real gateway and a server with
// `--assistant-memory`: rules a person types are saved, edited, switched,
// lapse, are removed and forgotten by the server's own
// assistant.memory.rules.* and assistant.memory.forget. Only what a live
// Assistant makes (an enforced rule, a kept restriction, a card a rule
// raised) is added by agent-rules.ts.

import type { MemberRule } from '../src/lib/member-rule-types'
import { agentCards, agentRules, enforcedRule, heldRule } from './agent-rules'
import { expect, type Member, test } from './fixtures'
import { join, signInAdmin } from './harness/setup'
import { assistantMemoryServer } from './pages/memory-settings'
import { RulesSettings } from './pages/rules-settings'

test.use({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark', serverOptions: assistantMemoryServer })

/** Saves a rule as the page's Add a rule does. */
async function typed(member: Member, words: string, over: Record<string, unknown> = {}): Promise<MemberRule> {
  const { rule } = await member.api.rpc<{ rule: MemberRule }>('assistant.memory.rules.add', { words, ...over })
  return rule
}

async function rulesOf(member: Member): Promise<MemberRule[]> {
  return (await member.api.rpc<{ rules: MemberRule[] }>('assistant.memory.rules.list', { view: 'all' })).rules
}

test('a rule said in the Assistant shows with its words, until date and Enforced (acceptance 2)', async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const said = enforcedRule()
  await agentRules(page, [said])
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  const row = rules.rule(said.words)
  await expect(rules.group('Enforced')).toContainText(said.words)
  await expect(row.getByText('Enforced', { exact: true })).toBeVisible()
  const last = new Date(Date.parse(said.until_at!) - 1).toISOString().slice(0, 10)
  await expect(row).toContainText(`until ${new Date(`${last}T12:00:00`).toLocaleDateString('en-GB', { day: 'numeric', month: 'short' })}`)
  await expect(row).toContainText('because we are mid-freeze')
  await expect(row).toContainText('Enforced as: Asks you before anything in shop that changes files under db/migrations/.')
  await expect(rules.toggle(said.words)).toHaveAttribute('aria-checked', 'true')
})

test('after its end the rule is listed as lapsed and Remove takes it off (acceptance 25)', async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const ending = await typed(member, 'ask me before launching on the payments service', { until: { at: new Date(Date.now() + 2_000).toISOString() } })
  await expect.poll(async () => (await rulesOf(member)).find((r) => r.id === ending.id)?.lapsed, { timeout: 15_000 }).toBe(true)
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  const row = rules.rule(ending.words)
  await expect(rules.group('Lapsed')).toContainText(ending.words)
  await expect(row.getByText(/^Ended /)).toBeVisible()
  await expect(row.getByText('Judged', { exact: true })).toHaveCount(0)
  await expect(row).toContainText('It no longer applies.')
  await expect(row.getByRole('button', { name: 'Keep…' })).toBeVisible()
  await row.getByRole('button', { name: 'Remove' }).click()
  await expect(row).toHaveCount(0)
  await expect(rules.group('Lapsed')).toHaveCount(0)
  expect((await rulesOf(member)).find((r) => r.id === ending.id)?.reviewed_at).toBeTruthy()
})

test("forgetting a rule's words from its History removes the rule and its words", async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const said = await typed(member, 'never close a session in shop without me')
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  await rules.rule(said.words).getByRole('button', { name: /^History/ }).click()
  await rules.detail.getByRole('button', { name: 'Forget the words…' }).click()
  const confirm = page.getByRole('alertdialog', { name: /^Forget rules\/.+\.md\?$/ })
  await expect(confirm).toContainText('This cannot be undone. Forgotten entries are gone for good.')
  await confirm.getByRole('button', { name: 'Forget for good' }).click()
  await expect(page.getByText(/^Forgot rules\/.+\.md\.$/)).toBeVisible()
  await expect(rules.rule(said.words)).toHaveCount(0)
  expect(JSON.stringify(await rulesOf(member))).not.toContain(said.words)
  const { entries } = await member.api.rpc<{ entries: unknown[] }>('assistant.memory.search', { query: 'close a session' })
  expect(entries).toEqual([])
})

test("an enforced rule's kept restriction is reviewed and lifted only after Lift", async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const sentence = 'Asks you before closing any session in shop.'
  const agent = await agentRules(page, [heldRule(sentence)])
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  const hold = rules.hold(sentence)
  await expect(hold).toBeVisible()
  await expect(hold.getByRole('button', { name: `Review restriction: ${sentence}` })).toBeVisible()
  await hold.getByRole('button', { name: `Lift restriction: ${sentence}` }).click()
  const confirm = page.getByRole('alertdialog', { name: 'Lift this restriction?' })
  await expect(confirm).toContainText('Your Assistant will no longer ask you before closing any session in shop because of it. Your other rules and the default still apply.')
  await confirm.getByRole('button', { name: 'Cancel' }).click()
  expect(agent.sent.some((s) => s.method === 'assistant.memory.rules.lift_hold')).toBe(false)
  await expect(hold).toBeVisible()

  await hold.getByRole('button', { name: /^Lift restriction/ }).click()
  await confirm.getByRole('button', { name: 'Lift', exact: true }).click()
  await expect.poll(() => agent.sent.filter((s) => s.method === 'assistant.memory.rules.lift_hold').map((s) => s.params)).toEqual([{ id: 'rul-agent-hold' }])
  await expect(hold).toHaveCount(0)
})

test('a rule typed on the page with the Assistant off is saved judged and listed', async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  await member.api.rpc('assistant.settings', { use_assistant: false })
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  await expect(page.getByText('The Assistant is off. Your rules are kept and wait. When you turn it on, it lists what resumes before anything passes.')).toBeVisible()
  await expect(rules.add.getByRole('button', { name: 'Ask for an enforced rule' })).toHaveCount(0)
  await rules.add.getByRole('textbox', { name: 'Add a rule' }).fill('ask me before touching the billing service')
  await rules.add.getByRole('button', { name: 'Add', exact: true }).click()
  const row = rules.rule('ask me before touching the billing service')
  await expect(rules.group('Judged')).toContainText('ask me before touching the billing service')
  await expect(row.getByText('Judged', { exact: true })).toBeVisible()
  await expect(row).toContainText('You wrote this on')
  const saved = (await rulesOf(member)).find((r) => r.words === 'ask me before touching the billing service')
  expect(saved).toMatchObject({ enforcement: 'judged', direction: 'narrow', source: 'settings', state: 'active' })
})

test("member-b's Rules page holds none of member-a's rules and a link to one reads as missing", async ({ page, browser, aether }) => {
  const memberA = await aether.member('member-a')
  const memberB = await aether.member('member-b')
  await signInAdmin(memberA, aether.server)
  await join(memberA, memberB, aether.server, 'member-b')
  const own = await typed(memberA, 'ask me before merging anything in shop')
  await page.goto(memberA.url)
  const rulesA = new RulesSettings(page)
  await rulesA.open()
  await expect(rulesA.rule(own.words)).toBeVisible()

  const contextB = await browser.newContext({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })
  const pageB = await contextB.newPage()
  const link = new URL(memberB.url)
  link.searchParams.set('page', 'settings')
  link.searchParams.set('id', 'rules')
  link.searchParams.set('entry', own.id)
  await pageB.goto(link.toString())
  await expect(pageB.getByText('That rule does not exist. It may have been forgotten.')).toBeVisible()
  await expect(pageB.getByText('No rules yet')).toBeVisible()
  await expect(pageB.getByText(own.words)).toHaveCount(0)
  await expect(memberB.api.rpc('assistant.memory.rules.read', { id: own.id })).rejects.toThrow(/not found/)
  await contextB.close()
})

test('keyboard alone switches a rule off, edits it and opens its history; the switch is named by its words', async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const said = await typed(member, 'ask me about database migrations first')
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  const toggle = rules.toggle(said.words)
  await toggle.focus()
  await page.keyboard.press('Space')
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await expect(toggle).toBeFocused()
  await expect.poll(async () => (await rulesOf(member)).find((r) => r.id === said.id)?.state).toBe('off')
  await page.keyboard.press('Space')
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await expect.poll(async () => (await rulesOf(member)).find((r) => r.id === said.id)?.state).toBe('active')

  const row = rules.rule(said.words)
  await page.keyboard.press('Tab')
  await expect(row.getByRole('button', { name: 'Edit' })).toBeFocused()
  await page.keyboard.press('Enter')
  const words = page.getByRole('textbox', { name: 'Rule words' })
  await words.press('End')
  await page.keyboard.type(' this week')
  await page.getByRole('button', { name: 'Save', exact: true }).focus()
  await page.keyboard.press('Enter')

  const edited = rules.rule(`${said.words} this week`)
  await expect(edited).toBeVisible()
  await edited.getByRole('button', { name: /^History/ }).focus()
  await page.keyboard.press('Enter')
  await expect(rules.detail).toBeVisible()
  await expect(rules.detail).toContainText(`${said.words} this week`)
  await expect(rules.detail).toContainText('Version 1')
  await page.keyboard.press('Escape')
  await expect(rules.detail).toBeHidden()
})

test("a rule's card is linked from its row and the line leaves once it is approved", async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const said = await typed(member, 'never close a session without me')
  const since = new Date(Date.now() - 80 * 60_000).toISOString()
  const card = { id: 'conf-rule', method: 'run.close', summary: 'Close session run-scripted', params: { run_id: 'run-scripted' }, created_at: since, expires_at: new Date(Date.now() + 600_000).toISOString(), asked_by: { rule_id: said.id } }
  const status = await agentCards(page, [card])
  await page.route('**/api/v1/assistant.confirm', (route) => {
    status.set([])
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
