// The team resource map at phone widths, on the planted answer
// resource-map.ts describes: the tiles stay inside the page and the list
// under them carries every amount a small tile cannot.

import { expect, test } from './fixtures'
import { plantResourceMap, shoot } from './resource-map'

for (const width of [360, 430]) {
  test.describe(`at ${width}px`, () => {
    test.use({ viewport: { width, height: 844 }, colorScheme: 'dark' })

    test('the resource map fits the page and its list names every session VM', async ({ page, aether }) => {
      const section = await plantResourceMap(page, aether)
      const tiles = section.locator('[data-kind]')
      await expect(tiles).toHaveCount(7)
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
      expect(overflow).toBeLessThanOrEqual(0)
      const outside = await tiles.evaluateAll((nodes) => nodes.filter((n) => {
        const box = n.getBoundingClientRect()
        return box.left < 0 || box.right > window.innerWidth
      }).length)
      expect(outside).toBe(0)
      await shoot(page, 'memory')

      const rows = section.getByRole('list', { name: 'Session VMs by Memory' }).locator(':scope > li')
      await expect(rows).toHaveCount(8)
      await rows.last().scrollIntoViewIfNeeded()
      await expect(rows.last()).toHaveText('Free5.0 GB15%')
      await shoot(page, 'memory-list')

      await section.getByRole('tab', { name: 'CPU' }).click()
      await expect(section.getByText('8.25 of 10 cores used · 1.75 cores free')).toBeVisible()
      await section.scrollIntoViewIfNeeded()
      await shoot(page, 'cpu')
    })
  })
}
