// Files dragged over a session's Chat: the conversation and the composer are
// one drop target, so moving between them keeps the same veil. The run is one
// the server never launched, added to run.list and run.get, and terminal.file
// is answered in the browser, so no container runs.

import { mkdir, writeFile } from 'node:fs/promises'
import { dirname } from 'node:path'
import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'
import { SessionViews } from './pages/session-views'

test('the conversation and composer share one file-drop veil', async ({ page, cloudfield }, testInfo) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const member = await memberID(alice)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const now = new Date().toISOString()
  const run = {
    id: 'run-attachments', workspace_id: workspaces[0].id, member_id: member, account_member_id: member,
    task: 'Review the importer', harness: 'claude', mode: 'tui', status: 'running', state: 'working',
    status_seq: 1, branch: 'cloudfield/run-attachments', created_at: now, started_at: now,
  }
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs: [run] } }))
  await page.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run } }))
  await page.route('**/api/v1/run.room.list', (route) => route.fulfill({ json: { messages: Array.from({ length: 12 }, (_, n) => ({
    id: `msg-attachments-${n}`, workspace_id: run.workspace_id, run_id: run.id, actor_id: member,
    kind: 'steer_request', state: 'sent', body: `Review note ${n + 1} for the importer.`,
    created_at: new Date(Date.parse(now) - (12 - n) * 1_000).toISOString(), updated_at: now,
  })) } }))
  const uploads: string[] = []
  await page.route('**/api/v1/terminal.file', (route) => {
    const { name } = route.request().postDataJSON()
    uploads.push(name)
    return route.fulfill({ json: { path: `/tmp/${name}` } })
  })

  await page.setViewportSize({ width: 1280, height: 720 })
  await page.goto(`${alice.url}&run=${run.id}`)
  await new SessionViews(page).show('Chat')
  const log = page.getByRole('log', { name: 'Chat' })
  await expect(log.getByText('Review note 12 for the importer.')).toBeVisible()
  const box = page.getByRole('textbox', { name: 'Message the agent' })
  await box.fill('Read both files')
  const center = async (target: typeof box) => {
    const bounds = await target.boundingBox()
    if (!bounds) throw new Error('Drop target is not visible')
    return { x: bounds.x + bounds.width / 2, y: bounds.y + bounds.height / 2 }
  }
  const chat = await center(log)
  const composer = await center(box)
  const overlay = page.locator('[data-slot="drop-overlay"]')
  const cdp = await page.context().newCDPSession(page)
  const dragFile = async (name: string) => {
    const file = testInfo.outputPath(name)
    await mkdir(dirname(file), { recursive: true })
    await writeFile(file, name)
    const data = { items: [], files: [file], dragOperationsMask: 1 }
    return (type: 'dragEnter' | 'dragOver' | 'drop' | 'dragCancel', point: typeof chat) =>
      cdp.send('Input.dispatchDragEvent', { type, ...point, data })
  }

  const cancelled = await dragFile('cancelled.txt')
  await cancelled('dragEnter', chat)
  await cancelled('dragOver', chat)
  await expect(overlay).toHaveText('Drop to attach 1 file')
  const veil = await overlay.elementHandle()
  await cancelled('dragOver', composer)
  await expect(overlay).toHaveText('Drop to attach 1 file')
  await cancelled('dragOver', chat)
  await expect(overlay).toHaveText('Drop to attach 1 file')
  expect(await veil?.evaluate((element) => element.isConnected), 'the same veil stays up across the composer').toBe(true)
  // CDP dragCancel alone does not send a dragleave to the page.
  const outside = { x: 0, y: 0 }
  await cancelled('dragOver', outside)
  await cancelled('dragCancel', outside)
  await expect(overlay).toHaveCount(0)
  await expect(page.getByRole('button', { name: /Remove attached file/ })).toHaveCount(0)

  const onChat = await dragFile('chat.txt')
  await onChat('dragEnter', chat)
  await onChat('dragOver', chat)
  await expect(overlay).toHaveText('Drop to attach 1 file')
  await onChat('drop', chat)
  await expect(overlay).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Remove attached file 1: chat.txt' })).toBeEnabled()

  const onComposer = await dragFile('composer.txt')
  await onComposer('dragEnter', composer)
  await onComposer('dragOver', composer)
  await expect(overlay).toHaveText('Drop to attach 1 file')
  await onComposer('drop', composer)
  await expect(overlay).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Remove attached file 2: composer.txt' })).toBeEnabled()
  await expect(box).toHaveValue('Read both files')
  expect(uploads).toEqual(['chat.txt', 'composer.txt'])
})
