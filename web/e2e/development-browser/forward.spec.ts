import { expect, test } from '../fixtures'
import { dockerReachable } from '../harness/server'
import { launchBrowserFixture, showBrowser } from './fixture'
import type { LocalForwardStatusResult } from '../../src/lib/api'

test.skip(!dockerReachable(), 'Website discovery requires a running session')

test('a loopback site is available before opening Browser and remains independent of the shared page', async ({ page, context, cloudfield }) => {
  const fixture = await launchBrowserFixture(cloudfield)
  try {
    const { member, runID } = fixture
    const mapped = async () => (await member.api.local<LocalForwardStatusResult>('forward.status')).forwards
      .find((item) => item.target === `run:${runID}` && item.port === 31873)
    await page.goto(`${member.url}&run=${runID}`)
    await expect.poll(mapped).toMatchObject({ scheme: 'http' })
    const address = `http://localhost:${(await mapped())!.local_port}`
    const outside = await context.newPage()
    await outside.goto(address)
    await outside.getByLabel('Shared note').fill('Private draft')
    await expect(outside.getByText('Note: Private draft')).toBeVisible()
    await page.bringToFront()
    await showBrowser(page)
    const list = page.getByRole('list', { name: 'Listening ports' })
    await expect(list.getByRole('link', { name: address })).toBeVisible()
    const fits = await list.evaluate((element) => {
      const box = element.closest('[data-slot="empty-state"]')!
      const style = getComputedStyle(box)
      return element.clientWidth <= box.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)
    })
    expect(fits).toBe(true)
    await list.getByRole('button', { name: /^Open localhost:31873/ }).click()
    await fixture.waitText('Shared login app')
    const shared = (await fixture.snapshot()).nodes.find((node) => node.role === 'textbox' && node.name === 'Shared note')
    expect(shared).toBeDefined()
    expect(shared?.value ?? '').toBe('')
    await fixture.hotUpdate()
    await fixture.waitText('Updated without logout')
    await expect(outside.getByRole('heading')).toHaveText('Updated without logout')
    await expect(outside.getByLabel('Shared note')).toHaveValue('Private draft')
    await page.getByRole('button', { name: /^Ports,/ }).click()
    const open = page.getByRole('link', { name: address })
    await expect(open).toHaveAttribute('href', address)
    await open.hover()
    await expect(page.getByRole('tooltip', { name: 'Open on this computer', exact: true })).toBeVisible()
    const toggle = page.getByRole('switch', { name: /Forward to this computer.*31873/ })
    await expect(toggle).toBeChecked()
    await toggle.hover()
    await expect(page.getByRole('tooltip', { name: 'Forward to this computer', exact: true })).toBeVisible()
    await toggle.click()
    await expect(toggle).not.toBeChecked()
    await expect(open).toHaveCount(0)
    await expect.poll(mapped).toBeUndefined()
    await fixture.waitText('Updated without logout')
    await toggle.press('Space')
    await expect(toggle).toBeChecked()
    await expect.poll(mapped).toMatchObject({ scheme: 'http' })
  } finally { await fixture.stop() }
})
