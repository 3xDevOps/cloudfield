import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

test('leaving New session discards a blank form and keeps one with a task', async ({ page, cloudfield }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.emulateMedia({ colorScheme: 'dark' })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  cloudfield.installClaudeACPMock(await memberID(alice))

  await page.goto(alice.url)
  const nav = page.getByRole('navigation', { name: 'Cloudfield' })
  const open = nav.getByRole('button', { name: 'New session', exact: true })
  const search = nav.getByRole('button', { name: 'Search' })
  const dialog = page.getByRole('region', { name: 'New session' })
  const palette = page.getByRole('dialog', { name: 'Command Palette' })
  const resume = page.getByRole('button', { name: 'Resume new session draft' })
  const mode = (name: string) => dialog.getByRole('radiogroup', { name: 'Mode', exact: true }).getByRole('radio', { name, exact: true })
  // Another page, from the top tabs.
  const outside = () => page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Home', exact: true }).click()
  await open.click()
  await expect(mode('Enhanced')).toBeChecked()
  await mode('Standard').click()
  await dialog.getByLabel('Task').fill('   ')
  await outside()
  await expect(dialog).toBeHidden()
  await expect(resume).toHaveCount(0)
  await search.click()
  await expect(palette).toBeVisible()
  await page.keyboard.press('Escape')
  await page.screenshot({ path: testInfo.outputPath('closed-blank-new-session.png'), fullPage: true })

  await expect.poll(() => alice.api.rpc('launch.defaults.get')).toMatchObject({
    defaults: { agent: 'claude', agents: { claude: { mode: 'tui' } } },
  })
  await page.reload()
  await open.click()
  await expect(mode('Standard')).toBeChecked()
  await expect(dialog.getByLabel('Task')).toHaveValue('')
  await dialog.getByLabel('Task').fill('keep this draft')
  await outside()
  await expect(dialog).toBeHidden()
  await expect(resume).toBeVisible()
  await page.screenshot({ path: testInfo.outputPath('collapsed-new-session.png'), fullPage: true })

  await resume.click()
  await expect(dialog.getByLabel('Task')).toHaveValue('keep this draft')
  await expect(open).toHaveAttribute('aria-current', 'page')
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(resume).toBeVisible()

  await page.reload()
  await expect(page.getByRole('button', { name: 'Resume new session draft' })).toBeVisible()
  await page.getByRole('button', { name: 'Resume new session draft' }).click()
  const restored = page.getByRole('region', { name: 'New session' })
  await expect(restored.getByLabel('Task')).toHaveValue('keep this draft')

  await restored.getByRole('button', { name: 'Close' }).click()
  await expect(page.getByRole('button', { name: 'Resume new session draft' })).toHaveCount(0)
  await nav.getByRole('button', { name: 'New session' }).click()
  await expect(page.getByRole('region', { name: 'New session' }).getByLabel('Task')).toHaveValue('')

  // Esc goes back to the page New session was opened from, with focus on what opened it.
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(open).toBeFocused()
  await expect(open).not.toHaveAttribute('aria-current')
})

test('X keeps the form as a closed draft that New session offers to restore', async ({ page, cloudfield }, testInfo) => {
  const launch = page.getByRole('region', { name: 'New session' }).getByRole('button', { name: 'Launch' })
  // The page's agents load; a picture waits for them.
  const shot = async (name: string) => {
    await expect(launch).toBeEnabled()
    await expect(launch).toBeInViewport({ ratio: 1 })
    // The page's field cancels its enter's fades once its rest takes over, which settles them too.
    await page.getByRole('region', { name: 'New session' }).evaluate((el) => Promise.all(el.getAnimations({ subtree: true }).map((a) => a.finished.catch(() => {}))))
    await page.screenshot({ path: testInfo.outputPath(`${name}.png`) })
  }
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.emulateMedia({ colorScheme: 'dark' })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  cloudfield.installClaudeACPMock(await memberID(alice))
  const task = 'Add retry with backoff to the webhook sender and cover the timeout path with a test'

  await page.goto(alice.url)
  const open = page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' })
  const dialog = page.getByRole('region', { name: 'New session' })
  await open.click()
  await dialog.getByLabel('Task').fill(task)
  await expect(dialog.getByRole('button', { name: 'Cancel', exact: true })).toBeVisible()
  await shot('fresh-desktop')

  await dialog.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(dialog).toBeHidden()
  await page.reload()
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
