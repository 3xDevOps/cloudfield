import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Annotate, pixelAt } from '@/components/focus/annotate'
import type * as apiModule from '@/lib/api'
import { api, ApiError } from '@/lib/api'
import type { DevArtifact } from '@/lib/types'
import { fakeApi } from '@/test/fixtures'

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
  const { client, onOpenSession } = open()
  fireEvent.pointerDown(await screen.findByAltText('The capture'), { button: 0, clientX: 100, clientY: 50 })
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

test('a refusal shows as returned and keeps the pins; Remove and Delete take a pin off', async () => {
  const user = userEvent.setup()
  const client = fakeApi()
  const refusal = 'run.capture.feedback: pin 1 is at 1280,0, outside the 1280x960 capture'
  vi.mocked(client.runCaptureFeedback).mockRejectedValueOnce(new ApiError(200, refusal, -32602))
  open(client)
  const picture = await screen.findByAltText('The capture')
  fireEvent.pointerDown(picture, { button: 0, clientX: 10, clientY: 10 })
  fireEvent.pointerDown(picture, { button: 0, clientX: 20, clientY: 20 })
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
