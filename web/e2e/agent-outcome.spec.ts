import { expect, test, type Cloudfield } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { filledButtons } from './ended-session'
import { holdEnd } from './held-end'
import { SessionViews } from './pages/session-views'

const conversation = '5b8e1d4c-2f7a-4c19-a63e-90d4b7e2c158'

// The run may still be provisioning, which includes up to 25 seconds of the
// pre-launch harness update, so the report retries for as long as the test
// waits for the card. The outcome becomes reviewable at the Stop hook, which
// records the conversation as Claude Code's does: a new sandbox starts the
// agent again only with `--resume <id>`, then the message sent with the
// resume as its first prompt, and then it only reads prompts.
const reportSuccess = `until [ $# -eq 0 ] || [ "$1" = --resume ]; do shift; done
resumed=$2
if [ -z "$resumed" ]; then
  end=$(($(date +%s) + 180))
  until cloudfield-internal report --outcome success --summary 'outcome review fixture' --idempotency-key outcome-review-fixture >/dev/null; do
    if [ "$(date +%s)" -ge "$end" ]; then exit 1; fi
    sleep 0.1
  done
  printf '%s\\n' '{"hook_event_name":"Stop","session_id":"${conversation}"}' | /opt/cloudfield/cloudfield-server report claude
fi
prompted() {
  printf '%s\\n' '{"hook_event_name":"UserPromptSubmit"}' | /opt/cloudfield/cloudfield-server report claude
  echo "follow-up received: $1"
}
case $3 in --*|'') ;; *) prompted "$3" ;; esac
while IFS= read -r line; do
  prompted "$line"
done`

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

async function launch(cloudfield: Cloudfield, task: string) {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  cloudfield.installAgent(await memberID(alice), 'claude', reportSuccess)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id,
    harness: 'claude',
    task,
  })
  return { alice, run }
}

interface Reviewed {
  status: string
  started_at: string
  finished_at: string | null
  outcome_unseen?: boolean
  review?: string
  sandbox?: { state: string }
}

test('a reported success waits in Finished, never Needs you, until answered, Not yet withdraws it, and the same run accepts a follow-up', async ({ page, cloudfield }) => {
  const task = 'an agent that reports its own success'
  const { alice, run } = await launch(cloudfield, task)
  const read = async () => (await alice.api.rpc<{ run: Reviewed }>('run.get', { run_id: run.id })).run

  await page.setViewportSize({ width: 1568, height: 1000 })
  await page.goto(alice.url)
  const card = (column: string) =>
    page.getByRole('region', { name: column }).getByRole('article').filter({ hasText: task })
  const board = () => page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Home', exact: true }).click()
  // Finished files a success awaiting review under To review, whose cards offer Review.
  await expect(card('Finished').getByRole('button', { name: 'Review', exact: true })).toBeVisible({ timeout: 180_000 })
  await expect(page.getByRole('region', { name: 'Finished' }).getByText('To review', { exact: true })).toBeVisible()
  await expect(card('Needs you')).toHaveCount(0)
  expect((await read()).review).toBe('ready')

  // Opening the run marks the outcome seen but leaves the question open.
  await card('Finished').click({ position: { x: 16, y: 12 } })
  await expect.poll(async () => (await read()).outcome_unseen ?? false).toBe(false)
  const prompt = page.getByRole('region', { name: 'Finish' })
  await expect(prompt).toContainText('Finished / ')
  await expect(prompt).toContainText('outcome review fixture')
  await board()
  await expect(card('Finished')).toBeVisible()

  await card('Finished').click({ position: { x: 16, y: 12 } })
  await prompt.getByRole('button', { name: 'Review later' }).click()
  await expect(prompt).toContainText('Kept for later / Finished / ')
  await expect.poll(async () => (await read()).review).toBe('later')
  await board()
  await expect(card('Needs you')).toHaveCount(0)
  await expect(card('Finished').getByRole('button', { name: 'Review', exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Finished' }).getByText('To review', { exact: true })).toBeVisible()

  const before = await read()
  expect(before.status).toBe('needs-attention')
  expect(before.finished_at).toBeNull()
  await card('Finished').click({ position: { x: 16, y: 12 } })
  await new SessionViews(page).show('Chat')
  await prompt.getByRole('button', { name: 'Review now' }).click()
  await prompt.getByRole('button', { name: 'Not yet' }).click()
  await expect(prompt).toHaveCount(0)
  await expect.poll(async () => (await read()).review ?? '').toBe('')
  const composer = page.getByRole('textbox', { name: 'Message the agent' })
  await expect(composer).toBeFocused()
  await expect(composer).toHaveAttribute('placeholder', 'Say what is left to do')
  await composer.fill('please check the retry path')
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await expect.poll(async () => {
    const continued = await read()
    expect(continued.started_at).toBe(before.started_at)
    return continued.status
  }).toBe('running')
})

test('Mark complete shows the session closing while the server saves its work, then closes it as completed', async ({ page, cloudfield }) => {
  const task = 'an agent whose success is accepted'
  const { alice, run } = await launch(cloudfield, task)
  const read = async () => (await alice.api.rpc<{ run: Reviewed }>('run.get', { run_id: run.id })).run

  await page.setViewportSize({ width: 1568, height: 1000 })
  const releaseEnd = await holdEnd(page)
  await page.goto(alice.url)
  const card = (column: string) =>
    page.getByRole('region', { name: column }).getByRole('article').filter({ hasText: task })
  // Finished files a success awaiting review under To review, whose cards offer Review.
  await expect(card('Finished').getByRole('button', { name: 'Review', exact: true })).toBeVisible({ timeout: 180_000 })
  await expect(page.getByRole('region', { name: 'Finished' }).getByText('To review', { exact: true })).toBeVisible()
  await card('Finished').click({ position: { x: 16, y: 12 } })
  const prompt = page.getByRole('region', { name: 'Finish' })
  await prompt.getByRole('button', { name: 'Mark complete' }).click()
  await expect(page.getByRole('status').filter({ hasText: /^Closing$/ })).toBeVisible({ timeout: 60_000 })
  const closing = page.locator('[data-slot="callout"]').filter({ hasText: 'Closing… Saving work to ', visible: true })
  await expect(closing).toBeVisible()
  await expect(closing).toContainText('Resume comes back when Cloudfield is done.')
  await expect(prompt).toHaveCount(0)
  releaseEnd()
  await expect(prompt).toContainText('Marked complete', { timeout: 60_000 })
  await expect(page.getByRole('status').filter({ hasText: 'Completed' })).toBeVisible({ timeout: 60_000 })
  await expect.poll(async () => {
    const done = await read()
    return [done.status, done.review]
  }, { timeout: 60_000 }).toEqual(['completed', 'accepted'])
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Home', exact: true }).click()
  await expect(card('Needs you')).toHaveCount(0)
  await expect(card('Finished').getByText('Marked complete', { exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Finished' }).getByText('Done', { exact: true })).toBeVisible()
})

test('a completed session keeps its message box, whose Resume and send reopens it in a new sandbox and hands the agent the message', async ({ page, cloudfield }) => {
  const task = 'an agent that is resumed after completion'
  const { alice, run } = await launch(cloudfield, task)
  const read = async () => (await alice.api.rpc<{ run: Reviewed }>('run.get', { run_id: run.id })).run

  await page.setViewportSize({ width: 1568, height: 1000 })
  await page.goto(alice.url)
  const card = (column: string) =>
    page.getByRole('region', { name: column }).getByRole('article').filter({ hasText: task })
  // Finished files a success awaiting review under To review, whose cards offer Review.
  await expect(card('Finished').getByRole('button', { name: 'Review', exact: true })).toBeVisible({ timeout: 180_000 })
  await expect(page.getByRole('region', { name: 'Finished' }).getByText('To review', { exact: true })).toBeVisible()
  await card('Finished').click({ position: { x: 16, y: 12 } })
  await page.getByRole('region', { name: 'Finish' }).getByRole('button', { name: 'Mark complete' }).click()
  await expect.poll(async () => {
    const closed = await read()
    return [closed.status, closed.sandbox?.state]
  }, { timeout: 60_000 }).toEqual(['completed', 'none'])

  await new SessionViews(page).show('Chat')
  const composer = page.getByRole('textbox', { name: 'Message the agent' })
  await expect(composer).toBeEditable()
  await expect(page.getByRole('button', { name: 'Send', exact: true })).toBeDisabled()
  await expect(filledButtons(page)).toHaveText(['Resume'])
  await composer.fill('one more pass over the retry path')
  await expect(filledButtons(page)).toHaveText(['Resume and send'])
  await page.getByRole('button', { name: 'Resume and send', exact: true }).click()
  await expect.poll(async () => {
    const live = await read()
    return [live.sandbox?.state, live.status, live.finished_at]
  }, { timeout: 120_000 }).toEqual(['awake', 'running', null])
})
