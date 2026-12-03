#!/usr/bin/env bun
// The README demo, driven through the dashboard: launch from the Board, answer
// a permission request, then watch an edit finish. Records video.webm for
// docs/media/README.md. Desktop only; run it on a fresh instance so the Board
// is empty.
// Run: control-cloudfield drive <run> drives/readme-demo.ts

export default async function ({ page, open, step, shot, rpc, expect }) {
  const dialog = page.getByRole('dialog', { name: 'New session' })
  const log = page.getByRole('log', { name: 'Chat' })
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  const interrupt = page.getByRole('button', { name: 'Interrupt the agent' })
  const card = page.locator('[id^="session-request-docked-"]')
  const allow = card.getByRole('button', { name: 'Allow', exact: true })

  await step('give the member a display name', async () => {
    await rpc('member.rename', { display_name: 'Dana' })
  })

  await step('open the Board and dismiss the Docker banner', async () => {
    await open('page=board')
    await page.evaluate(() => { document.documentElement.style.zoom = '1.3' })
    await expect(page.getByText('No sessions yet').first()).toBeVisible()
    const dismiss = page.getByRole('button', { name: 'Dismiss', exact: true })
    if (await dismiss.count()) await dismiss.click()
    await page.waitForTimeout(1500)
  })

  await step('launch a session from the Board', async () => {
    await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' }).click()
    await expect(dialog).toBeVisible()
    await dialog.getByLabel('Task').pressSequentially('Round invoice totals to cents', { delay: 25 })
    await page.waitForTimeout(600)
    await dialog.getByRole('button', { name: 'Launch', exact: true }).click()
    await expect(dialog).toBeHidden()
    await expect(log.getByText('pong').first()).toBeVisible({ timeout: 120_000 })
    const hide = page.getByRole('button', { name: 'Hide details' })
    if (await hide.count()) await hide.click()
  })

  await step('ask permission, hold the card, allow', async () => {
    // A message sent while a turn runs steers it, and the mock drops a steer.
    await expect(interrupt).toBeHidden({ timeout: 120_000 })
    await box.pressSequentially('ask permission', { delay: 30 })
    await box.press('Enter')
    await expect(card).toContainText('rm -rf build', { timeout: 60_000 })
    await expect(allow).toBeVisible()
    await page.waitForTimeout(3000)
    await shot('question')
    await allow.click()
    await expect(log.getByText('permission: allow', { exact: true }).last()).toBeVisible({ timeout: 30_000 })
  })

  await step('demo edit finishes and the changes bar opens', async () => {
    await expect(interrupt).toBeHidden({ timeout: 60_000 })
    await box.pressSequentially('demo edit', { delay: 30 })
    await box.press('Enter')
    await expect(log.getByText('The totals now round to cents before they are returned.')).toBeVisible({ timeout: 90_000 })
    await expect(log.getByText(/^Finished in \d+s$/).last()).toBeVisible({ timeout: 60_000 })
    const changes = page.getByRole('region', { name: 'Changes', exact: true })
    await expect(changes).toBeVisible()
    await page.waitForTimeout(600)
    await changes.getByRole('button', { name: /^1 file changed/ }).click()
    await expect(changes.getByRole('button', { name: /billing\.js/ })).toBeVisible()
    await page.waitForTimeout(3200)
  })
  await shot('result')
}
