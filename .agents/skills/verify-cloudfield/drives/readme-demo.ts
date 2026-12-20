#!/usr/bin/env bun
// The README demo, driven through the dashboard: launch from the Board with a
// real ask, allow the test run the agent asks for after its edit, then read the result. Needs
// the mock's PromptDemoAsk. Records video.webm for docs/media/README.md.
// Desktop only; run it on a fresh instance so the Board is empty.
// Run: control-cloudfield drive <run> drives/readme-demo.ts

export default async function ({ page, open, step, shot, rpc, expect }) {
  const dialog = page.getByRole('dialog', { name: 'New session' })
  const card = page.locator('[id^="session-request-docked-"]')
  const allow = card.getByRole('button', { name: 'Allow', exact: true })
  const log = page.getByRole('log', { name: 'Chat' })

  await page.emulateMedia({ reducedMotion: 'reduce' })

  await step('give the member a display name', async () => {
    await rpc('member.rename', { display_name: 'Dana' })
  })

  await step('open the Board and dismiss the Docker banner', async () => {
    await open('page=board')
    await page.evaluate(() => { document.documentElement.style.zoom = '1.3' })
    await page.addStyleTag({ content: '[data-sonner-toaster] { display: none }' })
    await expect(page.getByText('No sessions yet').first()).toBeVisible()
    const dismiss = page.getByRole('button', { name: 'Dismiss', exact: true })
    if (await dismiss.count()) await dismiss.click()
    await page.waitForTimeout(1500)
  })

  await step('launch a session from the Board', async () => {
    await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' }).click()
    await expect(dialog).toBeVisible()
    await page.locator('main').first().evaluate((el) => { el.style.visibility = 'hidden' })
    await page.waitForTimeout(2000)
    await dialog.getByLabel('Task').pressSequentially('Round invoice totals to cents and keep the tests passing.', { delay: 25 })
    await page.waitForTimeout(800)
    await dialog.getByRole('combobox', { name: 'Model' }).click()
    await page.getByRole('combobox', { name: 'Models' }).fill('default')
    await page.keyboard.press('Enter')
    await expect(dialog.getByRole('combobox', { name: 'Model' })).toContainText('default')
    await page.waitForTimeout(600)
    await dialog.getByRole('button', { name: 'Launch', exact: true }).hover()
    await page.waitForTimeout(400)
    await dialog.getByRole('button', { name: 'Launch', exact: true }).click()
    await expect(dialog).toBeHidden({ timeout: 120_000 })
    await page.locator('main').first().evaluate((el) => { el.style.visibility = '' })
    const hide = page.getByRole('button', { name: 'Hide details' })
    if (await hide.count()) await hide.click()
  })

  await step('the agent asks to run npm test; hold the card, allow', async () => {
    await expect(card).toContainText('npm test', { timeout: 120_000 })
    await expect(allow).toBeVisible()
    await page.waitForTimeout(600)
    await shot('question')
    await allow.hover()
    await page.waitForTimeout(300)
    await allow.click()
  })

  await step('the tests pass, the edit lands and the changes bar opens', async () => {
    await expect(log.getByText('The totals now round to cents before they are returned.')).toBeVisible({ timeout: 90_000 })
    await expect(log.getByText(/^Finished in \d+s$/).last()).toBeVisible({ timeout: 60_000 })
    const changes = page.getByRole('region', { name: 'Changes', exact: true })
    await expect(changes).toBeVisible()
    await page.waitForTimeout(3200)
    await expect(page.getByRole('button', { name: /^Working/ })).toHaveCount(0, { timeout: 8000 }).catch(() => {})
    await changes.getByRole('button', { name: /^1 file changed/ }).click()
    await expect(changes.getByRole('button', { name: /billing\.js/ })).toBeVisible()
    await page.waitForTimeout(1500)
    await log.evaluate((el) => { let n: HTMLElement | null = el; while (n && n.scrollHeight <= n.clientHeight + 1) n = n.parentElement; if (n) n.scrollTop = n.scrollHeight - n.clientHeight - 45 })
    await page.waitForTimeout(1500)
    await shot('result')
  })
}
