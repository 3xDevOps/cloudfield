// A reload paints the saved state under a banner that leaves when the fresh
// state lands. The environment terminal must reach its PTY once, at its final
// size, rather than once under the banner and again after it.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'the environment terminal needs a reachable Docker daemon')

test.use({ viewport: { width: 1600, height: 1000 }, hasTouch: false })

test('a reload sends the environment terminal one size', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server.addr, repo)

  const sizes: string[] = []
  page.on('websocket', (ws) => {
    if (!/\/ws\//.test(ws.url()) || /\/ws\/events/.test(ws.url())) return
    ws.on('framesent', (frame) => {
      if (typeof frame.payload !== 'string') return
      try {
        const message = JSON.parse(frame.payload) as { cols?: unknown; rows?: unknown }
        if (typeof message.cols === 'number' && typeof message.rows === 'number') sizes.push(`${message.cols}x${message.rows}`)
      } catch {
        // Keystrokes, not a size.
      }
    })
  })

  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Environment', exact: true }).click()
  const dock = page.getByRole('region', { name: 'Environment terminal' })
  await dock.getByRole('button', { name: 'Open', exact: true }).click()
  await expect(dock.locator('.xterm-rows')).toContainText(/[$#]/, { timeout: 120_000 })
  await expect.poll(() => page.evaluate(() => Object.keys(localStorage).some((k) => k.startsWith('aether.snapshot.v1:')))).toBe(true)

  // Hold the fresh state until released, so the saved state and its banner
  // stay on screen while the dock reaches a running environment.
  let release = () => {}
  const held = new Promise<void>((resolve) => (release = resolve))
  await page.route(/\/api\/v1\/server\.info/, async (route) => {
    await held
    await route.continue()
  })
  sizes.length = 0
  await page.reload()
  const banner = page.getByText(/^Saved state from /)
  await expect(banner).toBeVisible()
  await expect.poll(async () => sizes.length > 0 || (await dock.getByText('Connecting to your environment').isVisible()), { timeout: 60_000 }).toBe(true)
  await page.waitForTimeout(1500)
  expect(sizes, 'sizes sent while the saved state was on screen').toEqual([])
  release()
  await expect(banner).toHaveCount(0, { timeout: 15_000 })
  await expect(dock.locator('.xterm-rows')).toContainText(/[$#]/, { timeout: 60_000 })
  // Let a resize that would follow the banner's leaving reach the socket.
  await page.waitForTimeout(1500)
  const rows = await dock.locator('.xterm-rows > div').count()
  const distinct = [...new Set(sizes)]
  expect(distinct).toHaveLength(1)
  expect(distinct[0]).toMatch(new RegExp(`x${rows}$`))
})
