// Pictures an agent sends are ready before they scroll into view, and stay
// when they scroll out: Chat mounts only the rows near the view, so each of
// these fails when a picture lives and dies with its row.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

// A blank 1280x800 PNG.
const png = 'iVBORw0KGgoAAAANSUhEUgAABQAAAAMgAQAAAABU4/JWAAAAlElEQVR42u3BMQEAAADCoPVPbQdvoAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAACA1wD3LwAB2VLyvgAAAABJRU5ErkJggg=='
const pictures = 8

test('pictures load before they scroll into view, and scrolling back does not load them again', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  await aether.installACPMock(alice, await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id, harness: 'mock', mode: 'acp', task: 'Send the screenshots',
  })
  await page.goto(`${alice.url}&run=${run.id}`)
  const log = page.getByRole('log', { name: 'Chat' })
  await expect(log.getByText('pong').first()).toBeVisible({ timeout: 60_000 })
  const interrupt = page.getByRole('button', { name: 'Interrupt the agent' })
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  for (let n = 1; n <= pictures; n++) {
    await expect(interrupt).toBeHidden()
    await box.fill(`run: echo ${png} | base64 -d > /tmp/shot-${n}.png; echo "![Shot ${n}](sandbox:/tmp/shot-${n}.png)"`)
    await box.press('Enter')
    await expect(log.getByRole('img', { name: `Shot ${n}`, exact: true })).toBeVisible()
  }

  // One cut short for a picture on screen starts again later, so only finished downloads count.
  let downloads = 0
  page.on('requestfinished', (request) => {
    if (request.url().includes('/artifacts/')) downloads++
  })
  await page.reload()
  const picture = (n: number) => log.getByRole('img', { name: `Shot ${n}`, exact: true })
  await expect(picture(pictures)).toBeInViewport()
  // Nothing has scrolled yet, and this one is a whole view above.
  await expect(picture(pictures - 2)).toBeAttached()
  await expect(picture(pictures - 2)).not.toBeInViewport()

  await log.hover()
  const scroll = async (to: number, by: number) => {
    await expect(async () => {
      await page.mouse.wheel(0, by)
      await expect(picture(to)).toBeInViewport({ timeout: 50 })
    }).toPass({ intervals: [20] })
  }
  await scroll(1, -400)
  await scroll(pictures, 400)
  await scroll(1, -400)
  expect(downloads).toBe(pictures)
})
