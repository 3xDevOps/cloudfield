// A carried session's start request on a phone, against a real server and
// gateway; e2e/carry-request.ts plants it. Its two answers are touch
// targets: each at least 44px tall, with room between them.

import type { Locator } from '@playwright/test'
import { noDevice, plantRequest, requestCard } from './carry-request'
import { expect, test } from './mobile'

// A list refresh can replace a node between two reads: measure once it holds still.
async function box(locator: Locator) {
  let measured: Awaited<ReturnType<Locator['boundingBox']>> = null
  await expect.poll(async () => (measured = await locator.boundingBox())).not.toBeNull()
  return measured!
}

test.use({ colorScheme: 'dark' })

for (const server of [false, true]) {
  for (const width of [360, 430]) {
    test(`a start request's answers are full touch targets with room between them at ${width}px${server ? " on the server's own dashboard" : ''}`, async ({ page, aether }, testInfo) => {
      await page.setViewportSize({ width, height: 844 })
      const { url, sent } = await plantRequest(page, aether, server)
      await page.goto(url)
      const card = requestCard(page)
      const allow = card.getByRole('button', { name: 'Start with my GitHub login' })
      const deny = card.getByRole('button', { name: 'Keep it stopped' })
      await expect(deny).toBeInViewport()
      const [a, d] = [await box(allow), await box(deny)]
      for (const [name, b] of [['Start', a], ['Keep it stopped', d]] as const) expect(b.height, `${name} tall enough`).toBeGreaterThanOrEqual(44)
      expect(a.y - (d.y + d.height), 'room between the answers').toBeGreaterThanOrEqual(12)
      if (server) {
        const why = await box(card.getByText(noDevice))
        expect(why.y, 'why under Start').toBeGreaterThanOrEqual(a.y + a.height)
      }
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
      await page.screenshot({ path: testInfo.outputPath(`carry-request${server ? '-server' : ''}-${width}.png`), animations: 'disabled' })

      await deny.tap()
      await expect.poll(() => sent).toEqual([expect.objectContaining({ request_id: 'carry-q8w2', option_id: 'deny-once' })])
    })
  }
}
