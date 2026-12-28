// Settings → Rules against a real gateway and a server with
// `--assistant-memory`: rules a person types are saved, edited, switched,
// lapse, are removed and forgotten by the server's own
// assistant.memory.rules.* and assistant.memory.forget. What only a live
// Assistant makes is checked in settings-rules-scripted-answers.spec.ts.

import type { MemberRule } from '../src/lib/member-rule-types'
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

test('after its end the rule is listed as lapsed and Remove takes it off (acceptance 25)', async ({ page, cloudfield }) => {
  const member = await cloudfield.member('member-a')
  await signInAdmin(member, cloudfield.server)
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

test("forgetting a rule's words from its History removes the rule and its words", async ({ page, cloudfield }) => {
  const member = await cloudfield.member('member-a')
  await signInAdmin(member, cloudfield.server)
  const said = await typed(member, 'never close a session in shop without me')
  await page.goto(member.url)
  const rules = new RulesSettings(page)
  await rules.open()

  await rules.rule(said.words).getByRole('button', { name: /^History/ }).click()
  await rules.detail.getByRole('button', { name: 'Forget the words…' }).click()
  const confirm = page.getByRole('alertdialog', { name: `Forget ${said.entry_path}?` })
  await expect(confirm).toContainText('This cannot be undone. Forgotten entries are gone for good.')
  await confirm.getByRole('button', { name: 'Forget for good' }).click()
  await expect(page.getByText(`Forgot ${said.entry_path}.`)).toBeVisible()
  await expect(rules.rule(said.words)).toHaveCount(0)
  expect(JSON.stringify(await rulesOf(member))).not.toContain(said.words)
  const { entries } = await member.api.rpc<{ entries: unknown[] }>('assistant.memory.search', { query: 'close a session' })
  expect(entries).toEqual([])
})

test('a rule typed on the page with the Assistant off is saved judged and listed', async ({ page, cloudfield }) => {
  const member = await cloudfield.member('member-a')
  await signInAdmin(member, cloudfield.server)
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

test("member-b's Rules page holds none of member-a's rules and a link to one reads as missing", async ({ page, browser, cloudfield }) => {
  const memberA = await cloudfield.member('member-a')
  const memberB = await cloudfield.member('member-b')
  await signInAdmin(memberA, cloudfield.server)
  await join(memberA, memberB, cloudfield.server, 'member-b')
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

test('keyboard alone switches a rule off, edits it and opens its history; the switch is named by its words', async ({ page, cloudfield }) => {
  const member = await cloudfield.member('member-a')
  await signInAdmin(member, cloudfield.server)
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
