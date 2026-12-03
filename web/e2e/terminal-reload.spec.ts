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

  // Hold the fresh state so the saved state, and its banner, are on screen.
  await page.route(/\/api\/v1\/server\.info/, async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 3000))
    await route.continue()
  })
  sizes.length = 0
  await page.reload()
  const banner = page.getByText(/^Saved state from /)
  await expect(banner).toBeVisible()
  await expect(banner).toHaveCount(0, { timeout: 15_000 })
  await expect(dock.locator('.xterm-rows')).toContainText(/[$#]/, { timeout: 60_000 })
  // Let a resize that would follow the banner's leaving reach the socket.
  await page.waitForTimeout(1500)
  expect(sizes).toHaveLength(1)
  expect(sizes[0]).toMatch(new RegExp(`x${await dock.locator('.xterm-rows > div').count()}$`))
})
