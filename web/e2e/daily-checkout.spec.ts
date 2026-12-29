// Checkout cards: an edit shows its whole diff, sized, and its outcome once
// approved; a remove names every path it deletes, on the card and in the
// Assistant's line for the call. The cards are planted (daily-cards.ts) in
// the shapes internal/sshd/daily_checkout.go writes.

import { type Card, dailyOptions, editCard, editDiff, headerHolds, plantDaily, reachable, shop } from './daily-cards'
import { expect, test } from './fixtures'

test.use({ serverOptions: dailyOptions, viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })

const runID = 'run-login-redirect'
const label = 'Limit the login redirect to same-origin paths'

const removed = ['docs/old-export.md', 'scripts/export-legacy.sh', 'web/src/export/legacy.ts']

const removeCard: Card = {
  id: 'card-remove',
  method: 'daily.checkout.change',
  tool: 'cloudfield_checkout_change',
  input: { action: 'remove', run_id: runID, paths: removed },
  summary: `Remove 3 files: ${label}`,
  daily: {
    title: 'Remove 3 files',
    target: { kind: 'run', id: runID, label },
    lines: [{ label: 'Session', value: 'yours' }],
    body: { kind: 'text', label: 'Files it removes', text: removed.map((p, i) => `${p}, ${[812, 1430, 2266][i]} bytes`).join('\n') },
    facts: [{ name: 'files_sha256', label: 'SHA-256 of the listed files', value: '0d6e8f1a3c5b7d9e2f4a6c8e0b2d4f6a' }],
    confirm: 'Remove 3 files',
    lost: "the files are deleted from the session's checkout, with any change not committed.",
  },
}

test('an edit card shows its whole diff, and once approved shows that it was done', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  await page.goto(`${alice.url}&assistant=1`)
  await planted.connected()
  planted.raise(editCard)

  const assistant = page.locator('#assistant')
  const waiting = assistant.getByRole('group', { name: `Approve this action? ${editCard.summary}` })
  const input = waiting.getByRole('region', { name: /^Diff/ })
  const lines = editDiff.split('\n')
  // A short input states only its change, not a size, and says it scrolls only when it does.
  await expect(input.getByRole('heading')).toHaveText('Diff+5 −2')
  await expect(input.getByText('Scrolls inside the card. Nothing is cut.')).toBeHidden()
  await expect.poll(() => input.locator('[data-slot="daily-input"]').evaluate((box) => box.scrollWidth <= box.clientWidth)).toBe(true)
  await expect(input.locator('[data-slot="daily-input"] code')).toHaveCount(lines.length)
  await expect(input.locator('[data-slot="daily-input"]')).toContainText('return url.pathname + url.search + url.hash')
  await expect(waiting).toContainText('SHA-256 of web/src/auth/redirect.ts')
  await headerHolds(waiting, editCard.daily)

  await waiting.getByRole('button', { name: 'Save edit' }).click()
  await expect.poll(() => planted.confirmed).toEqual([{ confirmation_id: editCard.id, approve: true, daily_digest: `digest-${editCard.id}` }])
  planted.end(editCard, 'succeeded')
  const done = assistant.getByRole('group', { name: editCard.daily.title, exact: true })
  await expect(done).toContainText(/Done at \S/)
  await expect(done.getByRole('region', { name: /^Diff/ })).toContainText('return url.pathname + url.search + url.hash')
  await expect(waiting).toBeHidden()
})

test('a remove card and its line in the conversation name every path', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  await page.goto(`${alice.url}&assistant=1`)
  await planted.connected()
  planted.raise(removeCard)

  const assistant = page.locator('#assistant')
  const waiting = assistant.getByRole('group', { name: `Approve this action? ${removeCard.summary}` })
  const input = waiting.getByRole('region', { name: /^Files it removes/ })
  for (const path of removed) await expect(input).toContainText(path)
  await expect(waiting).toContainText(`Cannot be undone: ${removeCard.daily.lost}`)
  await expect(assistant.getByRole('group', { name: `Removing ${removed.join(', ')} in session ${runID}. Waiting for your approval` })).toBeVisible()

  await waiting.getByRole('button', { name: 'Decline' }).click()
  await expect.poll(() => planted.confirmed).toEqual([{ confirmation_id: removeCard.id, approve: false }])
  planted.end(removeCard, 'declined')
  await expect(assistant.getByRole('group', { name: `Remove ${removed.join(', ')} in session ${runID}. You declined` })).toBeVisible()
})

test('a waiting card taller than its room shows a fade above its buttons until it is scrolled to its end', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  await page.goto(`${alice.url}&assistant=1`)
  await planted.connected()
  const files = Array.from({ length: 40 }, (_, i) => `web/src/export/legacy-${i}.ts`)
  const tall: Card = {
    ...removeCard,
    id: 'card-remove-many',
    input: { ...removeCard.input, paths: files },
    summary: `Remove 40 files: ${label}`,
    daily: { ...removeCard.daily, title: 'Remove 40 files', confirm: 'Remove 40 files', body: { kind: 'text', label: 'Files it removes', text: files.map((p) => `${p}, 812 bytes`).join('\n') } },
  }
  planted.raise(tall)

  const dock = page.locator('#assistant [data-slot="card-dock"]')
  const footer = dock.locator('[data-slot="request-footer"]')
  const fade = () => footer.evaluate((bar) => getComputedStyle(bar, '::before').display)
  await expect(footer.getByRole('button', { name: 'Remove 40 files' })).toBeVisible()
  await expect.poll(fade).toBe('block')
  await dock.evaluate((box) => box.scrollTo(0, box.scrollHeight))
  await expect.poll(fade).toBe('none')
})

test('a long conversation stays on its newest row as a card docks and is declined, and no card covers another', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  await page.goto(`${alice.url}&assistant=1`)
  await planted.connected()
  const assistant = page.locator('#assistant')
  const log = assistant.getByRole('log', { name: 'Assistant conversation' })
  for (let i = 1; i <= 8; i++) {
    const card: Card = { ...editCard, id: `card-edit-${i}`, summary: `${editCard.summary} (${i})` }
    planted.raise(card, `Fix the redirect, take ${i}.`)
    const waiting = assistant.getByRole('group', { name: `Approve this action? ${card.summary}` })
    await waiting.getByRole('button', { name: 'Save edit' }).click()
    await expect.poll(() => planted.confirmed.length).toBe(i)
    planted.end(card, 'succeeded', undefined, `Saved take ${i}; the redirect test passes.`)
    await expect(waiting).toBeHidden()
  }
  await expect(log.getByText('Saved take 8; the redirect test passes.')).toBeInViewport()

  planted.raise(removeCard, 'Remove the legacy export files.')
  const docked = assistant.getByRole('group', { name: `Approve this action? ${removeCard.summary}` })
  const row = log.getByRole('group', { name: `Removing ${removed.join(', ')} in session ${runID}. Waiting for your approval` })
  await expect(docked).toBeVisible()
  await expect(row).toBeInViewport()
  const shown = (await log.boundingBox())!
  const card = (await docked.boundingBox())!
  expect(shown.y + shown.height).toBeLessThanOrEqual(card.y)
  const rowBox = (await row.boundingBox())!
  expect(rowBox.y + rowBox.height).toBeLessThanOrEqual(shown.y + shown.height + 1)

  await docked.getByRole('button', { name: 'Decline' }).click()
  planted.end(removeCard, 'declined', undefined, 'Kept the legacy export files.')
  await expect(docked).toBeHidden()
  await expect(log.getByText('Kept the legacy export files.')).toBeInViewport()
})

test('Ask again on an expired card asks in one tap, leaves a typed draft alone and stays off after a reload', async ({ page, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(page)
  await page.goto(`${alice.url}&assistant=1`)
  await planted.connected()
  planted.raise(editCard)
  const assistant = page.locator('#assistant')
  await expect(assistant.getByRole('group', { name: `Approve this action? ${editCard.summary}` })).toBeVisible()
  planted.end(editCard, 'expired')

  const ended = assistant.getByRole('group', { name: editCard.daily.title, exact: true })
  await expect(ended).toContainText('Expired. No answer in 10 minutes.')
  await expect(ended).toContainText('Nothing ran.')
  const composer = assistant.getByRole('textbox', { name: 'Message the assistant' })
  await composer.fill('my own words')
  const ask = ended.getByRole('button', { name: 'Ask again' })
  await ask.click()
  const prompt = `Ask again: ${editCard.daily.title}`
  await expect(assistant.getByRole('log', { name: 'Assistant conversation' }).getByText(prompt, { exact: true })).toBeVisible()
  await expect(ask).toBeDisabled()
  expect(planted.prompts).toEqual([prompt])
  await expect(composer).toHaveValue('my own words')

  await expect(ended.getByText(/^Asked again at \d{1,2}:\d{2}/)).toBeVisible()

  await page.reload()
  await expect(ended).toContainText('Expired. No answer in 10 minutes.')
  await expect(ended.getByRole('button', { name: 'Dismiss' })).toBeEnabled()
  await expect(ask).toBeDisabled()
  await expect(ended.getByText(/^Asked again at \d{1,2}:\d{2}/)).toBeVisible()
  expect(planted.prompts).toEqual([prompt])
})

test('Ask again on one client turns it off on the member\'s other client at once, and a failed send leaves both on', async ({ page, context, cloudfield }) => {
  const { alice } = await shop(cloudfield)
  const planted = await plantDaily(context)
  const other = await context.newPage()
  await page.goto(`${alice.url}&assistant=1`)
  await other.goto(`${alice.url}&assistant=1`)
  await planted.connected(2)
  planted.raise(editCard)
  planted.end(editCard, 'expired')
  const card = (client: typeof page) => client.locator('#assistant').getByRole('group', { name: editCard.daily.title, exact: true })
  for (const client of [page, other]) await expect(card(client)).toContainText('Expired. No answer in 10 minutes.')

  planted.failNextPrompt()
  const ask = card(page).getByRole('button', { name: 'Ask again' })
  await reachable(ask)
  await ask.click()
  await expect(page.locator('#assistant').getByText('assistant.prompt: the assistant is not running')).toBeVisible()
  for (const client of [page, other]) {
    await expect(card(client).getByRole('button', { name: 'Ask again' })).toBeEnabled()
    await expect(card(client).getByText(/^Asked again at/)).toHaveCount(0)
  }
  expect(planted.prompts).toEqual([])

  await reachable(ask)
  await ask.click()
  for (const client of [page, other]) {
    await expect(card(client).getByRole('button', { name: 'Ask again' })).toBeDisabled()
    await expect(card(client).getByText(/^Asked again at \d{1,2}:\d{2}/)).toBeVisible()
  }
  expect(planted.prompts).toEqual([`Ask again: ${editCard.daily.title}`])
})
