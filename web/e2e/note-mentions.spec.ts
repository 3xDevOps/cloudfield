// One member mentions another in a session's note by typing @; the other finds
// it in Needs you, is brought to the note and has seen it, also when the note
// is older than the first page of the session's messages.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { sharedSession } from './note-mentions'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('a mention in a note brings the teammate to it', async ({ page, browser, cloudfield }) => {
  const { alice, bob, run, post } = await sharedSession(cloudfield)
  const bobContext = await browser.newContext()
  const bobPage = await bobContext.newPage()
  try {
    await bobPage.goto(bob.url)
    const waiting = bobPage.getByRole('list', { name: 'Mentions' })
    await expect(bobPage.getByRole('button', { name: /Move the totals to cents/ }).first()).toBeVisible()
    await expect(waiting).toBeHidden()

    await page.goto(`${alice.url}&run=${run.id}`)
    const toggle = page.getByRole('group', { name: 'Panels' }).getByRole('button', { name: 'Details', exact: true })
    if ((await toggle.getAttribute('aria-pressed')) !== 'true') await toggle.click()
    const box = page.getByRole('combobox', { name: 'Add a note' })
    await box.click()
    await page.keyboard.type('@bo')
    await expect(page.getByRole('option', { name: 'Bob Tran' })).toBeVisible()
    await page.keyboard.press('Enter')
    await expect(box).toHaveValue('@Bob Tran ')
    await page.keyboard.type('can you check the totals?')
    await page.keyboard.press('Enter')
    await expect(page.locator('[data-slot=note]').filter({ hasText: '@Bob Tran can you check the totals?' })).toBeVisible()

    const landed = async (text: string) => {
      const note = bobPage.locator('[data-slot=note]').filter({ hasText: text })
      await expect(note).toBeFocused()
      await expect(note).toBeInViewport({ ratio: 1 })
      await expect(waiting).toBeHidden()
      expect(new URL(bobPage.url()).searchParams.has('message')).toBe(false)
    }
    await waiting.getByRole('button', { name: /mentioned you in Move the totals to cents/ }).click()
    await landed('@Bob Tran can you check the totals?')
    await bobPage.goto(`${bob.url}&page=needs-you`)
    await expect(bobPage.getByRole('heading', { name: 'Needs you', level: 1 })).toBeVisible()
    await expect(bobPage.getByRole('button', { name: /Move the totals to cents/ }).first()).toBeVisible()
    await expect(bobPage.getByText('mentioned you')).toHaveCount(0)

    await post('this one is old', true)
    for (let n = 1; n <= 120; n++) await post(`later note ${n}`)
    await bobPage.reload()
    await bobPage.getByRole('group', { name: /mentioned you/ }).getByRole('button', { name: 'Open', exact: true }).click()
    await landed('@Bob Tran this one is old')
  } finally {
    await bobContext.close()
  }
})
