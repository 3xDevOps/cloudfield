// Settings → Rules on a phone, against a real gateway and server with the
// member's rules answered by rules-script.ts: every row keeps Edit and
// History as visible buttons inside the screen, the switch and its On text
// are one 44 px target, and Add a rule stays docked while the list scrolls.

import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { signInAdmin } from './harness/setup'
import { RulesSettings } from './pages/rules-settings'
import { lapsedRule, rule, scriptRules } from './rules-script'

test.use({ colorScheme: 'dark' })

const many = () => [
  rule(),
  rule({ id: 'rul-rel', words: 'Never merge into the release branch without me.', sentence: 'Asks you before any merge into release/* in shop.', versions: 2, applied_count: 12 }),
  rule({ id: 'rul-hold', words: '', held: true, sentence: 'Asks you before closing any session in shop.', held_at: new Date().toISOString(), reason: '' }),
  rule({ id: 'rul-bill', words: 'ask me about anything touching billing logic', enforcement: 'judged', sentence: undefined, used_count: 2 }),
  rule({ id: 'rul-commit', words: 'write commit messages in the imperative, under 72 characters', enforcement: 'judged', sentence: undefined, workspace_id: undefined, workspace_name: undefined, source: 'settings' }),
  lapsedRule(),
]

async function openRules(page: Page, url: string) {
  const link = new URL(url)
  link.searchParams.set('page', 'settings')
  link.searchParams.set('id', 'rules')
  await page.goto(link.toString())
  return new RulesSettings(page)
}

for (const width of [360, 390, 430]) {
  test(`rule actions are visible buttons without horizontal overflow at 360, 390 and 430 (${width})`, async ({ page, aether }) => {
    await page.setViewportSize({ width, height: 844 })
    const member = await aether.member('member-a')
    await signInAdmin(member, aether.server)
    await scriptRules(page, many())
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
    const hold = rules.hold('Asks you before closing any session in shop.')
    await expect(hold.getByRole('button', { name: /^Review restriction/ })).toBeVisible()
    await expect(hold.getByRole('button', { name: /^Lift restriction/ })).toBeVisible()
    const lapsed = rules.rule(lapsedRule().words)
    await expect(lapsed.getByRole('button', { name: 'Keep…' })).toBeVisible()
    await expect(lapsed.getByRole('button', { name: 'Remove' })).toBeVisible()
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
  })
}

test('tapping the On label switches the rule and the target is at least 44 px', async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  const said = rule()
  const server = await scriptRules(page, [said])
  const rules = await openRules(page, member.url)

  const row = rules.rule(said.words)
  const label = row.locator('label').filter({ hasText: 'On' })
  const box = (await label.boundingBox())!
  expect(box.width).toBeGreaterThanOrEqual(44)
  expect(box.height).toBeGreaterThanOrEqual(44)
  await row.getByText('On', { exact: true }).tap()
  await expect.poll(() => server.sent.find((s) => s.method === 'assistant.memory.rules.set_state')?.params).toMatchObject({ id: said.id, state: 'off' })
  await expect(rules.toggle(said.words)).toHaveAttribute('aria-checked', 'false')
})

test('Add a rule stays docked while scrolling and no Now bar shows', async ({ page, aether }) => {
  const member = await aether.member('member-a')
  await signInAdmin(member, aether.server)
  await scriptRules(page, many())
  const rules = await openRules(page, member.url)

  const dock = rules.add.getByRole('button', { name: 'Add a rule…' })
  await expect(dock).toBeInViewport()
  const before = (await dock.boundingBox())!.y
  await rules.rule(lapsedRule().words).scrollIntoViewIfNeeded()
  await expect(dock).toBeInViewport()
  expect((await dock.boundingBox())!.y).toBe(before)
  await expect(page.getByRole('region', { name: 'Now' })).toHaveCount(0)

  await dock.tap()
  await expect(rules.addSheet).toBeVisible()
  await expect(rules.addSheet).toContainText('Enforced: the server checks it every time.')
  await expect(rules.addSheet).toContainText('Judged: your Assistant applies it and can miss one. Typed here, it is judged.')
})
