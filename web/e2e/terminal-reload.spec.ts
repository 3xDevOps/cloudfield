// A reload paints the saved state under a banner that leaves when the fresh
// state lands. The environment terminal must reach its PTY once, at its final
// size, rather than once under the banner and again after it. The strip
// above a session terminal says where its sandbox is, a reload included, and
// an ended session's terminal shows its recorded screen beside Resume.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { holdSetup, type Session } from './new-sandbox'

test.skip(!dockerReachable(), 'the environment terminal needs a reachable Docker daemon')

test.use({ viewport: { width: 1600, height: 1000 }, hasTouch: false })

test('a reload keeps the session terminal under this tab and sends it one size', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  cloudfield.installAgent(await memberID(alice), 'claude', 'while :; do echo agent-ready; sleep 2; done')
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
  await expect(presence.getByText('You control', { exact: true })).toBeVisible()
  await expect.poll(() => page.evaluate(() => Object.keys(localStorage).some((k) => k.startsWith('cloudfield.snapshot.v1:')))).toBe(true)

  sizes.length = 0
  await page.reload()
  await expect(page.locator('.xterm-rows:visible')).toContainText('agent-ready', { timeout: 60_000 })
  await expect(presence.getByText('You control', { exact: true })).toBeVisible()
  // Let a resize that a layout change after the ack would cause reach the socket.
  await page.waitForTimeout(1500)
  await expect(presence.getByText('You control', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Take control' })).toHaveCount(0)
  expect([...new Set(sizes)]).toHaveLength(1)
})

test('a reload sends the environment terminal one size', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)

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
  await expect.poll(() => page.evaluate(() => Object.keys(localStorage).some((k) => k.startsWith('cloudfield.snapshot.v1:')))).toBe(true)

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

test('a resize made while the attach waits for its ack reaches the PTY', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)

  await page.goto(alice.url)
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Environment', exact: true }).click()
  const dock = page.getByRole('region', { name: 'Environment terminal' })
  await dock.getByRole('button', { name: 'Open', exact: true }).click()
  await expect(dock.locator('.xterm-rows')).toContainText(/[$#]/, { timeout: 120_000 })
  await expect.poll(() => page.evaluate(() => Object.keys(localStorage).some((k) => k.startsWith('cloudfield.snapshot.v1:')))).toBe(true)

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

const conversation = '3b9e4f10-7c2d-4a5e-8f61-2d0c9a7b5e43'

/**
 * A `claude` that reports `conversation` through the reporter Claude Code's
 * hooks call, retrying until the session's socket takes it, then idles.
 * Started with `--resume <id>`, it says so instead.
 */
const recordingAgent = `sleep 1
resumed=
prev=
for arg; do
  [ "$prev" != --resume ] || resumed=$arg
  prev=$arg
done
if [ -n "$resumed" ]; then
  echo "agent resumed conversation $resumed"
else
  end=$(($(date +%s) + 60))
  until [ -z "$(printf '%s\\n' '{"hook_event_name":"Stop","session_id":"${conversation}","stop_hook_active":true}' | /opt/cloudfield/cloudfield-server report claude 2>&1 >/dev/null)" ]; do
    if [ "$(date +%s)" -ge "$end" ]; then exit 1; fi
    sleep 0.1
  done
  echo agent-ready
fi
exec sleep 3600`

test.describe('a session that kept no sandbox', () => {
  test('the strip says the sandbox is gone over the recorded screen, then starting through a reload, and the terminal comes back on the recorded conversation', async ({ page, browser, cloudfield }) => {
    const alice = await cloudfield.member('alice')
    await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
    const id = await memberID(alice)
    cloudfield.installAgent(id, 'claude', recordingAgent)
    const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
    const workspace = workspaces[0].id
    const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspace, harness: 'claude', task: 'resume after a reload' })

    await page.goto(`${alice.url}&run=${run.id}`)
    const presence = page.getByRole('group', { name: 'Session presence' })
    const terminal = page.locator('.xterm-rows:visible')
    await expect(terminal).toContainText('agent-ready', { timeout: 120_000 })
    await alice.api.rpc('run.close', { run_id: run.id, outcome: 'abandoned' })
    await expect(presence).toHaveText(/^Sandbox removed \/ read-only/)
    await expect.poll(async () => (await alice.api.rpc<{ run: Session }>('run.get', { run_id: run.id })).run.sandbox?.state).toBe('none')
    // A browser with nothing saved reads the recorded screen from the server, with Resume above and below it.
    const fresh = await browser.newContext({ viewport: { width: 1600, height: 1000 } })
    try {
      const other = await fresh.newPage()
      await other.goto(`${alice.url}&run=${run.id}`)
      await expect(other.locator('.xterm-rows:visible')).toContainText('agent-ready', { timeout: 60_000 })
      await expect(other.getByRole('group', { name: 'Session presence' })).toHaveText(/^Sandbox removed \/ read-only/)
      await expect(other.locator('[data-slot="pane-header"]').getByRole('button', { name: 'Resume', exact: true })).toBeInViewport()
      await expect(other.getByRole('region', { name: 'Finish' }).getByRole('button', { name: 'Resume', exact: true })).toBeInViewport()
    } finally {
      await fresh.close()
    }

    const release = await holdSetup(alice, workspace, cloudfield.server.memberHome(id))
    await page.locator('[data-slot="pane-header"]').getByRole('button', { name: 'Resume', exact: true }).click()
    await expect(presence).toHaveText(/^Sandbox starting/)
    await page.reload()
    await expect(presence).toHaveText(/^Sandbox starting/)
    release()
    await expect(terminal).toContainText(`agent resumed conversation ${conversation}`, { timeout: 120_000 })
    await expect(terminal).toContainText('This session now runs in a new sandbox.')
    await expect(presence.getByText('You control', { exact: true })).toBeVisible()
  })
})
