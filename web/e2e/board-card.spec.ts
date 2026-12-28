// Only a real browser shows the card's action above its stretched open
// target, and a real server takes the reply it sends. Both a Needs you
// card's answer and a finished card's Resume show without hover.

import { plantEnded } from './ended-session'
import { expect, test } from './fixtures'
import { runCoordCLI } from './harness/coord'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

// The container may still be provisioning, so the first report retries
// until the socket answers; the turn then ends once the run is running.
// Only `agent idle` marks a turn end, as the real pi reporter sends it; a
// question waits for one.
const idleAgent = `i=0
until /opt/cloudfield/cloudfield-server report pi --json '{"state":"working"}' >/dev/null; do
  i=$((i + 1))
  if [ "$i" -ge 300 ]; then exit 1; fi
  sleep 0.1
done
sleep 2
/opt/cloudfield/cloudfield-server report pi --json '{"state":"waiting","reason":"agent idle"}'
sleep 600`

test('an idle agent moves from Turn ended to Needs you when it asks, then takes a reply', async ({ page, cloudfield }) => {
  test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  cloudfield.installAgent(await memberID(alice), 'claude', idleAgent)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  // The card under test is the needs-input row a workspace with questions off shows.
  await alice.api.rpc('workspace.settings', { workspace_id: workspaces[0].id, questions: false })
  const task = 'an agent that stops and waits'
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id,
    harness: 'claude',
    task,
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(alice.url)
  const column = (name: string) => page.getByRole('region', { name }).getByRole('article').filter({ hasText: task })
  await expect(page.getByRole('region', { name: 'Finished' }).getByRole('heading', { name: 'Turn ended' })).toBeVisible({ timeout: 180_000 })
  await expect(column('Finished')).toBeVisible()
  await expect(column('Working')).toHaveCount(0)
  await expect(column('Needs you')).toHaveCount(0)

  runCoordCLI(run.id, ['report', '--outcome', 'needs-input', '--summary', 'Which suite next?', '--idempotency-key', 'board-question'])
  const card = column('Needs you')
  await expect(card.getByText('Agent asks: Which suite next?')).toBeVisible({ timeout: 30_000 })

  const reply = card.getByRole('button', { name: 'Reply' })
  await expect(reply).toBeInViewport()
  await reply.click()
  const composer = page.getByRole('dialog', { name: `Reply to ${task}` })
  await composer.getByRole('textbox', { name: 'Message to the agent' }).fill('carry on with the tests')
  await composer.getByRole('button', { name: 'Send' }).click()

  await expect(composer).toBeHidden()
  await expect(card.getByRole('button', { name: task, exact: true })).toBeFocused()
  await expect(page.getByText(/^Message (sent|queued)$/)).toBeVisible()
  const { messages } = await alice.api.rpc<{ messages: { body: string }[] }>('run.room.list', {
    workspace_id: workspaces[0].id,
    run_id: run.id,
  })
  expect(messages.map((m) => m.body)).toContain('carry on with the tests')

  await card.getByRole('button', { name: task, exact: true }).focus()
  await page.keyboard.press('o')
  await expect(page.getByRole('heading', { name: task, exact: true })).toBeVisible()
})

test('a finished card shows Resume without hover, and its press asks the server to resume the session', async ({ page, cloudfield }) => {
  const { url, planted } = await plantEnded(page, cloudfield, true, { status: 'merged', reason: 'closed', finish_unopened: false })
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(url)
  const card = page.getByRole('region', { name: 'Finished' }).getByRole('article').filter({ hasText: 'Add retry to the nightly export job' })
  const resume = card.getByRole('button', { name: 'Resume', exact: true })
  await expect(resume).toBeInViewport()
  await resume.click()
  await expect.poll(() => planted.resumes).toBe(1)
})
