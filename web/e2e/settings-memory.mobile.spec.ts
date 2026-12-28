// Settings → Memory on a phone, against a real server with
// `assistant-memory` on: one level at a time, Back where it was, the
// entry's actions in a bottom bar and Forget as a bottom sheet. Data is
// made up.

import type { Page } from '@playwright/test'
import type { Cloudfield, Member } from './fixtures'
import { seedWorkspace } from './harness/setup'
import { expect, test } from './mobile'
import { assistantMemoryServer, MemorySettings } from './pages/memory-settings'

test.use({ colorScheme: 'dark', serverOptions: assistantMemoryServer })

const checklist = 'procedures/release-checklist.md'

async function memberA(cloudfield: Cloudfield): Promise<Member> {
  const a = await cloudfield.member('member-a')
  await seedWorkspace(a, cloudfield.server, await cloudfield.seedRepo('shop'))
  await a.api.rpc('assistant.memory.edit', {
    path: checklist,
    body: '## Release checklist for shop\n\n1. Cut the release branch after the nightly is green.\n2. Tag after two green runs.',
    expected_version: 0,
  })
  return a
}

async function horizontalOverflow(page: Page): Promise<boolean> {
  return page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)
}

test('a phone goes Memory, folder, entry and back with focus on the row it left', async ({ page, cloudfield }) => {
  const a = await memberA(cloudfield)
  const memory = await MemorySettings.open(page, a.url)
  await memory.folder('Procedures').tap()
  await expect(page.getByRole('heading', { name: 'Procedures', level: 2 })).toBeVisible()
  await memory.entry(checklist).tap()
  await expect(memory.document.heading(checklist)).toBeVisible()
  expect(new URL(page.url()).searchParams.get('entry')).toBe(checklist)

  await memory.back('Procedures').tap()
  await expect(memory.entry(checklist)).toBeFocused()
  await memory.back('Memory').tap()
  await expect(memory.folder('Procedures')).toBeVisible()
})

test('Back from a document returns to the list where it was', async ({ page, cloudfield }) => {
  const a = await memberA(cloudfield)
  for (let i = 1; i <= 14; i++) {
    await a.api.rpc('assistant.memory.edit', { path: `procedures/step-${String(i).padStart(2, '0')}.md`, body: `Step ${i} of the shop release.`, expected_version: 0 })
  }
  const memory = await MemorySettings.open(page, a.url, 'procedures/')
  const row = memory.entry('procedures/step-01.md')
  await row.scrollIntoViewIfNeeded()
  await expect(row).toBeInViewport()

  await row.tap()
  await expect(memory.document.heading('procedures/step-01.md')).toBeVisible()
  await memory.back('Procedures').tap()
  await expect(row).toBeFocused()
  await expect(row).toBeInViewport()
})

test("the document's actions sit in a bar above the tab bar without horizontal overflow at 360, 390 and 430", async ({ page, cloudfield }) => {
  const a = await memberA(cloudfield)
  for (const width of [360, 390, 430]) {
    await page.setViewportSize({ width, height: 844 })
    const memory = await MemorySettings.open(page, a.url, checklist)
    await expect(memory.document.heading(checklist)).toBeVisible()
    const bar = memory.actions.bar
    await expect(bar).toBeVisible()
    const box = await bar.boundingBox()
    if (!box) throw new Error('the action bar did not render')
    const tabs = page.getByRole('navigation', { name: 'Main navigation' })
    await expect(tabs).toBeVisible()
    const tabBar = await tabs.boundingBox()
    if (!tabBar) throw new Error('the tab bar did not render')
    expect(Math.round(box.y + box.height)).toBe(Math.round(tabBar.y))
    expect(Math.round(box.width)).toBe(width)
    for (const button of [memory.actions.edit, memory.actions.forget(checklist)]) {
      const target = await button.boundingBox()
      expect(target?.height ?? 0).toBeGreaterThanOrEqual(44)
    }
    expect(await horizontalOverflow(page)).toBe(false)
  }
})

test('Forget confirms in a bottom sheet with Cancel at the footer inset and returns focus', async ({ page, cloudfield }) => {
  const a = await memberA(cloudfield)
  const memory = await MemorySettings.open(page, a.url, checklist)
  const forget = memory.actions.forget(checklist)
  await forget.tap()

  const sheet = memory.forgetSheet.dialog(checklist)
  await expect(sheet).toContainText('This cannot be undone. Forgotten entries are gone for good.')
  const viewport = await page.evaluate(() => ({ width: window.innerWidth, height: window.innerHeight }))
  await expect.poll(async () => {
    const box = await sheet.boundingBox()
    return box ? Math.round(box.y + box.height) : -1
  }).toBe(viewport.height)

  const cancel = memory.forgetSheet.cancel(checklist)
  await expect(cancel).toBeFocused()
  await expect(sheet.locator('[data-slot=alert-dialog-footer]').getByRole('button', { name: 'Cancel', exact: true })).toBeVisible()
  const footer = await sheet.locator('[data-slot=alert-dialog-footer]').boundingBox()
  const cancelBox = await cancel.boundingBox()
  if (!footer || !cancelBox) throw new Error('the sheet footer did not render')
  expect(cancelBox.y + cancelBox.height).toBeLessThanOrEqual(footer.y + footer.height)
  expect(cancelBox.height).toBeGreaterThanOrEqual(44)

  await cancel.tap()
  await expect(sheet).toBeHidden()
  await expect(forget).toBeFocused()
  expect(await horizontalOverflow(page)).toBe(false)
})
