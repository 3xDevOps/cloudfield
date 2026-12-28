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

test('pictures load before they scroll into view, and scrolling back does not load them again', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  await cloudfield.installACPMock(alice, await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id, harness: 'mock', mode: 'acp', task: 'Send the screenshots',
  })
  await page.goto(`${alice.url}&run=${run.id}`)
  const log = page.getByRole('log', { name: 'Chat' })
  await expect(log.getByText('pong').first()).toBeVisible({ timeout: 60_000 })
  const interrupt = page.getByRole('button', { name: 'Interrupt the agent' })
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  const file = (n: number) => `echo ${png} | base64 -d > /tmp/shot-${n}.png`

  // While its pictures load, a table is as wide as with them.
  let release = () => {}
  const held = new Promise<void>((resolve) => { release = resolve })
  await page.route('**/artifacts/**', async (route) => {
    await held
    await route.continue()
  })
  await expect(interrupt).toBeHidden()
  await box.fill(`run: ${file(0)}; printf '| Before | After |\\n| --- | --- |\\n| ![Old](sandbox:/tmp/shot-0.png) | ![New](sandbox:/tmp/shot-0.png) |\\n'`)
  await box.press('Enter')
  const table = log.getByRole('table')
  await expect(table.getByText('Loading New…')).toBeVisible()
  const width = () => table.getByRole('cell').last().evaluate((node) => node.clientWidth)
  const loading = await width()
  release()
  await expect(table.getByRole('img', { name: 'New' })).toBeVisible()
  expect(Math.abs(await width() - loading)).toBeLessThan(5)
  await page.unroute('**/artifacts/**')

  for (let n = 1; n <= pictures; n++) {
    await expect(interrupt).toBeHidden()
    await box.fill(`run: ${file(n)}; echo "![Shot ${n}](sandbox:/tmp/shot-${n}.png)"`)
    await box.press('Enter')
    await expect(log.getByRole('img', { name: `Shot ${n}`, exact: true })).toBeVisible()
  }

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
  // A picture is in the page only once it has loaded, so each is kept from here on.
  for (let n = pictures; n >= 1; n--) await scroll(n, -200)
  await expect(table.getByRole('img', { name: 'New' })).toBeAttached()
  const again: string[] = []
  page.on('request', (request) => {
    if (request.url().includes('/artifacts/')) again.push(request.url())
  })
  await scroll(pictures, 400)
  await scroll(1, -400)
  expect(again).toEqual([])

  // A session left and opened again looks as far ahead as the first time.
  await alice.api.rpc('run.launch', { workspace_id: workspaces[0].id, harness: 'mock', mode: 'acp', task: 'Another session' })
  await page.getByText('Another session').first().click()
  await expect(picture(1)).toBeHidden()
  await page.goBack()
  await expect(picture(pictures)).toBeInViewport()
  await expect(picture(pictures - 2)).toBeAttached()
  await expect(picture(pictures - 2)).not.toBeInViewport()
})
