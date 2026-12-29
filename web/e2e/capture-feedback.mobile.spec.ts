// A phone pins notes on a capture retained in a session's evidence and
// sends them to the session as one message.

import { expectNotes, openAnnotate, placePin, retainedCapture } from './capture-feedback'
import { dailyOptions } from './daily-cards'
import { dockerReachable } from './harness/server'
import { expect, test } from './mobile'

test.skip(!dockerReachable(), 'a session and its capture need a reachable Docker daemon')
test.setTimeout(5 * 60 * 1000)
// Notes on a capture are part of the server option assistant-actions; the
// narrowest phone the dashboard supports.
test.use({ serverOptions: dailyOptions, viewport: { width: 390, height: 844 } })

test('a phone taps two pins on a retained capture and sends them to the session', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const capture = await retainedCapture(alice, cloudfield)
  const notes = await openAnnotate(page, alice, capture.runID, (target) => target.tap())
  await expect(notes.getByText('Tap the picture to place a pin.')).toBeVisible()

  const tap = (target: Parameters<typeof placePin>[0], position: { x: number; y: number }) => target.tap({ position })
  const first = await placePin(notes, tap, { x: 0.3, y: 0.3 }, capture)
  await expect(notes.getByLabel('Pin 1', { exact: true })).toBeFocused()
  await notes.getByLabel('Pin 1', { exact: true }).fill('The prompt is cut off.')
  await notes.getByRole('button', { name: 'Done' }).first().tap()
  const second = await placePin(notes, tap, { x: 0.6, y: 0.6 }, capture)
  await notes.getByLabel('Pin 2', { exact: true }).fill('This line wraps too early.')

  // Zoomed past fit, a swipe pans the picture and places no pin; only a pin stops the pan.
  await notes.getByRole('button', { name: 'Zoom in' }).tap()
  const picture = notes.getByTestId('annotate-picture')
  const area = picture.locator('..')
  expect(await picture.evaluate((node) => getComputedStyle(node).touchAction)).not.toBe('none')
  expect(await notes.getByRole('button', { name: /^Pin 1/ }).evaluate((node) => getComputedStyle(node).touchAction)).toBe('none')
  const box = (await area.boundingBox())!
  const cdp = await page.context().newCDPSession(page)
  const y = box.y + box.height / 2
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: box.x + box.width - 20, y }] })
  for (let step = 1; step <= 10; step++) {
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: box.x + box.width - 20 - step * 25, y }] })
  }
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
  await expect.poll(() => area.evaluate((node) => node.scrollLeft)).toBeGreaterThan(0)
  await expect(notes.getByLabel('Pin 3', { exact: true })).toHaveCount(0)
  await notes.getByRole('button', { name: 'Fit' }).tap()

  const send = notes.getByRole('button', { name: 'Send to session' })
  await expect(send).toBeInViewport()
  await send.tap()
  await expect(notes.getByRole('status')).toContainText(/^(Sent to|Queued for) capture notes acceptance/)
  await expectNotes(alice, capture, [{ ...first, note: 'The prompt is cut off.' }, { ...second, note: 'This line wraps too early.' }])
})
