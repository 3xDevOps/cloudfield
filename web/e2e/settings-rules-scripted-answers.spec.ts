// Settings → Rules checked against scripted server answers. Each spec
// replaces the server's answer to a method with a fixture (agent-rules.ts)
// and checks only what the page does with it: these specs do not exercise
// the server. The server test named in each spec holds the server half.

import type { MemberRule } from '../src/lib/member-rule-types'
import { agentCards, agentRules, enforcedRule, heldRule } from './agent-rules'
import { expect, test } from './fixtures'
import { signInAdmin } from './harness/setup'
import { assistantMemoryServer } from './pages/memory-settings'
import { RulesSettings } from './pages/rules-settings'

test.use({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark', serverOptions: assistantMemoryServer })

test('the page shows a scripted enforced rule with its words, until date and Enforced (acceptance 2)', {
  annotation: { type: 'server half', description: 'TestPresentRuleParkedRequestSavedByAdd (internal/sshd) saves a rule said in the Assistant as an enforced rule' },
}, async ({ page, cloudfield }) => {
  const member = await cloudfield.member('member-a')
  await signInAdmin(member, cloudfield.server)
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
  await expect(row).toContainText(`Enforced as: ${said.sentence!.replaceAll('`', '')}`)
  await expect(rules.toggle(said.words)).toHaveAttribute('aria-checked', 'true')
})

test("the page sends lift_hold for a scripted kept restriction only after Lift", {
  annotation: { type: 'server half', description: "TestRulesMethodsWorkWithAssistantOff (internal/sshd) keeps an enforced rule's restriction after its words are forgotten, and lift_hold retires it" },
}, async ({ page, cloudfield }) => {
  const member = await cloudfield.member('member-a')
  await signInAdmin(member, cloudfield.server)
  const sentence = 'I ask you first before I stop, close or archive sessions in shop.'
  const agent = await agentRules(page, [heldRule(sentence)])
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  const hold = rules.hold(sentence)
  await expect(hold).toBeVisible()
  await expect(hold.getByRole('button', { name: `Review restriction: ${sentence}` })).toBeVisible()
  await hold.getByRole('button', { name: `Lift restriction: ${sentence}` }).click()
  const confirm = page.getByRole('alertdialog', { name: 'Lift this restriction?' })
  await expect(confirm).toContainText('Your Assistant will no longer “I ask you first before I stop, close or archive sessions in shop.” because of it. Your other rules and the default still apply.')
  await confirm.getByRole('button', { name: 'Cancel' }).click()
  expect(agent.sent.some((s) => s.method === 'assistant.memory.rules.lift_hold')).toBe(false)
  await expect(hold).toBeVisible()

  await hold.getByRole('button', { name: /^Lift restriction/ }).click()
  await confirm.getByRole('button', { name: 'Lift restriction', exact: true }).click()
  await expect.poll(() => agent.sent.filter((s) => s.method === 'assistant.memory.rules.lift_hold').map((s) => s.params)).toEqual([{ id: 'rul-agent-hold' }])
  await expect(hold).toHaveCount(0)
})

test("the page links a scripted card from its rule's row and drops the line once the card leaves", {
  annotation: { type: 'server half', description: "TestNarrowingBeatsApprovalRuleAndAutoApproval (internal/assistant) raises the card asked_by the rule; TestRulesListOverrides (internal/sshd) lists it under the rule's waiting" },
}, async ({ page, cloudfield }) => {
  const member = await cloudfield.member('member-a')
  await signInAdmin(member, cloudfield.server)
  const { rule: said } = await member.api.rpc<{ rule: MemberRule }>('assistant.memory.rules.add', { words: 'never close a session without me' })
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
  await expect(row).toContainText('Waiting on you: 1 / oldest 1 h 20 min')
  await row.getByRole('button', { name: 'Card on run-scripted' }).click()
  const assistant = page.getByRole('complementary', { name: 'Assistant' })
  const pending = assistant.getByRole('group', { name: /^Approve this action\?/ })
  await pending.getByRole('button', { name: 'Approve', exact: true }).click()
  await expect(row).not.toContainText('Waiting on you')
})
