import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Annotate, pixelAt } from '@/components/focus/annotate'
import type * as apiModule from '@/lib/api'
import { api, ApiError } from '@/lib/api'
import type { DevArtifact } from '@/lib/types'
import { fakeApi, roomMessage } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

const capture = { id: 'capture-1', run_id: 'run-1', source: 'browser', content_type: 'image/png', width: 1280, height: 960, bytes: 3 } as DevArtifact
const box = { left: 0, top: 0, width: 640, height: 480, right: 640, bottom: 480, x: 0, y: 0, toJSON: () => ({}) }

beforeEach(() => {
  vi.mocked(api.devArtifactDownload).mockResolvedValue(new Blob(['png']))
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:capture'), revokeObjectURL: vi.fn() }))
  vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue(box as DOMRect)
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

/** A tap or click that does not move, as a pin is placed. */
function tap(target: Element, clientX: number, clientY: number) {
  fireEvent.pointerDown(target, { button: 0, clientX, clientY })
  fireEvent.pointerUp(target, { button: 0, clientX, clientY })
}

function open(client = fakeApi()) {
  const onOpenSession = vi.fn()
  render(<Annotate runID="run-1" packetID="packet-1" capture={capture} session="Fix login" open onOpenChange={() => {}} onOpenSession={onOpenSession} client={client} />)
  return { client, onOpenSession }
}

test('a point maps to the capture pixel under it at every zoom', () => {
  for (const scale of [0.25, 0.5, 1, 1.5, 2, 3]) {
    const drawn = { left: 30, top: 70, width: 1280 * scale, height: 960 * scale }
    for (const [x, y] of [[0, 0], [200, 100], [1279, 959]]) {
      expect(pixelAt(drawn.left + (x + 0.5) * scale, drawn.top + (y + 0.5) * scale, drawn, 1280, 960)).toEqual({ x, y })
    }
    expect(pixelAt(drawn.left + drawn.width, drawn.top + drawn.height, drawn, 1280, 960)).toEqual({ x: 1279, y: 959 })
  }
})

test('a click places a numbered pin at the capture pixel, and Send to session sends its note', async () => {
  const user = userEvent.setup()
  const client = fakeApi()
  vi.mocked(client.runCaptureFeedback).mockResolvedValueOnce({ receipt: 'sent', message: roomMessage({ kind: 'steer_request', state: 'sent' }) })
  const { onOpenSession } = open(client)
  tap(await screen.findByAltText('The capture'), 100, 50)
  await user.type(screen.getByLabelText('Pin 1'), 'The logo is cut off.')
  await user.type(screen.getByLabelText('Note for the session'), 'On the login page.')
  const pin = screen.getByRole('button', { name: 'Pin 1: The logo is cut off.' })
  pin.focus()
  await user.keyboard('{Shift>}{ArrowRight}{/Shift}{ArrowDown}')
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  expect(client.runCaptureFeedback).toHaveBeenCalledWith(expect.objectContaining({
    run_id: 'run-1', evidence_packet_id: 'packet-1', artifact_id: 'capture-1',
    pins: [{ x: 210, y: 101, note: 'The logo is cut off.' }], note: 'On the login page.',
  }))
  expect((await screen.findByRole('status')).textContent).toContain('Sent to Fix login')
  await user.click(screen.getByRole('button', { name: 'Open session' }))
  expect(onOpenSession).toHaveBeenCalled()
})

test('notes that reached the session end in the footer with Open session and Close, read-only, without Send', async () => {
  const user = userEvent.setup()
  const client = fakeApi()
  vi.mocked(client.runCaptureFeedback).mockResolvedValueOnce({ receipt: 'sent', message: roomMessage({ kind: 'steer_request', state: 'sent' }) })
  const onOpenChange = vi.fn()
  render(<Annotate runID="run-1" packetID="packet-1" capture={capture} session="Fix login" open onOpenChange={onOpenChange} onOpenSession={() => {}} client={client} />)
  const picture = await screen.findByAltText('The capture')
  tap(picture, 10, 10)
  await user.type(screen.getByLabelText('Pin 1'), 'here')
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  const footer = (await screen.findByRole('status')).closest('[data-slot="annotate-footer"]') as HTMLElement
  expect(footer).not.toBeNull()
  expect(within(footer).getByRole('status').textContent).toBe('Sent to Fix login')
  expect(within(footer).getAllByRole('button').map((b) => b.textContent)).toEqual(['Open session', 'Close'])
  expect(screen.queryByRole('button', { name: 'Send to session' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Cancel' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Remove' })).toBeNull()
  expect((screen.getByRole('button', { name: 'Add pin' }) as HTMLButtonElement).disabled).toBe(true)
  for (const label of ['Pin 1', 'Note for the session']) expect((screen.getByLabelText(label) as HTMLTextAreaElement).readOnly).toBe(true)
  tap(picture, 40, 40)
  expect(screen.queryByLabelText('Pin 2')).toBeNull()
  // Nothing is editable, so nothing stays marked, whatever takes the focus.
  act(() => screen.getByRole('button', { name: /^Pin 1/ }).focus())
  fireEvent.pointerDown(screen.getByRole('button', { name: /^Pin 1/ }), { button: 0 })
  expect(document.querySelectorAll('[data-active]')).toHaveLength(0)
  await user.click(within(footer).getByRole('button', { name: 'Close' }))
  expect(onOpenChange).toHaveBeenCalledWith(false)
})

test('on a phone, read-only rows show no Done, and the footer keeps its status on a line and both buttons on one row', async () => {
  atViewport(390, { pointer: 'coarse', height: 844 })
  const user = userEvent.setup()
  const client = fakeApi()
  vi.mocked(client.runCaptureFeedback).mockResolvedValueOnce({ receipt: 'sent', message: roomMessage({ kind: 'steer_request', state: 'sent' }) })
  open(client)
  tap(await screen.findByAltText('The capture'), 10, 10)
  await user.type(screen.getByLabelText('Pin 1'), 'here')
  expect(screen.getByRole('button', { name: 'Done' })).toBeTruthy()
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  const status = await screen.findByRole('status')
  expect(screen.queryByRole('button', { name: 'Done' })).toBeNull()
  const open_ = screen.getByRole('button', { name: 'Open session' })
  const close = within(status.closest('[data-slot="annotate-footer"]') as HTMLElement).getByRole('button', { name: 'Close' })
  expect(open_.parentElement).toBe(close.parentElement)
  expect(open_.parentElement!.contains(status)).toBe(false)
  expect(open_.parentElement!.className).not.toContain('flex-wrap')
})

test('a refusal shows as returned and keeps the pins; Remove and Delete take a pin off', async () => {
  const user = userEvent.setup()
  const client = fakeApi()
  const refusal = 'run.capture.feedback: pin 1 is at 1280,0, outside the 1280x960 capture'
  vi.mocked(client.runCaptureFeedback).mockRejectedValueOnce(new ApiError(200, refusal, -32602))
  open(client)
  const picture = await screen.findByAltText('The capture')
  tap(picture, 10, 10)
  tap(picture, 20, 20)
  // The new pin's note takes focus after a frame; typing elsewhere waits for it.
  await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Pin 2')))
  await user.type(screen.getByLabelText('Pin 1'), 'here')
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  expect((await screen.findByRole('alert')).textContent).toBe(refusal)
  expect((screen.getByLabelText('Pin 1') as HTMLTextAreaElement).value).toBe('here')
  await user.click(screen.getAllByRole('button', { name: 'Remove' })[1])
  expect(screen.queryByLabelText('Pin 2')).toBeNull()
  screen.getByRole('button', { name: 'Pin 1: here' }).focus()
  await user.keyboard('{Delete}')
  await waitFor(() => expect(screen.queryByLabelText('Pin 1')).toBeNull())
})

test('the result says what reached the session: queued and uncertain are not sent, and not sent keeps the draft for a new try', async () => {
  const user = userEvent.setup()
  const client = fakeApi()
  vi.mocked(client.runCaptureFeedback)
    .mockResolvedValueOnce({ receipt: 'not_sent', message: roomMessage({ kind: 'steer_request', state: 'not_sent', failure: { code: 'agent_refused', message: 'the agent refused the prompt' } }) })
    .mockResolvedValueOnce({ message: roomMessage({ kind: 'steer_request', state: 'sent', agent_delivery: 'queued' }) })
  open(client)
  tap(await screen.findByAltText('The capture'), 10, 10)
  await user.type(screen.getByLabelText('Pin 1'), 'here')
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  expect((await screen.findByRole('alert')).textContent).toBe('Not sent: the agent refused the prompt')
  expect(screen.queryByText(/Sent to/)).toBeNull()
  expect((screen.getByLabelText('Pin 1') as HTMLTextAreaElement).value).toBe('here')
  const first = vi.mocked(client.runCaptureFeedback).mock.calls[0][0].idempotency_key
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  expect(vi.mocked(client.runCaptureFeedback).mock.calls[1][0].idempotency_key).not.toBe(first)
  expect((await screen.findByRole('status')).textContent).toContain('Queued for Fix login')
  expect(screen.queryByText(/Sent to/)).toBeNull()
  cleanup()

  const uncertain = fakeApi()
  vi.mocked(uncertain.runCaptureFeedback).mockResolvedValueOnce({ receipt: 'uncertain', message: roomMessage({ kind: 'steer_request', state: 'uncertain', failure: { code: 'write_uncertain', message: 'the terminal write failed part-way' } }) })
  open(uncertain)
  tap(await screen.findByAltText('The capture'), 10, 10)
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  expect((await screen.findByRole('status')).textContent).toContain('Delivery uncertain: the terminal write failed part-way. Check Fix login before sending again.')
  expect(screen.queryByText(/Sent to/)).toBeNull()
})

test('while the notes send, nothing in them changes', async () => {
  const user = userEvent.setup()
  const client = fakeApi()
  let finish!: () => void
  vi.mocked(client.runCaptureFeedback).mockReturnValueOnce(new Promise((resolve) => {
    finish = () => resolve({ receipt: 'sent', message: roomMessage({ kind: 'steer_request', state: 'sent' }) })
  }))
  open(client)
  const picture = await screen.findByAltText('The capture')
  tap(picture, 10, 10)
  await user.type(screen.getByLabelText('Pin 1'), 'here')
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  tap(picture, 40, 40)
  expect(screen.queryByLabelText('Pin 2')).toBeNull()
  expect((screen.getByLabelText('Pin 1') as HTMLTextAreaElement).disabled).toBe(true)
  expect((screen.getByLabelText('Note for the session') as HTMLTextAreaElement).disabled).toBe(true)
  expect((screen.getByRole('button', { name: 'Remove' }) as HTMLButtonElement).disabled).toBe(true)
  screen.getByRole('button', { name: 'Pin 1: here' }).focus()
  await user.keyboard('{ArrowRight}{Delete}')
  expect(screen.getByRole('button', { name: 'Pin 1: here' })).toBeTruthy()
  finish()
  expect((await screen.findByRole('status')).textContent).toContain('Sent to Fix login')
  expect(vi.mocked(client.runCaptureFeedback).mock.calls[0][0].pins).toEqual([{ x: 20, y: 20, note: 'here' }])
})

test('only a tap that did not move places a pin, and only a pin stops the picture panning', async () => {
  open()
  const picture = await screen.findByAltText('The capture')
  fireEvent.pointerDown(picture, { button: 0, clientX: 10, clientY: 10 })
  fireEvent.pointerMove(picture, { button: 0, clientX: 60, clientY: 10 })
  fireEvent.pointerUp(picture, { button: 0, clientX: 60, clientY: 10 })
  fireEvent.pointerDown(picture, { button: 0, clientX: 10, clientY: 10 })
  fireEvent.pointerCancel(picture, { button: 0, clientX: 10, clientY: 10 })
  expect(screen.queryByLabelText('Pin 1')).toBeNull()
  tap(picture, 10, 10)
  expect(screen.getByLabelText('Pin 1')).toBeTruthy()
  expect(screen.getByTestId('annotate-picture').className).not.toContain('touch-none')
  expect(screen.getByRole('button', { name: /^Pin 1/ }).className).toContain('touch-none')
})

test('Add pin places a pin at the centre of what is in view and focuses it for the arrow keys', async () => {
  const user = userEvent.setup()
  const { client } = open()
  await screen.findByAltText('The capture')
  await user.click(screen.getByRole('button', { name: 'Add pin' }))
  const pin = screen.getByRole('button', { name: /^Pin 1/ })
  await waitFor(() => expect(document.activeElement).toBe(pin))
  await user.keyboard('{ArrowRight}')
  await user.type(screen.getByLabelText('Pin 1'), 'centre')
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  expect(vi.mocked(client.runCaptureFeedback).mock.calls[0][0].pins).toEqual([{ x: 641, y: 480, note: 'centre' }])
})

test('after an uncertain delivery the same notes keep their key and the warning, whatever edits came between', async () => {
  const user = userEvent.setup()
  const client = fakeApi()
  vi.mocked(client.runCaptureFeedback).mockResolvedValue({ receipt: 'uncertain', message: roomMessage({ kind: 'steer_request', state: 'uncertain', failure: { code: 'write_uncertain', message: 'the terminal write failed part-way' } }) })
  open(client)
  tap(await screen.findByAltText('The capture'), 0, 0)
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  const warning = 'Delivery uncertain: the terminal write failed part-way. Check Fix login before sending again.'
  expect((await screen.findByRole('status')).textContent).toContain(warning)
  screen.getByRole('button', { name: /^Pin 1/ }).focus()
  await user.keyboard('{ArrowLeft}')
  expect(screen.getByRole('status').textContent).toContain(warning)
  await user.type(screen.getByLabelText('Note for the session'), 'x')
  expect(screen.queryByRole('status')).toBeNull()
  await user.type(screen.getByLabelText('Note for the session'), '{Backspace}')
  expect(screen.getByRole('status').textContent).toContain(warning)
  expect((screen.getByRole('button', { name: 'Send to session' }) as HTMLButtonElement).disabled).toBe(true)
  await user.type(screen.getByLabelText('Note for the session'), 'x')
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  await user.type(screen.getByLabelText('Note for the session'), '{Backspace}')
  const keys = vi.mocked(client.runCaptureFeedback).mock.calls.map(([p]) => p.idempotency_key)
  expect(keys).toHaveLength(2)
  expect(keys[1]).not.toBe(keys[0])
  expect(screen.getByRole('status').textContent).toContain(warning)
})

test('a receipt of sent over a message reread as not sent or uncertain never reads as sent', async () => {
  const user = userEvent.setup()
  const client = fakeApi()
  vi.mocked(client.runCaptureFeedback)
    .mockResolvedValueOnce({ receipt: 'sent', message: roomMessage({ kind: 'steer_request', state: 'not_sent', failure: { code: 'agent_refused', message: 'the agent refused the prompt' } }) })
    .mockResolvedValueOnce({ receipt: 'sent', message: roomMessage({ kind: 'steer_request', state: 'uncertain', failure: { code: 'write_uncertain', message: 'the terminal write failed part-way' } }) })
  open(client)
  tap(await screen.findByAltText('The capture'), 10, 10)
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  expect((await screen.findByRole('alert')).textContent).toBe('Not sent: the agent refused the prompt')
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  expect((await screen.findByRole('status')).textContent).toContain('Delivery uncertain: the terminal write failed part-way. Check Fix login before sending again.')
  expect(screen.queryByText(/Sent/)).toBeNull()
})

test('Add pin lands at the centre of the part of the picture in view, at Fit and in a scrolled crop', async () => {
  const user = userEvent.setup()
  const client = fakeApi()
  const wide = { ...capture, width: 1280, height: 720 }
  const rect = (left: number, top: number, width: number, height: number) =>
    ({ left, top, width, height, right: left + width, bottom: top + height, x: left, y: top, toJSON: () => ({}) }) as DOMRect
  let drawn = rect(0, 0, 390, 219.375)
  vi.mocked(Element.prototype.getBoundingClientRect).mockImplementation(function (this: Element) {
    return (this as HTMLElement).dataset?.testid === 'annotate-picture' ? drawn : rect(0, 0, 390, 400)
  })
  render(<Annotate runID="run-1" packetID="packet-1" capture={wide} session="Fix login" open onOpenChange={() => {}} onOpenSession={() => {}} client={client} />)
  await screen.findByAltText('The capture')
  await user.click(screen.getByRole('button', { name: 'Add pin' }))
  drawn = rect(-500, -100, 1280, 720)
  await user.click(screen.getByRole('button', { name: 'Add pin' }))
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: /^Pin 2/ })))
  await user.type(screen.getByLabelText('Pin 1'), 'fit')
  await user.type(screen.getByLabelText('Pin 2'), 'crop')
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  expect(vi.mocked(client.runCaptureFeedback).mock.calls[0][0].pins).toEqual([{ x: 640, y: 360, note: 'fit' }, { x: 695, y: 300, note: 'crop' }])
})

test('Add pin over a pin at the centre places the new one beside it, inside what is in view', async () => {
  const user = userEvent.setup()
  const client = fakeApi()
  const wide = { ...capture, width: 1280, height: 720 }
  const rect = (left: number, top: number, width: number, height: number) =>
    ({ left, top, width, height, right: left + width, bottom: top + height, x: left, y: top, toJSON: () => ({}) }) as DOMRect
  const drawn = rect(0, 0, 390, 219.375)
  vi.mocked(Element.prototype.getBoundingClientRect).mockImplementation(function (this: Element) {
    return (this as HTMLElement).dataset?.testid === 'annotate-picture' ? drawn : rect(0, 0, 390, 400)
  })
  render(<Annotate runID="run-1" packetID="packet-1" capture={wide} session="Fix login" open onOpenChange={() => {}} onOpenSession={() => {}} client={client} />)
  await screen.findByAltText('The capture')
  for (let i = 0; i < 3; i++) await user.click(screen.getByRole('button', { name: 'Add pin' }))
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: /^Pin 3/ })))
  for (const i of [1, 2, 3]) await user.type(screen.getByLabelText(`Pin ${i}`), `p${i}`)
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  const pins = vi.mocked(client.runCaptureFeedback).mock.calls[0][0].pins
  expect(pins[0]).toEqual({ x: 640, y: 360, note: 'p1' })
  const scale = drawn.width / wide.width
  const onScreen = pins.map((p) => ({ x: p.x * scale, y: p.y * scale }))
  // A pin is 28 px across: each pair stays at least that far apart, and every pin inside the picture.
  for (const [i, a] of onScreen.entries()) {
    expect(a.x - 14).toBeGreaterThanOrEqual(0)
    expect(a.y - 14).toBeGreaterThanOrEqual(0)
    expect(a.x + 14).toBeLessThanOrEqual(drawn.width)
    expect(a.y + 14).toBeLessThanOrEqual(drawn.height)
    for (const b of onScreen.slice(i + 1)) expect(Math.hypot(a.x - b.x, a.y - b.y)).toBeGreaterThanOrEqual(28)
  }
})

test('at Fit on a wide capture, ten added pins sit apart on screen and inside the picture', async () => {
  const user = userEvent.setup()
  const client = fakeApi()
  const wide = { ...capture, width: 1920, height: 1080 }
  const rect = (left: number, top: number, width: number, height: number) =>
    ({ left, top, width, height, right: left + width, bottom: top + height, x: left, y: top, toJSON: () => ({}) }) as DOMRect
  const drawn = rect(0, 0, 1920 * 0.44, 1080 * 0.44)
  vi.mocked(Element.prototype.getBoundingClientRect).mockImplementation(function (this: Element) {
    return (this as HTMLElement).dataset?.testid === 'annotate-picture' ? drawn : rect(0, 0, 900, 500)
  })
  render(<Annotate runID="run-1" packetID="packet-1" capture={wide} session="Fix login" open onOpenChange={() => {}} onOpenSession={() => {}} client={client} />)
  await screen.findByAltText('The capture')
  for (let i = 0; i < 10; i++) await user.click(screen.getByRole('button', { name: 'Add pin' }))
  const onScreen = screen.getAllByRole('button', { name: /^Pin \d+/ }).map((pin) => ({ x: (parseFloat(pin.style.left) / 100) * drawn.width, y: (parseFloat(pin.style.top) / 100) * drawn.height }))
  expect(onScreen).toHaveLength(10)
  for (const [i, a] of onScreen.entries()) {
    expect(a.x - 14).toBeGreaterThanOrEqual(0)
    expect(a.y - 14).toBeGreaterThanOrEqual(0)
    expect(a.x + 14).toBeLessThanOrEqual(drawn.width)
    expect(a.y + 14).toBeLessThanOrEqual(drawn.height)
    for (const b of onScreen.slice(i + 1)) expect(Math.hypot(a.x - b.x, a.y - b.y)).toBeGreaterThanOrEqual(28)
  }
})

test('on a phone, a pin placed by Add pin or a tap brings its note into view and focuses it', async () => {
  atViewport(390, { pointer: 'coarse', height: 844 })
  const shown = vi.fn()
  const was = Element.prototype.scrollIntoView
  Element.prototype.scrollIntoView = shown
  onTestFinished(() => { Element.prototype.scrollIntoView = was })
  const user = userEvent.setup()
  open()
  await screen.findByAltText('The capture')
  await user.click(screen.getByRole('button', { name: 'Add pin' }))
  await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Pin 1')))
  expect(shown.mock.contexts.at(-1)).toBe(screen.getByLabelText('Pin 1').closest('li'))
  tap(screen.getByAltText('The capture'), 10, 10)
  await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Pin 2')))
  expect(shown.mock.contexts.at(-1)).toBe(screen.getByLabelText('Pin 2').closest('li'))
})

test('a focused or tapped pin marks its note, and a focused note marks its pin', async () => {
  open()
  const picture = await screen.findByAltText('The capture')
  tap(picture, 10, 10)
  tap(picture, 200, 200)
  await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Pin 2')))
  const pin = (n: number) => screen.getByRole('button', { name: new RegExp(`^Pin ${n}`) })
  const row = (n: number) => screen.getByLabelText(`Pin ${n}`).closest('li')!
  act(() => pin(1).focus())
  expect(row(1).hasAttribute('data-active')).toBe(true)
  expect(row(2).hasAttribute('data-active')).toBe(false)
  act(() => screen.getByLabelText('Pin 2').focus())
  expect(pin(2).hasAttribute('data-active')).toBe(true)
  expect(pin(1).hasAttribute('data-active')).toBe(false)
  expect(row(1).hasAttribute('data-active')).toBe(false)
  fireEvent.pointerDown(pin(1), { button: 0 })
  expect(row(1).hasAttribute('data-active')).toBe(true)
  expect(pin(2).hasAttribute('data-active')).toBe(false)
  // A mark is paint only: no row or pin takes padding, margin or size from it.
  for (const element of [row(1), row(2), pin(1), pin(2)]) {
    expect(element.className.split(' ').filter((c) => c.startsWith('data-active:') && !/^data-active:(bg|outline|ring)/.test(c))).toEqual([])
  }
  for (const element of [row(1), row(2)]) expect(element.className.split(' ').filter((c) => /^-?(m|p)[xytblr]?-/.test(c))).toEqual([])
})

test('a pin lands on the pixel under the pointer when it went down, though the picture moved before it came up', async () => {
  const user = userEvent.setup()
  const { client } = open()
  const picture = await screen.findByAltText('The capture')
  const rect = (left: number, top: number, width: number, height: number) =>
    ({ left, top, width, height, right: left + width, bottom: top + height, x: left, y: top, toJSON: () => ({}) }) as DOMRect
  let drawn = rect(10, 10, 627.2, 470.4)
  vi.mocked(Element.prototype.getBoundingClientRect).mockImplementation(function (this: Element) {
    return (this as HTMLElement).dataset?.testid === 'annotate-picture' ? drawn : rect(0, 0, 640, 480)
  })
  fireEvent.pointerDown(picture, { button: 0, clientX: 166.8, clientY: 127.6 })
  drawn = rect(0, 0, 640, 480)
  fireEvent.pointerUp(picture, { button: 0, clientX: 166.8, clientY: 127.6 })
  await user.type(screen.getByLabelText('Pin 1'), 'here')
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  expect(vi.mocked(client.runCaptureFeedback).mock.calls[0][0].pins).toEqual([{ x: 320, y: 240, note: 'here' }])
})

test("on a phone, the tap's own mousedown on the new pin under the finger leaves the focus in its note", async () => {
  atViewport(390, { pointer: 'coarse', height: 844 })
  const was = Element.prototype.scrollIntoView
  Element.prototype.scrollIntoView = vi.fn()
  onTestFinished(() => { Element.prototype.scrollIntoView = was })
  open()
  const picture = await screen.findByAltText('The capture')
  fireEvent.pointerDown(picture, { button: 0, clientX: 10, clientY: 10, pointerType: 'touch' })
  fireEvent.pointerUp(picture, { button: 0, clientX: 10, clientY: 10, pointerType: 'touch' })
  // The frame that focuses the note runs first; the mousedown the browser makes from the tap comes after, on the pin now under the finger.
  await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Pin 1')))
  const pin = screen.getByRole('button', { name: /^Pin 1/ })
  if (fireEvent.mouseDown(pin)) act(() => pin.focus())
  fireEvent.mouseUp(pin)
  fireEvent.click(pin)
  expect(document.activeElement).toBe(screen.getByLabelText('Pin 1'))
})

test('Fit reads as selected while the picture fits, and as a button to press once zoomed', async () => {
  const user = userEvent.setup()
  open()
  await screen.findByAltText('The capture')
  const fit = screen.getByRole('button', { name: 'Fit' }) as HTMLButtonElement
  expect(fit.getAttribute('aria-pressed')).toBe('true')
  expect(fit.disabled).toBe(false)
  await user.click(screen.getByRole('button', { name: 'Zoom in' }))
  expect(fit.getAttribute('aria-pressed')).toBe('false')
  await user.click(fit)
  expect(fit.getAttribute('aria-pressed')).toBe('true')
})

test('while the notes send, the dialog stays open at its zoom until the result shows', async () => {
  const user = userEvent.setup()
  const client = fakeApi()
  let finish!: () => void
  vi.mocked(client.runCaptureFeedback).mockReturnValueOnce(new Promise((resolve) => {
    finish = () => resolve({ receipt: 'sent', message: roomMessage({ kind: 'steer_request', state: 'sent' }) })
  }))
  const onOpenChange = vi.fn()
  render(<Annotate runID="run-1" packetID="packet-1" capture={capture} session="Fix login" open onOpenChange={onOpenChange} onOpenSession={() => {}} client={client} />)
  tap(await screen.findByAltText('The capture'), 10, 10)
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  for (const name of ['Cancel', 'Zoom in', 'Zoom out', 'Fit', 'Add pin']) {
    expect((screen.getByRole('button', { name }) as HTMLButtonElement).disabled).toBe(true)
  }
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Close' }))
  expect(onOpenChange).not.toHaveBeenCalled()
  finish()
  const status = await screen.findByRole('status')
  expect(status.textContent).toContain('Sent to Fix login')
  await user.click(within(status.closest('[data-slot="annotate-footer"]') as HTMLElement).getByRole('button', { name: 'Close' }))
  expect(onOpenChange).toHaveBeenCalledWith(false)
})

test('a second finger places no pin and moves none', async () => {
  Element.prototype.setPointerCapture ??= () => {}
  const user = userEvent.setup()
  const { client } = open()
  const picture = await screen.findByAltText('The capture')
  const at = (pointerId: number, clientX: number, clientY: number) => ({ pointerId, button: 0, clientX, clientY })
  fireEvent.pointerDown(picture, at(1, 10, 10))
  fireEvent.pointerDown(picture, at(2, 100, 100))
  fireEvent.pointerUp(picture, at(2, 100, 100))
  fireEvent.pointerUp(picture, at(1, 10, 10))
  expect(screen.queryByLabelText('Pin 1')).toBeNull()

  tap(picture, 10, 10)
  await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Pin 1')))
  const pin = screen.getByRole('button', { name: /^Pin 1/ })
  const area = screen.getByTestId('annotate-picture')
  fireEvent.pointerDown(pin, at(1, 10, 10))
  fireEvent.pointerDown(area, at(2, 200, 200))
  fireEvent.pointerMove(area, at(2, 300, 300))
  fireEvent.pointerUp(area, at(2, 300, 300))
  fireEvent.pointerMove(area, at(1, 15, 10))
  fireEvent.pointerUp(area, at(1, 15, 10))
  expect(screen.queryByLabelText('Pin 2')).toBeNull()
  await user.type(screen.getByLabelText('Pin 1'), 'here')
  await user.click(screen.getByRole('button', { name: 'Send to session' }))
  expect(vi.mocked(client.runCaptureFeedback).mock.calls[0][0].pins).toEqual([{ x: 30, y: 20, note: 'here' }])
})
