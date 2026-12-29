// The team resource map at phone widths, on the planted answer
// resource-map.ts describes: the tiles stay inside the page and the list
// under them carries every amount a small tile cannot.

import { expect, test } from './fixtures'
import { clippedFigures, plantResourceMap, shoot } from './resource-map'

for (const width of [360, 430]) {
  test.describe(`at ${width}px`, () => {
    test.use({ viewport: { width, height: 844 }, colorScheme: 'dark' })

    test('the resource map fits the page and its list names every session VM', async ({ page, cloudfield }) => {
      const { section } = await plantResourceMap(page, cloudfield)
      const tiles = section.locator('[data-kind]')
      await expect(tiles).toHaveCount(7)
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
      expect(overflow).toBeLessThanOrEqual(0)
      const outside = await tiles.evaluateAll((nodes) => nodes.filter((n) => {
        const box = n.getBoundingClientRect()
        return box.left < 0 || box.right > window.innerWidth
      }).length)
      expect(outside).toBe(0)
      await expect(tiles.filter({ hasText: 'port the cart tests' })).toHaveCount(0)
      expect(await clippedFigures(section)).toBe(0)
      const map = section.getByRole('group', { name: 'Map of session VMs by Memory' })
      const held = map.getByRole('button', { name: /^fix the flaky upload spec,/ })
      await expect(held.getByText('Held back')).toBeVisible()
      await expect(section.getByRole('list', { name: 'Key' })).toBeVisible()
      const key = await section.getByRole('list', { name: 'Key' }).boundingBox()
      const free = await map.getByRole('button', { name: /^Free, / }).boundingBox()
      const box = await map.boundingBox()
      expect(key!.y).toBeGreaterThan(box!.y + box!.height)
      expect(free!.y + free!.height).toBeGreaterThan(box!.y + box!.height - 3)
      expect(free!.width).toBeGreaterThan(box!.width - 3)
      await shoot(page, 'memory', section)
      await held.click()
      await expect(section.getByRole('group', { name: 'Selected tile' })).toContainText('fix the flaky upload spec')

      const rows = section.getByRole('list', { name: 'Session VMs by Memory' }).locator(':scope > li')
      await expect(rows).toHaveCount(8)
      await rows.last().scrollIntoViewIfNeeded()
      await expect(rows.last()).toHaveText('Free5.0 GB15.2%')
      await shoot(page, 'memory-list')

      await section.getByRole('tab', { name: 'CPU' }).click()
      await expect(section.getByText('At least 8.25 of 10 cores used. Shares show measured use only.')).toBeVisible()
      await shoot(page, 'cpu', section)

      await section.getByRole('tab', { name: 'Disk' }).click()
      await expect(section.getByText('At least 82.0 GB of 250.0 GB used. Shares show measured use only.')).toBeVisible()
      expect(await clippedFigures(section)).toBe(0)
      await shoot(page, 'disk', section)
    })
  })
}
