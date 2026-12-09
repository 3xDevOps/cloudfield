import { expect, test } from './fixtures'
import { keepSavedState, memberID, seedWorkspace } from './harness/setup'

test('outside clicks discard blank drafts and preserve drafts with tasks', async ({ page, aether }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.emulateMedia({ colorScheme: 'dark' })
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  aether.installClaudeACPMock(await memberID(alice))
  await keepSavedState(page)

  await page.goto(alice.url)
  const nav = page.getByRole('navigation', { name: 'Cloudfield' })
  const open = nav.getByRole('button', { name: 'New session' })
  const search = nav.getByRole('button', { name: 'Search' })
  const dialog = page.getByRole('dialog', { name: 'New session' })
  const palette = page.getByRole('dialog', { name: 'Command Palette' })
  const resume = page.getByRole('button', { name: 'Resume new session draft' })
  const modes = dialog.getByRole('radiogroup', { name: 'Mode' })
  const standard = modes.getByRole('radio', { name: 'Standard' })
  await open.click()
  await expect(modes.getByRole('radio', { name: 'Enhanced' })).toBeChecked()
  await standard.click()
  await dialog.getByLabel('Task').fill('   ')
  await search.click()
  await expect(dialog).toBeHidden()
  await expect(palette).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(resume).toHaveCount(0)
  await page.screenshot({ path: testInfo.outputPath('closed-blank-new-session.png'), fullPage: true })

  await expect.poll(() => alice.api.rpc('launch.defaults.get')).toMatchObject({
    defaults: { agent: 'claude', agents: { claude: { mode: 'tui' } } },
  })
  await page.reload()
  await open.click()
  await expect(standard).toBeChecked()
  await expect(dialog.getByLabel('Task')).toHaveValue('')
  await dialog.getByLabel('Task').fill('keep this draft')
  await search.click()
  await expect(dialog).toBeHidden()
  await expect(palette).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(resume).toBeVisible()
  await page.screenshot({ path: testInfo.outputPath('collapsed-new-session.png'), fullPage: true })

  await resume.click()
  await expect(dialog.getByLabel('Task')).toHaveValue('keep this draft')
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(resume).toBeVisible()

  await page.reload()
  await expect(page.getByRole('button', { name: 'Resume new session draft' })).toBeVisible()
  await page.getByRole('button', { name: 'Resume new session draft' }).click()
  const restored = page.getByRole('dialog', { name: 'New session' })
  await expect(restored.getByLabel('Task')).toHaveValue('keep this draft')

  await restored.getByRole('button', { name: 'Close' }).click()
  await expect(page.getByRole('button', { name: 'Resume new session draft' })).toHaveCount(0)
  await nav.getByRole('button', { name: 'New session' }).click()
  await expect(page.getByRole('dialog', { name: 'New session' }).getByLabel('Task')).toHaveValue('')
})

test('X keeps the form as a closed draft that New session offers to restore', async ({ page, aether }, testInfo) => {
  const launch = page.getByRole('dialog', { name: 'New session' }).getByRole('button', { name: 'Launch' })
  // The form slides in and its agents load; a picture waits for both.
  const shot = async (name: string) => {
    await expect(launch).toBeEnabled()
    await expect(launch).toBeInViewport({ ratio: 1 })
    await page.getByRole('dialog', { name: 'New session' }).evaluate((el) => Promise.all(el.getAnimations({ subtree: true }).map((a) => a.finished)))
    await page.screenshot({ path: testInfo.outputPath(`${name}.png`) })
  }
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.emulateMedia({ colorScheme: 'dark' })
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  aether.installClaudeACPMock(await memberID(alice))
  const task = 'Add retry with backoff to the webhook sender and cover the timeout path with a test'

  await keepSavedState(page)
  await page.goto(alice.url)
  const open = page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' })
  const dialog = page.getByRole('dialog', { name: 'New session' })
  await open.click()
  await dialog.getByLabel('Task').fill(task)
  await expect(dialog.getByRole('button', { name: 'Cancel', exact: true })).toBeVisible()
  await shot('fresh-desktop')

  await dialog.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(dialog).toBeHidden()
  const linkChecked = page.waitForResponse((response) => response.url().includes('link.status'))
  await page.reload()
  await linkChecked
  await open.click()
  await expect(dialog.getByLabel('Task')).toHaveValue('')
  await expect(dialog.getByText(task)).toBeVisible()
  await shot('offer-desktop')

  await page.setViewportSize({ width: 390, height: 844 })
  await expect(dialog.getByRole('button', { name: 'Restore' })).toBeVisible()
  await shot('offer-phone')
  await page.setViewportSize({ width: 1440, height: 900 })

  await dialog.getByRole('button', { name: 'Restore' }).click()
  await expect(dialog.getByLabel('Task')).toHaveValue(task)
  await expect(dialog.getByRole('button', { name: 'Restore' })).toHaveCount(0)
  await expect(dialog.getByRole('button', { name: 'Delete draft' })).toBeVisible()
  await shot('restored-desktop')

  await page.setViewportSize({ width: 390, height: 844 })
  await expect(dialog.getByRole('button', { name: 'Delete draft' })).toBeVisible()
  await shot('restored-phone')
  await dialog.getByRole('button', { name: 'Delete draft' }).click()
  await expect(dialog).toBeHidden()
  await page.setViewportSize({ width: 1440, height: 900 })
  await open.click()
  await expect(dialog.getByLabel('Task')).toHaveValue('')
  await expect(dialog.getByRole('button', { name: 'Restore' })).toHaveCount(0)

  for (const closed of ['Draft the release notes for 2.4 from the merged pull requests', task]) {
    await dialog.getByLabel('Task').fill(closed)
    await dialog.getByRole('button', { name: 'Close', exact: true }).click()
    await expect(dialog).toBeHidden()
    await open.click()
  }
  await expect(dialog.getByRole('button', { name: 'Restore' })).toHaveCount(1)
  await shot('two-offers-desktop')
  await dialog.getByRole('button', { name: '1 more closed draft' }).click()
  await expect(dialog.getByRole('button', { name: 'Restore' })).toHaveCount(2)
  await shot('two-offers-open-desktop')
})
