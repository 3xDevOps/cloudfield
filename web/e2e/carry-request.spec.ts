// A carried session's request to its owner to start it as an ordinary
// session, in Needs you, against a real server and gateway; e2e/ended-session.ts
// plants the session. A session refused a start it can only make carried
// takes minutes of sandbox starts and a real agent login, so the session and
// the server's Needs you item for its request are answered here, in the
// server's words; what is under test is what the owner sees: the request,
// how long it waited, and its two answers, at desktop and phone width.

import type { Locator, Page } from '@playwright/test'
import { plantEnded } from './ended-session'
import { expect, test } from './fixtures'
import { GatewayClient } from './harness/client'

const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString()
const session = 'Add retry to the nightly export job'
// carry.RequestTitle for a start request, and confine.go's refusal, for a repository that uses Git LFS.
// With the failure of the start allowed before, so the question runs long.
const title = `Start "${session}" as an ordinary session, with your GitHub login? It cannot start as a carried session: a repository uses Git LFS. ` +
  'The start you allowed before failed: sandbox did not start: git checkout: error: Your local changes to the following files would be overwritten by checkout: ' +
  'docs/export-schedule.md, internal/export/retry.go, internal/export/retry_test.go, internal/export/backoff.go.'
const refusal = 'sandbox did not start: This session ran as a carried session before and can only run that way. It cannot right now: a repository uses Git LFS. Fix that, or start a new session.'
// How far a button's label runs past its edges, in pixels.
const clipped = (button: Locator) => button.evaluate((el) => {
  const box = el.getBoundingClientRect()
  const range = document.createRange()
  range.selectNodeContents(el)
  const text = range.getBoundingClientRect()
  return Math.max(0, box.left - text.left, text.right - box.right)
})
const overflowX = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)

test.use({ colorScheme: 'dark' })

test('a carried session\'s start request waits in Needs you with how long it waited, and Keep it stopped answers it, at desktop and phone width', async ({ page, aether }, testInfo) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  const { url } = await plantEnded(page, aether, true, {
    status: 'needs-attention', state: 'needs-you', reason: refusal, finished_at: null, finish_unopened: false, status_changed_at: ago(95),
  })
  const gateway = new URL(url)
  const { workspaces } = await new GatewayClient(gateway.host, gateway.searchParams.get('token')!).rpc<{ workspaces: { id: string }[] }>('workspace.list')
  // sshd carryItems: the request's item, with the server's two answers.
  await page.route('**/api/v1/attention.list', (route) => route.fulfill({ json: { items: [{
    kind: 'permission', run_id: 'run-ended-1', workspace_id: workspaces[0].id, title: session, harness: 'claude', reason: 'Permission requested', since: ago(25),
    request: { id: 'carry-q8w2', kind: 'permission', title, carry: true, carry_kind: 'unconfined_start', options: [
      { id: 'allow-once', label: 'Start with my GitHub login', kind: 'allow_once' },
      { id: 'deny-once', label: 'Keep it stopped', kind: 'reject_once' },
    ] },
  }] } }))
  const sent: unknown[] = []
  await page.route('**/api/v1/server.sysbox.status', (route) => route.fulfill({ json: { state: 'on' } }))
  await page.route('**/api/v1/run.input.respond', (route) => {
    sent.push(route.request().postDataJSON())
    return route.fulfill({ json: {} })
  })
  await page.goto(`${url}&page=needs-you`)
  const card = page.getByRole('list', { name: 'Needs you' }).getByRole('listitem').filter({ hasText: title })
  await expect(card).toBeVisible()
  await expect(card).toContainText('Start request · Waiting 25m')
  const allow = card.getByRole('button', { name: 'Start with my GitHub login' })
  const deny = card.getByRole('button', { name: 'Keep it stopped' })
  await expect(allow).toBeVisible()
  await expect(deny).toBeVisible()
  const [a, d] = [(await allow.boundingBox())!, (await deny.boundingBox())!]
  expect(Math.abs(a.y - d.y), 'side by side at 1280').toBeLessThan(1)
  expect(await overflowX(page)).toBe(0)
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('carry-request-1280.png'), animations: 'disabled' })

  for (const width of [430, 360]) {
    await page.setViewportSize({ width, height: 844 })
    await expect(card.getByRole('button', { name: 'Keep it stopped' })).toBeInViewport()
    for (const name of ['Start with my GitHub login', 'Keep it stopped']) expect(await clipped(card.getByRole('button', { name })), `${name} at ${width}`).toBe(0)
    const [a, d] = [(await allow.boundingBox())!, (await deny.boundingBox())!]
    expect(d.y + d.height, `stacked at ${width}`).toBeLessThanOrEqual(a.y)
    expect(Math.abs(a.width - d.width), `as wide at ${width}`).toBeLessThan(1)
    await expect(card.getByRole('button', { name: 'Show more' })).toHaveCount(0)
    const body = (await card.getByText(title).boundingBox())!
    const box = (await card.boundingBox())!
    expect(body.y + body.height, `the question's end inside the card at ${width}`).toBeLessThanOrEqual(box.y + box.height)
    expect(await overflowX(page)).toBe(0)
    await page.screenshot({ path: testInfo.outputPath(`carry-request-${width}.png`), animations: 'disabled' })
  }

  await card.getByRole('button', { name: 'Keep it stopped' }).click()
  await expect.poll(() => sent).toEqual([expect.objectContaining({ run_id: 'run-ended-1', request_id: 'carry-q8w2', option_id: 'deny-once' })])
})
