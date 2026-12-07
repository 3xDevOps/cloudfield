// Images attached in the New session dialog against a real gateway and
// server. Starting a sandbox needs Docker, so run.launch answers with a run
// the server never started, added to run.list and run.get; the session page
// then uploads the images and sends them as the message after the task.

import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const runID = 'run-launch-images'
// A 1x1 PNG.
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==', 'base64')

test('images attached at launch reach the new session as its next message', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server.addr, repo)
  const id = await memberID(alice)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const now = new Date().toISOString()
  const run = {
    id: runID, workspace_id: workspaces[0].id, member_id: id, account_member_id: id,
    task: 'match the header to this screenshot', title: 'Match the header to this screenshot',
    harness: 'claude', mode: 'tui', status: 'running', state: 'working', status_seq: 1,
    branch: `aether/${runID}`, created_at: now, started_at: now, finished_at: null,
  }

  let launched = false
  const launches: Record<string, unknown>[] = []
  const uploads: string[] = []
  const injects: { message: string; attachments?: string[] }[] = []
  await page.route('**/api/v1/agent.list', (route) => route.fulfill({ json: { agents: [{ name: 'claude', display_name: 'Claude Code', source: 'shipped', installed: true, login_found: true, default_mode: 'tui' }] } }))
  await page.route('**/api/v1/run.launch', async (route) => {
    launches.push(route.request().postDataJSON())
    launched = true
    await route.fulfill({ json: { run } })
  })
  await page.route('**/api/v1/run.list', async (route) => {
    const list = await (await route.fetch()).json()
    await route.fulfill({ json: { ...list, runs: [...(list.runs ?? []), ...(launched ? [run] : [])] } })
  })
  await page.route('**/api/v1/run.get', async (route) => {
    if (route.request().postDataJSON()?.run_id !== runID) return route.fallback()
    await route.fulfill({ json: { run } })
  })
  await page.route('**/api/v1/terminal.image', async (route) => {
    uploads.push(route.request().postDataJSON().run_id)
    await route.fulfill({ json: { path: `/home/alice/.aether/terminal-images/${uploads.length}.png` } })
  })
  await page.route('**/api/v1/run.inject', async (route) => {
    const sent = route.request().postDataJSON()
    injects.push(sent)
    await route.fulfill({ json: { message: { id: 'msg-1', run_id: runID, workspace_id: run.workspace_id, actor_id: id, kind: 'steer_request', state: 'sent', body: sent.message, attachments: sent.attachments, created_at: now } } })
  })

  await page.goto(alice.url)
  const nav = test.info().project.use.isMobile ? 'Main navigation' : 'Cloudfield'
  await page.getByRole('navigation', { name: nav }).getByRole('button', { name: 'New session' }).click()
  const dialog = page.getByRole('dialog', { name: 'New session' })
  await dialog.getByLabel('Task').fill(run.task)
  await expect(dialog.getByRole('button', { name: 'Attach images' })).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('dialog-empty.png') })

  await dialog.getByLabel('Choose images to attach').setInputFiles([{ name: 'header.png', mimeType: 'image/png', buffer: png }])
  await dialog.getByLabel('Task').evaluate((box, bytes) => {
    const data = new DataTransfer()
    data.items.add(new File([new Uint8Array(bytes)], 'pasted.png', { type: 'image/png' }))
    box.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
  }, [...png])
  const strip = dialog.getByRole('list', { name: 'Attached images' })
  await expect(strip.getByRole('img')).toHaveCount(2)
  await page.screenshot({ path: test.info().outputPath('dialog-images.png') })

  await dialog.getByRole('button', { name: 'Launch' }).click()
  await expect.poll(() => injects.length).toBe(1)
  expect(launches[0]).toMatchObject({ task: run.task })
  expect(launches[0]).not.toHaveProperty('attachments')
  expect(uploads).toEqual([runID, runID])
  expect(injects[0]).toMatchObject({ message: '', attachments: ['/home/alice/.aether/terminal-images/1.png', '/home/alice/.aether/terminal-images/2.png'] })
})
