// The team resource map on Insights › System, on the planted answer
// resource-map.ts describes: tiles in proportion to what each session VM
// holds, a session split between its subsessions, and nothing of a session
// the reader may not open but its owner and size.

import { expect, test } from './fixtures'
import { clippedFigures, plantResourceMap, shoot } from './resource-map'

test.use({ viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })

test('the resource map sizes each session VM by the chosen resource and lists what is free', async ({ page, cloudfield }) => {
  const { section } = await plantResourceMap(page, cloudfield)
  const tiles = section.locator('[data-kind]')
  await expect(tiles).toHaveCount(7)
  const sizes = await tiles.evaluateAll((nodes) => nodes.map((n) => ({ kind: n.getAttribute('data-kind'), area: n.clientWidth * n.clientHeight, text: n.textContent ?? '' })))
  const [largest] = sizes
  const paused = sizes.find((t) => t.text.startsWith('profile the importer'))!
  expect(largest.text).toContain('rewrite the checkout flow')
  expect(largest.text).toContain('port the cart tests')
  expect(largest.text).toContain('Shared in the VM')
  expect(paused.text).toContain('Asleep')
  expect(paused.area / largest.area).toBeGreaterThan(0.55)
  expect(paused.area / largest.area).toBeLessThan(0.75)
  const hidden = sizes.filter((t) => t.kind === 'hidden').map((t) => t.text)
  expect(hidden.some((text) => text.startsWith('Session of '))).toBe(true)
  expect(hidden.some((text) => text.startsWith('Cannot open'))).toBe(true)
  expect(await clippedFigures(section)).toBe(0)

  const map = section.getByRole('group', { name: 'Map of session VMs by Memory' })
  await expect(map.getByRole('button', { name: /^fix the flaky upload spec,/ }).getByText('Held back')).toBeVisible()
  const free = await map.getByRole('button', { name: /^Free, / }).boundingBox()
  const box = await map.boundingBox()
  expect(free!.x + free!.width).toBeGreaterThan(box!.x + box!.width - 3)
  expect(free!.width / box!.width).toBeGreaterThan(0.14)
  expect(free!.width / box!.width).toBeLessThan(0.16)

  await map.getByRole('button', { name: /^A session of / }).click()
  await expect(section.getByRole('group', { name: 'Selected tile' })).toHaveText(/^A session of .*3\.0 GB9\.1%$/)

  const rows = section.getByRole('list', { name: 'Session VMs by Memory' })
  await expect(rows.getByRole('listitem').filter({ hasText: /^Free/ })).toHaveText('Free5.0 GB15.2%')
  await expect(section.getByRole('list', { name: 'Inside rewrite the checkout flow' }).getByRole('listitem')).toHaveCount(4)
  await shoot(page, 'memory', section)

  await section.getByRole('tab', { name: 'CPU' }).click()
  await expect(section.getByText('At least 8.25 of 10 cores used. Shares show measured use only.')).toBeVisible()
  await expect(tiles).toHaveCount(5)
  await expect(section.getByText('1 session VM has no reading and is left out of the total.')).toBeVisible()
  await expect(section.getByRole('list', { name: 'Session VMs by CPU' }).getByRole('listitem').filter({ hasText: /^Free/ })).toHaveCount(0)
  await expect(section.getByRole('button', { name: /^Free, / })).toHaveCount(0)
  await expect(section.getByRole('list', { name: 'Session VMs by CPU' }).getByRole('listitem').filter({ hasText: 'A session you cannot open' })).toHaveText('A session you cannot openNot measured yet')
  expect(await clippedFigures(section)).toBe(0)
  await shoot(page, 'cpu', section)

  await section.getByRole('tab', { name: 'Disk' }).click()
  await expect(section.getByText('At least 82.0 GB of 250.0 GB used. Shares show measured use only.')).toBeVisible()
  expect(await clippedFigures(section)).toBe(0)
  await shoot(page, 'disk', section)
})

test('the resource map says what it has when there is nothing to draw, a limit is passed or a reading fails', async ({ page, cloudfield }) => {
  const { section, show, refusal } = await plantResourceMap(page, cloudfield)
  const tiles = section.locator('[data-kind]')

  await show('near', '28.0 GB of 29.0 GB held · 1.0 GB free')
  await expect(tiles).toHaveCount(7)
  await expect(section.getByRole('list', { name: 'Session VMs by Memory' }).getByRole('listitem').filter({ hasText: /^Free/ })).toHaveText('Free1.0 GB3.4%')
  await shoot(page, 'near-limit', section)

  await show('over', '28.0 GB held, over the limit of 24.0 GB.')
  await expect(tiles).toHaveCount(7)
  await expect(section.getByRole('button', { name: /^Free, / })).toHaveCount(0)
  await shoot(page, 'over-limit', section)

  await show('missing', '7 session VMs have no reading and are left out of the total.')
  await expect(section.getByText('No session VM has an amount to draw.')).toBeVisible()
  await expect(section.getByText('No readings available.')).toBeVisible()
  await expect(section.getByRole('list', { name: 'Session VMs by Memory' }).getByText('The last reading failed')).toHaveCount(7)
  await shoot(page, 'missing', section)

  await show('empty', 'This server has no session VMs.')
  await expect(section.getByText('0 GB of 33.0 GB held · 33.0 GB free')).toBeVisible()
  await shoot(page, 'empty', section)

  await show('refused', refusal)
  await expect(section.getByRole('alert')).toHaveText(refusal)
  await shoot(page, 'error', section)
})
