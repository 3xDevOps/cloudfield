// On a phone: a mention in a message to the agent opens Chat at the message,
// also when it is far above what the session first reads of its log.

import { dockerReachable } from './harness/server'
import { expect, test } from './mobile'
import { sharedSession } from './note-mentions'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('a phone opens a mention at its message in Chat', async ({ page, cloudfield }) => {
  const { bob, run, tell } = await sharedSession(cloudfield, true)
  const chat = page.getByRole('log', { name: 'Chat' })
  await page.goto(`${bob.url}&run=${run.id}`)
  await expect(chat.getByText('nothing to report')).toBeVisible({ timeout: 60_000 })
  await tell('can you check the totals?', true)
  await tell('background subagents')
  await expect(chat.getByText('The subagents are working.')).toBeVisible({ timeout: 60_000 })

  await page.goto(`${bob.url}&page=needs-you`)
  await page.getByRole('group', { name: /mentioned you/ }).getByRole('button', { name: 'Open', exact: true }).tap()
  const row = chat.getByRole('article').filter({ hasText: '@Bob Tran can you check the totals?' })
  await expect(row).toBeFocused()
  await expect(row).toBeInViewport({ ratio: 1 })
  await page.goto(`${bob.url}&page=needs-you`)
  await expect(page.getByRole('heading', { name: 'Needs you', level: 1 })).toBeVisible()
  await expect(page.getByText('mentioned you')).toHaveCount(0)
})
