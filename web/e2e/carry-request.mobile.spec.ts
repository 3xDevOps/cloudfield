// A carried session's start request on a phone, against a real server and
// gateway; e2e/carry-request.ts plants it. Its two answers are touch
// targets: rows at least 44px tall that never overlap, Start first.

import { box, noDevice, plantRequest, requestCard } from './carry-request'
import { expect, test } from './mobile'

test.use({ colorScheme: 'dark' })

for (const server of [false, true]) {
  for (const width of [360, 430]) {
    test(`a start request's answers are full touch targets, Start first, at ${width}px${server ? " on the server's own dashboard" : ''}`, async ({ page, cloudfield }, testInfo) => {
      await page.setViewportSize({ width, height: 844 })
      const { url, sent } = await plantRequest(page, cloudfield, server)
      await page.goto(url)
      const card = requestCard(page)
      const allow = card.getByRole('button', { name: 'Start with my GitHub login' })
      const deny = card.getByRole('button', { name: 'Keep it stopped' })
      await expect(deny).toBeInViewport()
      const [a, d] = [await box(allow), await box(deny)]
      for (const [name, b] of [['Start', a], ['Keep it stopped', d]] as const) expect(b.height, `${name} tall enough`).toBeGreaterThanOrEqual(44)
      expect(d.y, 'Keep it stopped under Start').toBeGreaterThanOrEqual(a.y + a.height)
      if (server) {
        const why = await box(card.getByText(noDevice))
        expect(why.y, 'why under the answers').toBeGreaterThanOrEqual(d.y + d.height)
      }
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
      await page.screenshot({ path: testInfo.outputPath(`carry-request${server ? '-server' : ''}-${width}.png`), animations: 'disabled' })

      await deny.tap()
      await expect.poll(() => sent).toEqual([expect.objectContaining({ request_id: 'carry-q8w2', option_id: 'deny-once' })])
    })
  }
}
