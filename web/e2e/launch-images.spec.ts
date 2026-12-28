// Images attached in New session against a real gateway and
// server. Starting a sandbox needs Docker, so run.launch answers with an
// Enhanced run the server never started, added to run.list and run.get, and
// its session stream is answered in the browser with the task's turn running;
// the session page then uploads the images and steers that turn with them.

import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

const runID = 'run-launch-images'
// A 1x1 PNG.
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==', 'base64')

test('images attached at launch reach the new session as its next message', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const id = await memberID(alice)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const now = new Date().toISOString()
  const run = {
    id: runID, workspace_id: workspaces[0].id, member_id: id, account_member_id: id,
    task: 'match the header to this screenshot', title: 'Match the header to this screenshot',
    harness: 'claude', mode: 'acp', acp: true, status: 'running', state: 'working', status_seq: 1,
    branch: `cloudfield/${runID}`, created_at: now, started_at: now, finished_at: null,
  }

  let launched = false
  const launches: Record<string, unknown>[] = []
  const uploads: string[] = []
  const injects: { message: string; steer?: boolean; attachments?: string[] }[] = []
  await page.route('**/api/v1/agent.list', (route) => route.fulfill({ json: { agents: [{ name: 'claude', display_name: 'Claude Code', source: 'shipped', installed: true, login_found: true, enhanced: 'adapter', enhanced_installed: true, default_mode: 'acp' }] } }))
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
  await page.routeWebSocket(new RegExp(`/ws/acp/${runID}`), (ws) => {
    let opened = false
    ws.onMessage(() => {
      if (opened) return
      opened = true
      const head = {
        ok: true, seq: 2, replay: 2, epoch: 0, live: true, has_control: true, control_generation: 1,
        state: { turn_in_flight: true, queued: 0, pending: [], last_activity: now, prompt_images: true },
      }
      const start = { seq: 1, item: { seq: 1, epoch: 0, time: now, turn: 1, kind: 'turn_start' } }
      const task = { seq: 2, item: { seq: 2, epoch: 0, time: now, turn: 1, kind: 'message', message: { role: 'user', message_id: 'task', text: run.task, complete: true } } }
      ws.send([head, start, task].map((frame) => JSON.stringify(frame)).join('\n'))
    })
  })
  await page.route('**/api/v1/terminal.image', async (route) => {
    uploads.push(route.request().postDataJSON().run_id)
    await route.fulfill({ json: { path: `/home/alice/.cloudfield/terminal-images/${uploads.length}.png` } })
  })
  await page.route('**/api/v1/run.inject', async (route) => {
    const sent = route.request().postDataJSON()
    injects.push(sent)
    await route.fulfill({ json: { message: { id: 'msg-1', run_id: runID, workspace_id: run.workspace_id, actor_id: id, kind: 'steer_request', state: 'sent', body: sent.message, attachments: sent.attachments, created_at: now } } })
  })

  await page.goto(alice.url)
  const nav = test.info().project.use.isMobile ? 'Main navigation' : 'Cloudfield'
  await page.getByRole('navigation', { name: nav }).getByRole('button', { name: 'New session' }).click()
  const dialog = page.getByRole('region', { name: 'New session' })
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
  expect(launches[0]).toMatchObject({ task: run.task, mode: 'acp' })
  expect(launches[0]).not.toHaveProperty('attachments')
  expect(uploads).toEqual([runID, runID])
  expect(injects[0]).toMatchObject({ message: '', steer: true, attachments: ['/home/alice/.cloudfield/terminal-images/1.png', '/home/alice/.cloudfield/terminal-images/2.png'] })
})
