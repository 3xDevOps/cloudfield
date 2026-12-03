// A reload paints the saved state under a banner that leaves when the fresh
// state lands. The environment terminal must reach its PTY once, at its final
// size, rather than once under the banner and again after it.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'the environment terminal needs a reachable Docker daemon')

test.use({ viewport: { width: 1600, height: 1000 }, hasTouch: false })

test('a reload keeps the session terminal under this tab and sends it one size', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('project'))
  aether.installAgent(await memberID(alice), 'claude', 'while :; do echo agent-ready; sleep 2; done')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'claude', task: 'reload control' })

  const sizes: string[] = []
  page.on('websocket', (ws) => {
    if (!/\/ws\/attach\//.test(ws.url())) return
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

  await page.goto(`${alice.url}&run=${run.id}`)
  const presence = page.getByRole('group', { name: 'Session presence' })
  await expect(page.locator('.xterm-rows:visible')).toContainText('agent-ready', { timeout: 120_000 })
  await expect(presence).toHaveText(/^You control(?! in another tab)/)
  await expect.poll(() => page.evaluate(() => Object.keys(localStorage).some((k) => k.startsWith('aether.snapshot.v1:')))).toBe(true)

  sizes.length = 0
  await page.reload()
  await expect(page.locator('.xterm-rows:visible')).toContainText('agent-ready', { timeout: 60_000 })
  await expect(presence).toHaveText(/^You control(?! in another tab)/)
  // Let a resize that a layout change after the ack would cause reach the socket.
  await page.waitForTimeout(1500)
  await expect(presence).toHaveText(/^You control(?! in another tab)/)
  await expect(page.getByRole('button', { name: 'Take control' })).toHaveCount(0)
  expect([...new Set(sizes)]).toHaveLength(1)
})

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

test('a resize made while the attach waits for its ack reaches the PTY', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server.addr, repo)

  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Environment', exact: true }).click()
  const dock = page.getByRole('region', { name: 'Environment terminal' })
  await dock.getByRole('button', { name: 'Open', exact: true }).click()
  await expect(dock.locator('.xterm-rows')).toContainText(/[$#]/, { timeout: 120_000 })
  await expect.poll(() => page.evaluate(() => Object.keys(localStorage).some((k) => k.startsWith('aether.snapshot.v1:')))).toBe(true)

  // Hold every server message, the ack first, until released.
  const sizes: string[] = []
  let attachSent = () => {}
  const headerSent = new Promise<void>((resolve) => (attachSent = resolve))
  let release = () => {}
  await page.routeWebSocket(/\/ws\/terminal/, (ws) => {
    const server = ws.connectToServer()
    const held: Array<string | Buffer> = []
    let holding = true
    release = () => {
      holding = false
      for (const message of held.splice(0)) ws.send(message)
    }
    ws.onMessage((message) => {
      if (typeof message === 'string') {
        try {
          const frame = JSON.parse(message) as { cols?: unknown; rows?: unknown }
          if (typeof frame.cols === 'number' && typeof frame.rows === 'number') {
            sizes.push(`${frame.cols}x${frame.rows}`)
            attachSent()
          }
        } catch {
          // Keystrokes, not a size.
        }
      }
      server.send(message)
    })
    server.onMessage((message) => {
      if (holding) held.push(message)
      else ws.send(message)
    })
  })
  await page.reload()
  await headerSent
  const shape = () => dock.evaluate((d) => {
    const xterm = d.querySelector('.xterm')!
    return {
      rows: xterm.querySelectorAll('.xterm-rows > div').length,
      fits: xterm.getBoundingClientRect().height <= xterm.parentElement!.getBoundingClientRect().height,
    }
  })
  const before = (await shape()).rows
  await page.setViewportSize({ width: 1600, height: 800 })
  // The terminal resizes itself before the ack, so its resize has been asked for.
  await expect.poll(async () => (await shape()).rows).toBeLessThan(before)
  release()
  await expect(dock.locator('.xterm-rows')).toContainText(/[$#]/, { timeout: 60_000 })
  await expect.poll(async () => {
    const { rows, fits } = await shape()
    return { last: sizes.at(-1)?.endsWith(`x${rows}`), fits }
  }, { timeout: 15_000 }).toEqual({ last: true, fits: true })
})
