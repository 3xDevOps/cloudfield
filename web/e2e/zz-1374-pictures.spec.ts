// Not committed: pictures for #1374.
import { writeFileSync } from 'node:fs'

import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

test.use({ colorScheme: 'dark', reducedMotion: 'reduce', serverOptions: { args: ['--first-event-grace', '3s', '--poll-interval', '1s'] } })

const out = process.env.SHOTS ?? '/tmp/s/shots'

test('pictures of a possibly stalled turn', async ({ page, aether }) => {
  await page.setViewportSize({ width: 1280, height: 720 })
  const alice = await aether.member('alice')
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server.addr, repo)
  await aether.installACPMock(alice, await memberID(alice))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'mock', mode: 'acp', task: 'demo' })

  await page.goto(`${alice.url}&run=${run.id}`)
  const log = page.getByRole('log', { name: 'Chat' })
  const runs = page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('region', { name: 'Sessions' })
  const header = page.locator('[data-slot="pane-header"]')
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  await expect(log.getByText('pong').first()).toBeVisible({ timeout: 60_000 })
  await box.fill('chatter')
  await box.press('Enter')
  const state = header.locator('[title^="Possibly stalled since"]')
  await expect(state).toBeVisible({ timeout: 60_000 })
  writeFileSync(`${out}-title.txt`, `${await state.getAttribute('title')}\n`)

  await runs.getByRole('button', { name: /^Possibly stalled · / }).hover()
  const details = page.locator('[data-slot="run-details"]')
  await expect(details).toBeVisible()
  await page.screenshot({ path: `${out}-desktop-details.png`, animations: 'disabled' })
  await details.screenshot({ path: `${out}-desktop-box.png`, animations: 'disabled' })

  await page.mouse.move(900, 500)
  await expect(details).toBeHidden()
  // A headless browser paints no native tooltip: draw the real title text where the browser would.
  await state.evaluate((el) => {
    const r = el.getBoundingClientRect()
    const tip = document.createElement('div')
    tip.textContent = el.getAttribute('title')
    tip.style.cssText = `position:fixed;left:${r.left + 16}px;top:${r.bottom + 14}px;max-width:330px;z-index:9999;background:#2b2b2b;color:#e8e8e8;border:1px solid #767676;padding:3px 6px;font:12px/1.35 system-ui,sans-serif;box-shadow:0 2px 6px rgba(0,0,0,.5)`
    tip.id = 'drawn-title'
    document.body.append(tip)
  })
  await page.screenshot({ path: `${out}-desktop.png`, animations: 'disabled' })
  await page.locator('#drawn-title').evaluate((el) => el.remove())
  await page.setViewportSize({ width: 412, height: 839 })
  await page.waitForTimeout(1000)
  await page.screenshot({ path: `${out}-phone.png`, animations: 'disabled' })
  const where = await page.evaluate(() => [...document.querySelectorAll('*')].filter((e) => (e.getAttribute('title') ?? '').includes('Why:') || [...e.childNodes].some((n) => n.nodeType === 3 && (n.textContent ?? '').includes('Why:'))).map((e) => `${e.tagName} slot=${e.closest('[data-slot]')?.getAttribute('data-slot')} visible=${(e as HTMLElement).offsetParent !== null} title=${e.getAttribute('title') ?? ''} text=${e.textContent?.slice(0, 200)}`))
  writeFileSync(`${out}-phone-where.txt`, `${where.join('\n')}\n`)
})
