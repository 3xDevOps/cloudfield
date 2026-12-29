// A person pins notes on a capture retained in a session's evidence and
// sends them to the session as one message, at desktop width.

import { expectNotes, openAnnotate, placePin, retainedCapture, task } from './capture-feedback'
import { dailyOptions } from './daily-cards'
import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'

test.skip(!dockerReachable(), 'a session and its capture need a reachable Docker daemon')
test.setTimeout(5 * 60 * 1000)
// Notes on a capture are part of the server option assistant-actions.
test.use({ serverOptions: dailyOptions })

test('two pins and a note on a retained capture reach the session as one message from the person', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const capture = await retainedCapture(alice, cloudfield)
  await page.setViewportSize({ width: 1280, height: 800 })
  const notes = await openAnnotate(page, alice, capture.runID, (target) => target.click())
  await expect(notes.getByText('Click the picture to place a pin.')).toBeVisible()

  const click = (target: Parameters<typeof placePin>[0], position: { x: number; y: number }) => target.click({ position })
  const first = await placePin(notes, click, { x: 0.25, y: 0.25 }, capture)
  await notes.getByLabel('Pin 1', { exact: true }).fill('The prompt is cut off.')
  const second = await placePin(notes, click, { x: 0.75, y: 0.5 }, capture)
  await notes.getByLabel('Pin 2', { exact: true }).fill('This line wraps too early.')
  await notes.getByLabel('Note for the session').fill('Both in the notes terminal.')
  await expect(notes.getByRole('button', { name: 'Pin 2: This line wraps too early.' })).toBeVisible()

  await notes.getByRole('button', { name: 'Send to session' }).click()
  // The mock agent may be mid-turn, which queues the message.
  await expect(notes.getByRole('status')).toContainText(new RegExp(`^(Sent to|Queued for) ${task}`))
  await expectNotes(alice, capture, [{ ...first, note: 'The prompt is cut off.' }, { ...second, note: 'This line wraps too early.' }], 'Both in the notes terminal.')

  await notes.getByRole('button', { name: 'Open session' }).click()
  await expect(notes).toBeHidden()
  await expect(page.getByRole('dialog', { name: 'Captures', exact: true })).toBeHidden()
})
