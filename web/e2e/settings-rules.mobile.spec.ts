// Settings → Rules on a phone, against a real gateway and a server with
// `--assistant-memory`: every row keeps Edit and History as visible buttons
// inside the screen, the switch and its On text are one 44 px target, and
// Add a rule stays docked while the list scrolls. The enforced rows and the
// kept restriction are what only a live Assistant makes (agent-rules.ts).

import type { Page } from '@playwright/test'
import type { MemberRule } from '../src/lib/member-rule-types'
import { agentRules, enforcedRule, heldRule } from './agent-rules'
import { expect, type Member, test } from './fixtures'
import { signInAdmin } from './harness/setup'
import { assistantMemoryServer } from './pages/memory-settings'
import { RulesSettings } from './pages/rules-settings'

test.use({ colorScheme: 'dark', serverOptions: assistantMemoryServer })

const lapsedWords = "don't launch new sessions on the payments service until the PCI review is done"

async function typed(member: Member, words: string, over: Record<string, unknown> = {}): Promise<MemberRule> {
  const { rule } = await member.api.rpc<{ rule: MemberRule }>('assistant.memory.rules.add', { words, ...over })
  return rule
}

/** Two typed rules and a lapsed one on the server, two enforced rules and a kept restriction from the Assistant. */
async function many(page: Page, member: Member) {
  const ending = await typed(member, lapsedWords, { until: { at: new Date(Date.now() + 2_000).toISOString() } })
  await typed(member, 'write commit messages in the imperative, under 72 characters')
  await typed(member, 'ask me about anything touching billing logic')
  await expect
    .poll(async () => (await member.api.rpc<{ rules: MemberRule[] }>('assistant.memory.rules.list', { view: 'all' })).rules.find((r) => r.id === ending.id)?.lapsed, { timeout: 15_000 })
    .toBe(true)
  await agentRules(page, [
    enforcedRule(),
    enforcedRule({ id: 'rul-agent-rel', words: 'Never merge into the release branch without me.', sentence: "I ask you first before I merge pull requests in shop on branch release/* (the session's branch or the one it merges into).", until_at: undefined, versions: 2, applied_count: 12 }),
    heldRule('I ask you first before I stop, close or archive sessions in shop.'),
  ])
}

async function openRules(page: Page, url: string) {
  const link = new URL(url)
  link.searchParams.set('page', 'settings')
  link.searchParams.set('id', 'rules')
  await page.goto(link.toString())
  return new RulesSettings(page)
}

for (const width of [360, 390, 430]) {
  test(`rule actions are visible buttons without horizontal overflow at 360, 390 and 430 (${width})`, async ({ page, cloudfield }) => {
    await page.setViewportSize({ width, height: 844 })
    const member = await cloudfield.member('member-a')
    await signInAdmin(member, cloudfield.server)
    await many(page, member)
    const rules = await openRules(page, member.url)

    for (const words of ['ask me about database migrations first', 'Never merge into the release branch without me.', 'ask me about anything touching billing logic']) {
      const row = rules.rule(words)
      for (const name of ['Edit', /^History/]) {
        const button = row.getByRole('button', { name })
        await button.scrollIntoViewIfNeeded()
        await expect(button).toBeVisible()
        expect((await button.boundingBox())!.height).toBeGreaterThanOrEqual(44)
      }
      await expect(row.getByRole('button', { name: 'Actions' })).toHaveCount(0)
    }
    const hold = rules.hold('I ask you first before I stop, close or archive sessions in shop.')
    await expect(hold.getByRole('button', { name: /^Review restriction/ })).toBeVisible()
    await expect(hold.getByRole('button', { name: /^Lift restriction/ })).toBeVisible()
    const lapsed = rules.rule(lapsedWords)
    await expect(lapsed.getByRole('button', { name: 'Keep…' })).toBeVisible()
    await expect(lapsed.getByRole('button', { name: 'Remove' })).toBeVisible()
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
  })
}

test('tapping the On label switches the rule and the target is at least 44 px', async ({ page, cloudfield }) => {
  const member = await cloudfield.member('member-a')
  await signInAdmin(member, cloudfield.server)
  const said = await typed(member, 'ask me about anything touching billing logic')
  const rules = await openRules(page, member.url)

  const row = rules.rule(said.words)
  const label = row.locator('label').filter({ hasText: 'On' })
  const box = (await label.boundingBox())!
  expect(box.width).toBeGreaterThanOrEqual(44)
  expect(box.height).toBeGreaterThanOrEqual(44)
  await row.getByText('On', { exact: true }).tap()
  await expect(rules.toggle(said.words)).toHaveAttribute('aria-checked', 'false')
  await expect
    .poll(async () => (await member.api.rpc<{ rules: MemberRule[] }>('assistant.memory.rules.list', { view: 'all' })).rules.find((r) => r.id === said.id)?.state)
    .toBe('off')
})

test('Add a rule stays docked while scrolling and no Now bar shows', async ({ page, cloudfield }) => {
  const member = await cloudfield.member('member-a')
  await signInAdmin(member, cloudfield.server)
  await many(page, member)
  const rules = await openRules(page, member.url)

  const dock = rules.add.getByRole('button', { name: 'Add a rule…' })
  await expect(rules.rule(lapsedWords)).toHaveCount(1)
  await expect(dock).toBeInViewport()
  const before = (await dock.boundingBox())!.y
  await rules.rule(lapsedWords).scrollIntoViewIfNeeded()
  await expect(dock).toBeInViewport()
  expect((await dock.boundingBox())!.y).toBe(before)
  await expect(page.getByRole('region', { name: 'Now' })).toHaveCount(0)

  await dock.tap()
  await expect(rules.addSheet).toBeVisible()
  await expect(rules.addSheet).toContainText('Enforced: the server checks it every time.')
  await expect(rules.addSheet).toContainText('Judged: your Assistant applies it and can miss one. Typed here, it is judged.')
})
