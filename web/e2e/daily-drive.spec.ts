// Terminal cards: a batch of resizes runs with Stop steps in sight, marks each
// step it sent, and says at which step and why it stopped. The Assistant is
// planted (daily-cards.ts), so the server's batch ends are planted in the
// words internal/sshd/daily_drive.go writes; the batch runner, its lease and
// a person's takeover are covered by the daily_drive tests in internal/sshd.

import type { Locator, Page } from '@playwright/test'
import { type Card, dailyOptions, editCard, plantDaily, shop } from './daily-cards'
import { expect, test } from './fixtures'

test.use({ serverOptions: dailyOptions, colorScheme: 'dark' })

const runID = 'run-login-redirect'
const label = 'Limit the login redirect to same-origin paths'
const sizes = ['100 × 30', '120 × 40', '90 × 20']

const resizeCard: Card = {
  id: 'card-drive',
  method: 'daily.drive',
  tool: 'cloudfield_session_drive',
  input: { action: 'terminal_steps', run_id: runID, terminal_id: 'shell', steps: [{ kind: 'resize', cols: 100, rows: 30 }, { kind: 'resize', cols: 120, rows: 40 }, { kind: 'resize', cols: 90, rows: 20 }] },
  summary: `Resize terminal shell: ${label}`,
  daily: {
    title: 'Resize terminal shell',
    target: { kind: 'run', id: runID, label },
    lines: [{ label: 'Session', value: 'yours' }, { label: 'Terminal', value: 'shell' }, { label: 'Started by', value: 'A person' }, { label: 'Size now', value: '80 × 24' }],
    body: { kind: 'table', label: 'Steps', rows: [['Step', 'Exactly what is sent'], ...sizes.map((size, i) => [String(i + 1), `resize to ${size}`])] },
    facts: [{ name: 'incarnation', label: 'Terminal incarnation', value: '8f3a51c2d9e04b7a6c1d2e3f40516273' }, { name: 'process', label: 'Process', value: 'running' }],
    confirm: 'Resize',
    warning: 'Takes the terminal only if nobody is driving it, for at most 2 minutes.',
  },
}

async function running(page: Page, alice: { url: string }) {
  const planted = await plantDaily(page)
  await page.goto(`${alice.url}&assistant=1`)
  await planted.connected()
  planted.raise(resizeCard)
  const assistant = page.locator('#assistant')
  await assistant.getByRole('group', { name: `Approve this action? ${resizeCard.summary}` }).getByRole('button', { name: 'Resize' }).click()
  await expect.poll(() => planted.confirmed.length).toBe(1)
  planted.approve(resizeCard)
  const card = assistant.getByRole('group', { name: resizeCard.daily.title, exact: true })
  await expect(card).toContainText('Running. Stop steps ends the batch before its next step.')
  return { planted, card }
}

const step = (card: Locator, cell: string) => card.getByRole('region', { name: /^Steps/ }).getByText(cell, { exact: true })

test('a batch shows Stop steps while it runs and marks every step once done', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const { alice } = await shop(cloudfield)
  const { planted, card } = await running(page, alice)
  for (const size of sizes) await expect(step(card, `resize to ${size}`)).toBeVisible()
  await expect(card.getByRole('button', { name: 'Stop steps' })).toBeInViewport()
  // The card is in sight, so the docked copy of it offers no second Stop steps.
  await expect(page.locator('#assistant').getByText('Running. Stop steps ends the batch before its next step.')).toHaveCount(1)

  planted.end(resizeCard, 'succeeded')
  await expect(card).toContainText(/Done at \S/)
  for (const n of ['✓ 1', '✓ 2', '✓ 3']) await expect(step(card, n)).toBeVisible()
  await expect(card.getByRole('button', { name: 'Stop steps' })).toBeHidden()
})

test('Stop steps on a phone ends the batch of its card, and the card says where it stopped', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { alice } = await shop(cloudfield)
  const stops: unknown[] = []
  await page.route('**/api/v1/daily.drive.stop', (route) => {
    stops.push(route.request().postDataJSON())
    return route.fulfill({ json: { stopped: true } })
  })
  const { planted, card } = await running(page, alice)
  const stop = card.getByRole('button', { name: 'Stop steps' })
  await expect(stop).toBeInViewport()
  await stop.click()
  await expect.poll(() => stops).toEqual([{ card_id: resizeCard.id }])
  await expect(card).toContainText('Stopping before the next step.')

  planted.end(resizeCard, 'failed', 'Stopped at step 2: you pressed Stop steps.')
  await expect(card).toContainText('Stopped at step 2: you pressed Stop steps.')
  await expect(step(card, '✓ 1')).toBeVisible()
  await expect(step(card, '2')).toBeVisible()
})

test('a batch a person took over says who, and marks only the steps sent before', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const { alice } = await shop(cloudfield)
  const { planted, card } = await running(page, alice)
  planted.end(resizeCard, 'failed', 'Stopped at step 3: you took over.')
  await expect(card).toContainText('Stopped at step 3: you took over.')
  await expect(card).not.toContainText('Can no longer run.')
  for (const n of ['✓ 1', '✓ 2', '3']) await expect(step(card, n)).toBeVisible()
})

test('on a phone with another card waiting, the running card keeps its Stop steps in sight', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { alice } = await shop(cloudfield)
  const stops: unknown[] = []
  await page.route('**/api/v1/daily.drive.stop', (route) => {
    stops.push(route.request().postDataJSON())
    return route.fulfill({ json: { stopped: true } })
  })
  const planted = await plantDaily(page)
  await page.goto(`${alice.url}&assistant=1`)
  await planted.connected()
  planted.raise(editCard)
  planted.raise(resizeCard)
  const assistant = page.locator('#assistant')
  await assistant.getByRole('group', { name: `Approve this action? ${resizeCard.summary}` }).getByRole('button', { name: 'Resize' }).click()
  await expect.poll(() => planted.confirmed.length).toBe(1)
  planted.approve(resizeCard)
  await expect(assistant.getByRole('group', { name: `Approve this action? ${editCard.summary}` })).toBeVisible()
  const stop = assistant.getByRole('group', { name: `Approved, running: ${resizeCard.summary}` }).getByRole('button', { name: 'Stop steps' })
  await stop.scrollIntoViewIfNeeded()
  await expect(stop).toBeInViewport()
  await stop.click()
  await expect.poll(() => stops).toEqual([{ card_id: resizeCard.id }])
})

test('a card approved after its turn ended still shows Stop steps while it runs', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const { alice } = await shop(cloudfield)
  await page.route('**/api/v1/daily.drive.stop', (route) => route.fulfill({ json: { stopped: true } }))
  const planted = await plantDaily(page)
  await page.goto(`${alice.url}&assistant=1`)
  await planted.connected()
  planted.raise(resizeCard)
  planted.turnEnds(resizeCard)
  const assistant = page.locator('#assistant')
  await assistant.getByRole('group', { name: `Approve this action? ${resizeCard.summary}` }).getByRole('button', { name: 'Resize' }).click()
  await expect.poll(() => planted.confirmed.length).toBe(1)
  planted.approve(resizeCard)
  const running = assistant.getByRole('group', { name: `Approved, running: ${resizeCard.summary}` })
  await running.getByRole('button', { name: 'Stop steps' }).click()
  await expect(running).toContainText('Stopping before the next step.')
})

test('on a phone, Stop steps on a card approved and not yet running ends it before any step', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { alice } = await shop(cloudfield)
  const stops: unknown[] = []
  await page.route('**/api/v1/daily.drive.stop', (route) => {
    stops.push(route.request().postDataJSON())
    return route.fulfill({ json: { stopped: true } })
  })
  const planted = await plantDaily(page)
  await page.goto(`${alice.url}&assistant=1`)
  await planted.connected()
  planted.raise(resizeCard)
  const assistant = page.locator('#assistant')
  await assistant.getByRole('group', { name: `Approve this action? ${resizeCard.summary}` }).getByRole('button', { name: 'Resize' }).click()
  await expect.poll(() => planted.confirmed.length).toBe(1)
  planted.approve(resizeCard, 'approved')
  // One Stop steps, on whichever copy of the card is in sight.
  const stop = assistant.locator('[data-slot="request-footer"]').filter({ hasText: 'Running. Stop steps ends the batch before its next step.' }).getByRole('button', { name: 'Stop steps' })
  await expect(stop).toHaveCount(1)
  await expect(stop).toBeInViewport()
  await stop.click()
  await expect.poll(() => stops).toEqual([{ card_id: resizeCard.id }])
  await expect(assistant).toContainText('Stopping before the next step.')

  planted.end(resizeCard, 'failed', 'Stopped: you pressed Stop steps.')
  const card = assistant.getByRole('group', { name: resizeCard.daily.title, exact: true })
  await expect(card).toContainText('Stopped: you pressed Stop steps.')
  await expect(step(card, '1')).toBeVisible()
  await expect(step(card, '✓ 1')).toBeHidden()
})

const browserCard: Card = {
  id: 'card-browser',
  method: 'daily.drive',
  tool: 'cloudfield_session_drive',
  input: { action: 'browser_steps', run_id: runID, steps: [{ kind: 'scroll', delta_y: 400 }, { kind: 'wait', condition: 'text', match: 'Signed in' }] },
  summary: `Use the browser in session ${runID}`,
  daily: {
    title: 'Use the browser',
    target: { kind: 'run', id: runID, label },
    lines: [{ label: 'Session', value: 'yours' }, { label: 'Page', value: 'http://localhost:3000/login' }, { label: 'Title', value: 'Sign in' }],
    body: { kind: 'table', label: 'Steps', rows: [['Step', 'Exactly what is sent'], ['1', 'scroll by 0, 400 at the middle of the view'], ['2', 'wait for text: "Signed in"']] },
    facts: [{ name: 'incarnation', label: 'Browser incarnation', value: '5c2e8a91f04d3b7e6a1c9d2f30415263' }, { name: 'page_revision', label: 'Page revision', value: '4' }],
    confirm: 'Use the browser',
    warning: 'Takes the browser only if nobody is driving it, for at most 2 minutes.',
  },
}

test('a browser batch on a phone shows its steps whole, keeps Stop steps in sight, and marks the steps it sent', async ({ page, cloudfield }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  await page.goto(`${alice.url}&assistant=1`)
  await planted.connected()
  planted.raise(browserCard)
  const assistant = page.locator('#assistant')
  const asked = assistant.getByRole('group', { name: `Approve this action? ${browserCard.summary}` })
  await expect(asked).toContainText('scroll by 0, 400 at the middle of the view')
  await expect(asked).toContainText('wait for text: "Signed in"')
  await asked.getByRole('button', { name: 'Use the browser' }).click()
  await expect.poll(() => planted.confirmed.length).toBe(1)
  planted.approve(browserCard)
  const card = assistant.getByRole('group', { name: browserCard.daily.title, exact: true })
  const stop = card.getByRole('button', { name: 'Stop steps' })
  await expect(stop).toBeInViewport()
  planted.end(browserCard, 'failed', 'Stopped at step 2: Pat took over.')
  await expect(card).toContainText('Stopped at step 2: Pat took over.')
  await expect(step(card, '✓ 1')).toBeVisible()
  await expect(step(card, '2')).toBeVisible()
})
