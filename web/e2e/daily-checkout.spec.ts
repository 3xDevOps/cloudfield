// Checkout cards: an edit shows its whole diff, sized, and its outcome once
// approved; a remove names every path it deletes, on the card and in the
// Assistant's line for the call. The cards are planted (daily-cards.ts) in
// the shapes internal/sshd/daily_checkout.go writes.

import { type Card, dailyOptions, plantDaily, shop } from './daily-cards'
import { expect, test } from './fixtures'

test.use({ serverOptions: dailyOptions, viewport: { width: 1440, height: 900 }, colorScheme: 'dark' })

const runID = 'run-login-redirect'
const label = 'Limit the login redirect to same-origin paths'

const diff = [
  '--- a/web/src/auth/redirect.ts',
  '+++ b/web/src/auth/redirect.ts',
  '@@ -1,9 +1,13 @@',
  ' export function nextPath(next: string | null): string {',
  '-  if (!next) return \'/\'',
  '-  return next',
  '+  if (!next || !next.startsWith(\'/\') || next.startsWith(\'//\')) return \'/\'',
  '+  const url = new URL(next, window.location.origin)',
  '+  if (url.origin !== window.location.origin) return \'/\'',
  '+  if (url.pathname === \'/login\') return \'/\'',
  '+  return url.pathname + url.search + url.hash',
  ' }',
  ' ',
  ' export function loginURL(next: string): string {',
  '   return `/login?next=${encodeURIComponent(next)}`',
  ' }',
  ' ',
].join('\n')

const editCard: Card = {
  id: 'card-edit',
  method: 'daily.checkout.change',
  tool: 'aether_checkout_change',
  input: { action: 'write', run_id: runID, path: 'web/src/auth/redirect.ts' },
  summary: `Edit web/src/auth/redirect.ts: ${label}`,
  reason: 'The redirect test fails on an absolute URL; this keeps next to same-origin paths.',
  daily: {
    title: 'Edit web/src/auth/redirect.ts',
    target: { kind: 'run', id: runID, label },
    lines: [{ label: 'Session', value: 'yours' }, { label: 'File', value: 'web/src/auth/redirect.ts' }],
    body: { kind: 'diff', label: 'Diff', text: diff },
    facts: [{ name: 'file_sha256', label: 'SHA-256 of web/src/auth/redirect.ts', value: 'b4c1e0f6a2d9c7e3815f0a4b6d2e9c1f7a3b5d8e0c2f4a6b8d0e2f4a6c8e0b2d' }],
    confirm: 'Save edit',
  },
}

const removed = ['docs/old-export.md', 'scripts/export-legacy.sh', 'web/src/export/legacy.ts']

const removeCard: Card = {
  id: 'card-remove',
  method: 'daily.checkout.change',
  tool: 'aether_checkout_change',
  input: { action: 'remove', run_id: runID, paths: removed },
  summary: `Remove 3 files: ${label}`,
  daily: {
    title: 'Remove 3 files',
    target: { kind: 'run', id: runID, label },
    lines: [{ label: 'Session', value: 'yours' }],
    body: { kind: 'text', label: 'Files removed', text: removed.map((p, i) => `${p}, ${[812, 1430, 2266][i]} bytes`).join('\n') },
    facts: [{ name: 'files_sha256', label: 'SHA-256 of the listed files', value: '0d6e8f1a3c5b7d9e2f4a6c8e0b2d4f6a8c0e2b4d6f8a0c2e4b6d8f0a2c4e6b8d' }],
    confirm: 'Remove 3 files',
    lost: "The files are deleted from the session's checkout, with any change not committed.",
  },
}

test('an edit card shows its whole diff, and once approved shows that it was done', async ({ page, aether }) => {
  const { alice } = await shop(aether)
  const planted = await plantDaily(page)
  await page.goto(`${alice.url}&assistant=1`)
  await planted.connected()
  planted.raise(editCard)

  const assistant = page.locator('#assistant')
  const waiting = assistant.getByRole('group', { name: `Approve this action? ${editCard.summary}` })
  const input = waiting.getByRole('region', { name: /^Diff/ })
  const lines = diff.split('\n')
  await expect(input).toContainText(`+5 −2 · ${lines.length} lines · ${Buffer.byteLength(diff)} B · whole`)
  await expect(input.locator('[data-slot="daily-input"] code')).toHaveCount(lines.length)
  await expect(input.locator('[data-slot="daily-input"]')).toContainText('return url.pathname + url.search + url.hash')
  await expect(waiting).toContainText('SHA-256 of web/src/auth/redirect.ts')

  await waiting.getByRole('button', { name: 'Save edit' }).click()
  await expect.poll(() => planted.confirmed).toEqual([{ confirmation_id: editCard.id, approve: true, daily_digest: `digest-${editCard.id}` }])
  planted.end(editCard, 'succeeded')
  const done = assistant.getByRole('group', { name: editCard.daily.title, exact: true })
  await expect(done).toContainText(/Done · \S/)
  await expect(done.getByRole('region', { name: /^Diff/ })).toContainText('return url.pathname + url.search + url.hash')
  await expect(waiting).toBeHidden()
})

test('a remove card and its line in the conversation name every path', async ({ page, aether }) => {
  const { alice } = await shop(aether)
  const planted = await plantDaily(page)
  await page.goto(`${alice.url}&assistant=1`)
  await planted.connected()
  planted.raise(removeCard)

  const assistant = page.locator('#assistant')
  const waiting = assistant.getByRole('group', { name: `Approve this action? ${removeCard.summary}` })
  const input = waiting.getByRole('region', { name: /^Files removed/ })
  for (const path of removed) await expect(input).toContainText(path)
  await expect(waiting).toContainText(`Cannot be undone: ${removeCard.daily.lost}`)
  await expect(assistant.getByRole('group', { name: `Removing ${removed.join(', ')} in session ${runID}. Waiting for your approval` })).toBeVisible()

  await waiting.getByRole('button', { name: 'Decline' }).click()
  await expect.poll(() => planted.confirmed).toEqual([{ confirmation_id: removeCard.id, approve: false }])
  planted.end(removeCard, 'declined')
  await expect(assistant.getByRole('group', { name: `Remove ${removed.join(', ')} in session ${runID}. You declined` })).toBeVisible()
})
