// A phone pins notes on a capture retained in a session's evidence and
// sends them to the session as one message.

import { expectNotes, openAnnotate, placePin, retainedCapture } from './capture-feedback'
import { dailyOptions } from './daily-cards'
import { dockerReachable } from './harness/server'
import { expect, test } from './mobile'

test.skip(!dockerReachable(), 'a session and its capture need a reachable Docker daemon')
test.setTimeout(5 * 60 * 1000)
// Notes on a capture are part of the server option assistant-actions.
test.use({ serverOptions: dailyOptions })

test('a phone taps two pins on a retained capture and sends them to the session', async ({ page, aether }) => {
  const alice = await aether.member('alice')
  const capture = await retainedCapture(alice, aether)
  const notes = await openAnnotate(page, alice, capture.runID, (target) => target.tap())
  await expect(notes.getByText('Tap the picture to place a pin.')).toBeVisible()

  const tap = (target: Parameters<typeof placePin>[0], position: { x: number; y: number }) => target.tap({ position })
  const first = await placePin(notes, tap, { x: 0.3, y: 0.3 }, capture)
  await expect(notes.getByLabel('Pin 1', { exact: true })).toBeFocused()
  await notes.getByLabel('Pin 1', { exact: true }).fill('The prompt is cut off.')
  await notes.getByRole('button', { name: 'Done' }).first().tap()
  const second = await placePin(notes, tap, { x: 0.6, y: 0.6 }, capture)
  await notes.getByLabel('Pin 2', { exact: true }).fill('This line wraps too early.')

  const send = notes.getByRole('button', { name: 'Send to session' })
  await expect(send).toBeInViewport()
  await send.tap()
  await expect(notes.getByRole('status')).toContainText(/^(Sent to|Queued for) capture notes acceptance/)
  await expectNotes(alice, capture, [{ ...first, note: 'The prompt is cut off.' }, { ...second, note: 'This line wraps too early.' }])
})
