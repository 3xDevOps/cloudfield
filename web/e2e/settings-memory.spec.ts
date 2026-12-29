// Settings → Memory against a real server with `assistant-memory` on: a
// member reads, edits, searches and forgets their own entries, and a second
// member's page never shows them. Data is made up.

import type { Locator, Page } from '@playwright/test'
import { type Cloudfield, expect, type Member, test } from './fixtures'
import { join, seedWorkspace } from './harness/setup'
import { assistantMemoryServer, MemorySettings } from './pages/memory-settings'

test.use({ colorScheme: 'dark', serverOptions: assistantMemoryServer })

type Entry = { id: string; path: string; version: number }

/** Writes an entry as the member's page does when it adds one. */
async function remember(member: Member, path: string, body: string): Promise<Entry> {
  const { entry } = await member.api.rpc<{ entry: Entry }>('assistant.memory.edit', { path, body, expected_version: 0 })
  return entry
}

async function memberA(cloudfield: Cloudfield): Promise<Member> {
  const a = await cloudfield.member('member-a')
  await seedWorkspace(a, cloudfield.server, await cloudfield.seedRepo('shop'))
  return a
}

/** Presses Tab until `target` has focus, as a keyboard user would. */
async function tabTo(page: Page, target: Locator, limit = 60): Promise<void> {
  for (let i = 0; i < limit; i++) {
    if (await target.evaluate((el) => el === document.activeElement)) return
    await page.keyboard.press('Tab')
  }
  await expect(target).toBeFocused()
}

const checklist = 'procedures/release-checklist.md'
const checklistBody = '## Release checklist for shop\n\n1. Cut the release branch after the nightly is green.\n2. Tag after two green runs.'

test('Forget removes the entry, its versions and its search hits', async ({ page, cloudfield }) => {
  const a = await memberA(cloudfield)
  const made = await remember(a, checklist, checklistBody)
  await a.api.rpc('assistant.memory.edit', { id: made.id, body: `${checklistBody}\n3. Write the release note.`, expected_version: made.version })
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))
  await page.setViewportSize({ width: 1440, height: 900 })

  const memory = await MemorySettings.open(page, a.url, checklist)
  await expect(memory.document.heading(checklist)).toBeVisible()
  await memory.actions.forget(checklist).click()
  const dialog = memory.forgetSheet.dialog(checklist)
  await expect(dialog).toContainText('This cannot be undone. Forgotten entries are gone for good.')
  await expect(dialog).toContainText('The entry and its 2 versions.')
  await memory.forgetSheet.forget(checklist)
  await expect(page.getByRole('status').filter({ hasText: `Forgot ${checklist}.` })).toBeAttached()
  await expect(memory.entry(checklist)).toHaveCount(0)

  await expect(a.api.rpc('assistant.memory.history', { id: made.id })).rejects.toThrow(/not found/)
  const { entries } = await a.api.rpc<{ entries: Entry[] }>('assistant.memory.search', { query: 'nightly' })
  expect(entries).toEqual([])
  await memory.search.find('nightly')
  await expect(memory.search.results.getByRole('status')).toHaveText('No matches for "nightly"')
  expect(errors).toEqual([])
})

test("member-b opening member-a's entry by path or by id sees the same notice as a missing entry", async ({ browser, cloudfield }) => {
  const a = await memberA(cloudfield)
  const b = await cloudfield.member('member-b')
  await join(a, b, cloudfield.server, 'member-b')
  const made = await remember(a, checklist, checklistBody)

  const page = await (await browser.newContext({ colorScheme: 'dark', viewport: { width: 1440, height: 900 } })).newPage()
  const notice = 'That entry does not exist. It may have been forgotten.'
  const notices = page.locator('[data-slot=page-body]').getByText(/does not exist|not found|forgotten/)
  for (const link of [checklist, made.id, 'procedures/no-such-entry.md']) {
    const memory = await MemorySettings.open(page, b.url, link)
    await expect(page.getByText(notice)).toBeVisible()
    await expect(notices).toHaveText([notice])
    await expect(memory.document.heading(checklist)).toHaveCount(0)
  }
  await expect(page.getByText('Release checklist for shop')).toHaveCount(0)
  await expect(b.api.rpc('assistant.memory.read', { id: made.id })).rejects.toThrow(/not found/)
  await expect(b.api.rpc('assistant.memory.history', { id: made.id })).rejects.toThrow(/not found/)
  await page.close()
})

test("member-b's folders, counts and search hold none of member-a's entries", async ({ browser, cloudfield }) => {
  const a = await memberA(cloudfield)
  const b = await cloudfield.member('member-b')
  await join(a, b, cloudfield.server, 'member-b')
  await remember(a, checklist, checklistBody)
  await remember(a, 'context/shop-stack.md', 'shop runs Go and React.')

  const page = await (await browser.newContext({ colorScheme: 'dark', viewport: { width: 1440, height: 900 } })).newPage()
  const memory = await MemorySettings.open(page, b.url)
  await expect(memory.folder('Procedures')).toHaveAccessibleName(/^Procedures, 0 entries/)
  await expect(memory.folder('Context')).toHaveAccessibleName(/^Context, 0 entries/)
  await expect(memory.entry(checklist)).toHaveCount(0)
  await memory.search.find('shop')
  await expect(memory.search.results.getByRole('status')).toHaveText('No matches for "shop"')

  const { folders } = await b.api.rpc<{ folders: { active: number }[] }>('assistant.memory.list', {})
  expect(folders.every((f) => f.active === 0)).toBe(true)
  const { entries } = await b.api.rpc<{ entries: unknown[] }>('assistant.memory.search', { query: 'shop' })
  expect(entries).toEqual([])
  await page.close()
})

// The entry is written through the page's assistant.memory.edit; a stated
// preference from a conversation with a running Assistant is the Assistant
// suites' part.
test('an entry written in Settings shows its date and source, and an edit on the page makes version 2', async ({ page, cloudfield }) => {
  const a = await memberA(cloudfield)
  const made = await remember(a, 'context/output-format.md', 'Prefer table output.')
  await page.setViewportSize({ width: 1440, height: 900 })

  const memory = await MemorySettings.open(page, a.url, made.path)
  await expect(memory.document.heading(made.path)).toBeVisible()
  await expect(memory.document.article).toContainText(/You wrote this on (today \d\d:\d\d|\d{1,2} \w{3}( \d{4})?) in Settings/)
  await memory.document.edit('Prefer JSON output.')
  await expect(memory.document.article).toContainText('Prefer JSON output.')
  await expect(memory.actions.history(2)).toBeVisible()

  const { versions } = await a.api.rpc<{ versions: { version: number; body: string }[] }>('assistant.memory.history', { id: made.id })
  expect(versions.map((v) => [v.version, v.body])).toEqual([[2, 'Prefer JSON output.'], [1, 'Prefer table output.']])
})

test('keyboard alone opens, edits, shows history and forgets an entry', async ({ page, cloudfield }) => {
  const a = await memberA(cloudfield)
  await remember(a, checklist, checklistBody)
  await remember(a, 'procedures/preview-deploys.md', 'Every pull request in shop gets a preview deploy.')
  await page.setViewportSize({ width: 1440, height: 900 })

  const memory = await MemorySettings.open(page, a.url, 'procedures/')
  await tabTo(page, memory.entry(checklist))
  await page.keyboard.press('Enter')
  await expect(memory.document.heading(checklist)).toBeFocused()

  await tabTo(page, memory.actions.edit)
  await page.keyboard.press('Enter')
  await tabTo(page, memory.document.editor)
  await page.keyboard.press('ControlOrMeta+End')
  await page.keyboard.type('\n3. Write the release note.')
  await tabTo(page, page.getByRole('button', { name: 'Save', exact: true }))
  await page.keyboard.press('Enter')
  await expect(memory.document.editor).toBeHidden()

  await tabTo(page, memory.actions.history(2))
  await page.keyboard.press('Enter')
  await expect(memory.history.title()).toHaveText('Version 1 → 2')
  await tabTo(page, page.getByRole('button', { name: 'Back to the entry', exact: true }))
  await page.keyboard.press('Enter')

  await tabTo(page, memory.actions.forget(checklist))
  await page.keyboard.press('Enter')
  await expect(memory.forgetSheet.cancel(checklist)).toBeFocused()
  await tabTo(page, memory.forgetSheet.confirm(checklist))
  await page.keyboard.press('Enter')
  await expect(memory.forgetSheet.dialog(checklist)).toBeHidden()
  await expect(memory.entry('procedures/preview-deploys.md')).toBeFocused()
})
