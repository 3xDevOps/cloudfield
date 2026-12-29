// One member mentions another in a message to an agent that is still working:
// the message waits in the queue, the teammate is told at once and is brought
// to it in Chat. So is one far above what a session first reads of its log.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { sharedSession } from './note-mentions'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('a mention in a message to the agent brings the teammate to it', async ({ page, browser, cloudfield }) => {
  const { alice, bob, run, tell } = await sharedSession(cloudfield, true)
  const bobContext = await browser.newContext()
  const bobPage = await bobContext.newPage()
  try {
    await bobPage.goto(bob.url)
    const waiting = bobPage.getByRole('list', { name: 'Mentions' })
    await page.goto(`${alice.url}&run=${run.id}`)
    const chat = page.getByRole('log', { name: 'Chat' })
    await expect(chat.getByText('nothing to report')).toBeVisible({ timeout: 60_000 })
    const box = page.getByRole('combobox', { name: 'Message the agent' })
    const interrupt = page.getByRole('button', { name: 'Interrupt the agent' })
    await box.fill('wait')
    await box.press('Enter')
    await expect(interrupt).toBeVisible()
    await expect(box).toHaveValue('')

    await box.click()
    await page.keyboard.type('@')
    await expect(page.getByRole('group', { name: 'Files' }).getByRole('option').first()).toBeVisible()
    await expect(page.getByRole('option').first()).toHaveAccessibleName(/Bob Tran/)
    await page.keyboard.type('bo')
    await page.keyboard.press('Enter')
    await expect(box).toHaveValue('@Bob Tran ')
    await page.keyboard.type('can you check the totals?')
    await box.press('ControlOrMeta+Shift+Enter')
    await expect(box).toHaveValue('')
    await expect(chat.getByRole('article').filter({ hasText: '@Bob Tran can you check the totals?' })).toContainText('Queued for the agent')

    const landed = async (text: string) => {
      const row = bobPage.getByRole('log', { name: 'Chat' }).getByRole('article').filter({ hasText: text })
      await expect(row).toBeFocused()
      await expect(row).toBeInViewport({ ratio: 1 })
      await expect(waiting).toBeHidden()
      expect(new URL(bobPage.url()).searchParams.has('message')).toBe(false)
    }
    await waiting.getByRole('button', { name: /mentioned you in Move the totals to cents/ }).click()
    await landed('@Bob Tran can you check the totals?')
    const reply = bobPage.getByRole('combobox', { name: 'Message the agent' })
    await reply.fill('On it')
    await reply.press('Enter')
    const answer = bobPage.getByRole('log', { name: 'Chat' }).getByRole('article').filter({ hasText: 'On it' })
    await expect(answer).toBeVisible()
    const clear = async () => (await bobPage.locator('[data-slot=composer]').boundingBox())!.y - (await answer.getByText('On it').boundingBox())!.y
    await expect.poll(clear, 'the reply shows above the message box').toBeGreaterThan(20)
    await bobPage.reload()
    await expect(bobPage.getByRole('button', { name: /Move the totals to cents/ }).first()).toBeVisible()
    await expect(bobPage.getByText('mentioned you')).toHaveCount(0)

    await interrupt.click()
    await expect(interrupt).toBeHidden()
    await tell('this one is old', true)
    // It runs more commands than a session first reads of its log.
    await tell('background subagents')
    await expect(chat.getByText('The subagents are working.')).toBeVisible({ timeout: 60_000 })
    await bobPage.goto(`${bob.url}&page=needs-you`)
    await bobPage.getByRole('group', { name: /mentioned you/ }).getByRole('button', { name: 'Open', exact: true }).click()
    await landed('@Bob Tran this one is old')
  } finally {
    await bobContext.close()
  }
})
