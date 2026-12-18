// The team resource map on Insights › System, on the planted answer
// resource-map.ts describes: tiles in proportion to what each session VM
// holds, a session split between its subsessions, and nothing of a session
// the reader may not open but its owner and size.

import { expect, test } from './fixtures'
import { plantResourceMap, shoot } from './resource-map'

test.use({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })

test('the resource map sizes each session VM by the chosen resource and lists what is free', async ({ page, aether }) => {
  const section = await plantResourceMap(page, aether)
  const tiles = section.locator('[data-kind]')
  await expect(tiles).toHaveCount(7)
  const sizes = await tiles.evaluateAll((nodes) => nodes.map((n) => ({ kind: n.getAttribute('data-kind'), area: n.clientWidth * n.clientHeight, text: n.textContent ?? '' })))
  const [largest] = sizes
  const paused = sizes.find((t) => t.text.startsWith('profile the importer'))!
  expect(largest.text).toContain('rewrite the checkout flow')
  expect(largest.text).toContain('port the cart tests')
  expect(largest.text).toContain('Shared in the VM')
  expect(paused.area / largest.area).toBeGreaterThan(0.55)
  expect(paused.area / largest.area).toBeLessThan(0.75)
  const hidden = sizes.filter((t) => t.kind === 'hidden').map((t) => t.text)
  expect(hidden.some((text) => text.startsWith('A session of '))).toBe(true)
  expect(hidden.some((text) => text.startsWith('A session you cannot open'))).toBe(true)

  const rows = section.getByRole('list', { name: 'Session VMs by Memory' })
  await expect(rows.getByRole('listitem').filter({ hasText: /^Free/ })).toHaveText('Free5.0 GB15%')
  await expect(section.getByRole('list', { name: 'Inside rewrite the checkout flow' }).getByRole('listitem')).toHaveCount(4)
  await shoot(page, 'memory', section)

  await section.getByRole('tab', { name: 'CPU' }).click()
  await expect(section.getByText('8.25 of 10 cores used · 1.75 cores free')).toBeVisible()
  await expect(tiles).toHaveCount(5)
  await expect(section.getByText('1 session VM has no reading and is left out of the total.')).toBeVisible()
  await expect(section.getByRole('list', { name: 'Session VMs by CPU' }).getByRole('listitem').filter({ hasText: 'A session you cannot open' })).toHaveText('A session you cannot openNot measured yet')
  await shoot(page, 'cpu', section)

  await section.getByRole('tab', { name: 'Disk' }).click()
  await expect(section.getByText('82 GB of 250 GB taken · 168 GB free')).toBeVisible()
  await shoot(page, 'disk', section)
})
