// Scratch proof pictures for #2810 at 390 wide. Not committed to the PR.
import { dailyOptions } from './daily-cards'
import { test } from './mobile'
import { answerFlow, notesFlow, offFlow, wideFlow } from './zz-proof-2810-helper'

test.setTimeout(5 * 60 * 1000)
test.describe('on', () => {
  test.use({ serverOptions: dailyOptions, colorScheme: 'dark', viewport: { width: 390, height: 844 } })
  test('notes', async ({ page, aether }) => notesFlow(page, await aether.member('alice'), aether, '390', true))
  test('wide and killed', async ({ page, aether }) => wideFlow(page, await aether.member('alice'), aether, '390', true))
  test('answer card', async ({ page, aether }) => answerFlow(page, aether, '390', true))
})
test.describe('off', () => {
  test.use({ colorScheme: 'dark', viewport: { width: 390, height: 844 } })
  test('no annotate', async ({ page, aether }) => offFlow(page, await aether.member('alice'), aether, '390', true))
})
