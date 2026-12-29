// The phone shell against a real server: the tab bar at the narrowest and
// widest common phones, Needs you as the landing page with its count, and
// an agent's permission denied from its card (approving one opens the
// session, where its change is shown) and a question answered from its card.

import { runCoordCLI } from './harness/coord'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { expect, test } from './mobile'

const overflowX = (page: import('@playwright/test').Page) =>
  page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)

for (const width of [360, 430]) {
  test(`the tab bar fits a ${width}px phone and Needs you is home`, async ({ page, cloudfield }) => {
    await page.setViewportSize({ width, height: 800 })
    const alice = await cloudfield.member('alice')
    const repo = await cloudfield.seedRepo('project')
    await seedWorkspace(alice, cloudfield.server, repo)
    await page.goto(alice.url)

    const tabs = page.getByRole('navigation', { name: 'Main navigation' })
    await expect(tabs).toBeInViewport({ ratio: 1 })
    const needsYou = tabs.getByRole('button', { name: /^Needs you/ })
    await expect(needsYou).toHaveAttribute('aria-current', 'page')
    await expect(page.getByRole('banner')).toContainText('Needs you')
    await expect(page.getByRole('heading', { name: 'Nothing needs you' })).toBeVisible()
    for (const name of [/^Needs you/, 'Sessions', 'New session', 'More']) {
      const box = await tabs.getByRole('button', { name }).boundingBox()
      expect(box?.height ?? 0).toBeGreaterThanOrEqual(44)
      expect(box?.width ?? 0).toBeGreaterThanOrEqual(44)
    }
    expect(await overflowX(page)).toBe(0)

    await tabs.getByRole('button', { name: 'Sessions' }).tap()
    await expect(page.getByRole('main').getByRole('region', { name: 'Sessions' })).toBeVisible()
    expect(await overflowX(page)).toBe(0)

    await tabs.getByRole('button', { name: 'More' }).tap()
    const more = page.getByRole('dialog', { name: 'More' })
    await more.getByRole('button', { name: 'Settings' }).tap()
    await expect(more).toBeHidden()
    await expect(page.getByRole('banner')).toContainText('Settings')
    expect(await overflowX(page)).toBe(0)
  })
}

test('Status keeps the timer controls clear of Close on a phone', async ({ page, cloudfield }) => {
  await page.emulateMedia({ colorScheme: 'dark' })
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  await page.goto(alice.url)
  await page.getByRole('button', { name: /^Status: / }).tap()
  const panel = page.getByRole('dialog', { name: 'Status' })
  const toggle = panel.getByRole('switch', { name: 'Always allow for now' })
  await toggle.tap()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Turn on for 8 hours' }).tap()
  await panel.getByRole('button', { name: 'Turn off now' }).tap()
  await expect(toggle).toBeEnabled()
  await expect(toggle).not.toBeChecked()
  await panel.getByRole('button', { name: 'Close', exact: true }).tap()
  await expect(panel).toBeHidden()
})

// The container may still be provisioning, so the first report retries
// until the socket answers; then the turn ends, as the pi reporter says it.
const idleAgent = `i=0
until /opt/cloudfield/cloudfield-server report pi --json '{"state":"working"}' >/dev/null; do
  i=$((i + 1))
  if [ "$i" -ge 300 ]; then exit 1; fi
  sleep 0.1
done
sleep 2
/opt/cloudfield/cloudfield-server report pi --json '{"state":"waiting","reason":"agent idle"}'
sleep 600`

test('Needs you denies a permission and replies to a question from their cards', async ({ page, cloudfield }) => {
  test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const id = await memberID(alice)
  await cloudfield.installACPMock(alice, id)
  cloudfield.installAgent(id, 'claude', idleAgent)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  // The card under test is the needs-input row a workspace with questions off shows.
  await alice.api.rpc('workspace.settings', { workspace_id: workspaces[0].id, questions: false })
  const launch = (params: Record<string, unknown>) =>
    alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, ...params })
  // The mock asks only when a whole prompt is 'ask permission'; a launch's first prompt also carries run instructions.
  const asker = await launch({ harness: 'mock', mode: 'acp', task: 'demo' })
  await expect.poll(async () => {
    const history = await alice.api.rpc<{ frames: unknown[] }>('run.acp.history', { run_id: asker.run.id })
    return JSON.stringify(history.frames)
  }, { timeout: 180_000 }).toContain('pong')
  await alice.api.rpc('run.inject', { run_id: asker.run.id, message: 'ask permission', idempotency_key: `phone-permission-${asker.run.id}` })
  const idle = await launch({ harness: 'claude', task: 'an agent that stops and asks' })
  // Starting a container adds a network interface, and Chromium fails any
  // request in flight then with net::ERR_NETWORK_CHANGED. A script chunk lost
  // that way leaves the dashboard blank, so load it only once both are up.
  await expect.poll(async () => {
    const status = await alice.api.rpc<{ run: { state?: string } }>('run.get', { run_id: idle.run.id })
    return status.run.state
  }, { timeout: 180_000 }).toBe('waiting')

  await page.goto(alice.url)
  const cards = page.getByRole('list', { name: 'Needs you' })
  const permission = cards.getByRole('group').filter({ hasText: 'Permission requested' })
  await expect(permission.getByRole('button', { name: 'Review in session' })).toBeVisible({ timeout: 180_000 })
  await expect(permission.getByRole('button', { name: 'Approve' })).toHaveCount(0)
  // A command request is answered on the card in the agent's words, with Cloudfield's Always allow beside them; never the agent's own rule.
  await expect(permission.getByRole('button', { name: 'Allow', exact: true })).toBeVisible()
  await expect(permission.getByRole('group', { name: 'Always allow' }).getByRole('button')).toHaveText(['Always allow in this session', 'Always allow in all my sessions'])
  await expect(permission.getByRole('button', { name: /don't ask|agent's rule/i })).toHaveCount(0)

  runCoordCLI(idle.run.id, ['report', '--outcome', 'needs-input', '--summary', 'Which suite next?', '--idempotency-key', 'phone-question'])
  const question = cards.getByRole('group').filter({ hasText: 'Agent asks: Which suite next?' })
  await expect(question).toBeVisible({ timeout: 30_000 })

  const tabs = page.getByRole('navigation', { name: 'Main navigation' })
  await expect(tabs.getByRole('button', { name: 'Needs you, 2' })).toBeVisible()
  // Requests rank before what only needs the agent's own question answered.
  await expect(cards.getByRole('group').first()).toContainText('Permission requested')

  const deny = permission.getByRole('button', { name: 'Reject', exact: true })
  expect((await deny.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44)
  await deny.tap()
  await expect(permission).toHaveCount(0, { timeout: 30_000 })
  await expect(tabs.getByRole('button', { name: 'Needs you, 1' })).toBeVisible()
  await expect.poll(async () => {
    const history = await alice.api.rpc<{ frames: { item?: { text?: string } }[] }>('run.acp.history', { run_id: asker.run.id })
    return JSON.stringify(history.frames)
  }, { timeout: 30_000 }).toContain('permission: reject')

  await question.getByRole('textbox', { name: /^Reply to / }).fill('carry on with the tests')
  await question.getByRole('button', { name: 'Send', exact: true }).tap()
  await expect(page.getByText(/^Reply (sent|queued)$/)).toBeVisible()
  const { messages } = await alice.api.rpc<{ messages: { body: string }[] }>('run.room.list', {
    workspace_id: workspaces[0].id,
    run_id: idle.run.id,
  })
  expect(messages.map((m) => m.body)).toContain('carry on with the tests')

  await question.getByRole('button', { name: 'an agent that stops and asks' }).tap()
  await expect(page.getByRole('heading', { name: 'an agent that stops and asks', exact: true })).toBeVisible()
})
