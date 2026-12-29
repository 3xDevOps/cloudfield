// On a phone: a mention opens the session's Details sheet at the note, and the
// list of people to mention stays on screen over the keyboard.

import { dockerReachable } from './harness/server'
import { expect, shrinkToKeyboardHeight, test } from './mobile'
import { sharedSession } from './note-mentions'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('a phone opens a mention at its note and answers it with another', async ({ page, cloudfield }) => {
  const { bob, post } = await sharedSession(cloudfield)
  for (let n = 1; n <= 12; n++) await post(`earlier note ${n}`)
  await post('can you check the totals?', true)
  for (let n = 1; n <= 12; n++) await post(`later note ${n}`)
  await page.goto(`${bob.url}&page=needs-you`)
  await page.getByRole('group', { name: /mentioned you/ }).getByRole('button', { name: 'Open', exact: true }).tap()
  const details = page.getByRole('dialog', { name: 'Session details' })
  const note = details.locator('[data-slot=note]').filter({ hasText: '@Bob Tran can you check the totals?' })
  await expect(note).toBeFocused()
  await expect(note).toBeInViewport({ ratio: 1 })

  const box = details.getByRole('combobox', { name: 'Add a note' })
  await box.tap()
  await shrinkToKeyboardHeight(page)
  await page.keyboard.type('@')
  const person = page.getByRole('option')
  await expect(person).toBeInViewport({ ratio: 1 })
  await person.tap()
  await expect(box).toBeFocused()
  await page.keyboard.type('done')
  await page.keyboard.press('Enter')
  await expect(box).toHaveValue('')
  await expect(details.locator('[data-slot=note]').filter({ hasText: /@.+ done$/ })).toBeVisible()
})
