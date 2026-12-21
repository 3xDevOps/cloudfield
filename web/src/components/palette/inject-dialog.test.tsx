import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { vi } from 'vitest'
import { deliveryLabel, InjectDialog } from '@/components/palette/inject-dialog'
import { api } from '@/lib/api'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { roomMessage, run } from '@/test/fixtures'

const injectMocks = vi.hoisted(() => ({
  runInject: vi.fn(),
}))

const toastMocks = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
}))

vi.mock('@/lib/api', () => ({ api: injectMocks }))
vi.mock('sonner', () => ({ toast: toastMocks }))

beforeEach(() => {
  vi.clearAllMocks()
  injectMocks.runInject.mockResolvedValue({ message: roomMessage({ state: 'queued' }) })
  useStore.setState({
    paletteDialog: 'inject',
    paletteRunID: 'run_1',
    runs: { run_1: toRecord(run({ id: 'run_1' })) },
  })
})

describe('inject dialog idempotency', () => {
  it('reuses the caller key when the first response is lost', async () => {
    injectMocks.runInject
      .mockRejectedValueOnce(new Error('connection closed'))
      .mockResolvedValueOnce({ message: roomMessage({ state: 'queued' }) })
    render(<InjectDialog />)

    fireEvent.change(screen.getByLabelText('Message'), { target: { value: 'keep going' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(api.runInject).toHaveBeenCalledTimes(1))
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(api.runInject).toHaveBeenCalledTimes(2))

    const first = vi.mocked(api.runInject).mock.calls[0]
    const retry = vi.mocked(api.runInject).mock.calls[1]
    expect(first).toEqual(['run_1', 'keep going', expect.any(String)])
    expect(retry).toEqual(first)
  })

  it('starts a new caller key after the payload changes', async () => {
    injectMocks.runInject
      .mockRejectedValueOnce(new Error('connection closed'))
      .mockResolvedValueOnce({ message: roomMessage({ state: 'queued' }) })
    render(<InjectDialog />)

    const message = screen.getByLabelText('Message')
    fireEvent.change(message, { target: { value: 'keep going' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(api.runInject).toHaveBeenCalledTimes(1))
    fireEvent.change(message, { target: { value: 'stop now' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(api.runInject).toHaveBeenCalledTimes(2))

    const first = vi.mocked(api.runInject).mock.calls[0]
    const changed = vi.mocked(api.runInject).mock.calls[1]
    expect(first[2]).not.toBe(changed[2])
    expect(changed).toEqual(['run_1', 'stop now', expect.any(String)])
  })
})

describe('inject dialog layout', () => {
  it('keeps Send in view while a long message scrolls the sheet', () => {
    render(<InjectDialog />)
    expect(screen.getByRole('button', { name: 'Send' }).closest('[data-slot="dialog-footer"]')!.className).toMatch(/\bsticky\b/)
  })
})

describe('inject dialog receipts', () => {
  it('words a message held for a conversation as held, not as queued', () => {
    const held = roomMessage({ state: 'sent', agent_delivery: 'queued' })
    expect(deliveryLabel({ message: held })).toBe('queued')
    expect(deliveryLabel({ message: { ...held, awaits_conversation: true } })).toBe('held until a conversation opens')
  })


  it.each([
    ['queued', 'success', 'queued'],
    ['sent', 'success', 'Sent'],
    ['uncertain', 'error', 'Delivery uncertain'],
  ] as const)('reports a %s legacy injection receipt', async (state, toastKind, label) => {
    injectMocks.runInject.mockResolvedValue({
      message: roomMessage({ state }),
      ...(state === 'queued' ? {} : { receipt: state }),
    })
    render(<InjectDialog />)

    fireEvent.change(screen.getByLabelText('Message'), { target: { value: 'report this result' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(injectMocks.runInject).toHaveBeenCalledTimes(1))

    expect(toastMocks[toastKind]).toHaveBeenCalledWith(label)
  })

  it('says a message held for a Standard session whose agent is not running is queued for that cause', async () => {
    useStore.setState({ runs: { run_1: toRecord(run({ id: 'run_1', mode: 'tui', status: 'needs-attention', conversation_error: 'the agent exited with code 0' })) } })
    injectMocks.runInject.mockResolvedValue({ message: roomMessage({ state: 'sent', agent_delivery: 'queued' }), receipt: 'sent', outcome: 'queued' })
    render(<InjectDialog />)

    fireEvent.change(screen.getByLabelText('Message'), { target: { value: 'rebase first' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(toastMocks.success).toHaveBeenCalledWith('Queued: the agent is not running'))
  })

  it('keeps a refused message in the dialog with the server reason, and resends it under a fresh key', async () => {
    const moving = 'ptyhost: no terminal for session: scheduler: the session is moving to another account or login; send the message when it finishes'
    injectMocks.runInject.mockResolvedValueOnce({
      message: roomMessage({ state: 'not_sent', failure: { code: 'session_unavailable', message: moving } }),
      receipt: 'not_sent',
    })
    render(<InjectDialog />)

    fireEvent.change(screen.getByLabelText('Message'), { target: { value: 'report this result' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    expect((await screen.findByRole('alert')).textContent).toBe(`Not sent: ${moving}`)
    // The error takes the help line's place, so the box and Send stay where they were.
    expect(screen.queryByText('This message is added to the session transcript and delivered to the agent.')).toBeNull()
    expect(screen.getByLabelText('Message').getAttribute('aria-invalid')).toBe('true')
    expect(screen.getByLabelText('Message')).toHaveProperty('value', 'report this result')
    expect(useStore.getState().paletteDialog).toBe('inject')
    expect(toastMocks.error).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(injectMocks.runInject).toHaveBeenCalledTimes(2))
    expect(injectMocks.runInject.mock.calls[1]![2]).not.toBe(injectMocks.runInject.mock.calls[0]![2])
  })
})
