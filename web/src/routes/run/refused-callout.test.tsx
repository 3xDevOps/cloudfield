import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { api } from '@/lib/api'
import { RefusedCallout } from '@/routes/run/refused-callout'
import { useStore } from '@/store'
import type { AcpSession } from '@/store/sessions'
import { run, runRecords } from '@/test/fixtures'

const title = 'The model provider refused this conversation 4 times in a row'
const flagged = 'This content was flagged for possible cybersecurity risk.\nSee https://example.com/policy.'

beforeEach(() => {
  useStore.setState({ info: { member: { id: 'mem_admin', role: 'admin' } }, paletteDialog: null } as never)
})

afterEach(() => {
  vi.restoreAllMocks()
})

function turn(number: number, text: string, stop: string) {
  const item = (seq: number, fields: object) => ({ seq: number * 10 + seq, turn: number, time: `2026-12-23T04:0${number}:0${seq}Z`, ...fields })
  return {
    turn: number,
    closed: true,
    items: [
      item(0, { kind: 'turn_start' }),
      item(1, { kind: 'message', message: { role: 'assistant', message_id: `m${number}`, text, complete: true } }),
      item(2, { kind: 'turn_end', stop_reason: stop }),
    ],
  }
}

const session = { turns: [turn(1, 'An earlier refusal.', 'refusal'), turn(2, flagged, 'refusal')] } as unknown as AcpSession

function show(over: Parameters<typeof run>[0] = {}, held: AcpSession | undefined = session) {
  const record = runRecords(run({ id: 'run_1', status: 'needs-attention', mode: 'acp', acp: true, state: 'needs-you', reason: 'The model provider refused 4 turns in a row', ...over })).run_1!
  return render(<RefusedCallout run={record} session={held} />)
}

const startButton = () => screen.getByRole('button', { name: 'Start a new conversation' })

async function confirmStart() {
  fireEvent.click(startButton())
  const dialog = await screen.findByRole('alertdialog', { name: 'Start a new conversation?' })
  await act(async () => fireEvent.click(within(dialog).getByRole('button', { name: 'Start a new conversation' })))
}

describe('RefusedCallout', () => {
  it("says who refused and how often, with the newest refusal's words and what to do", () => {
    show()
    const notice = screen.getByRole('status', { name: title })
    expect(notice.textContent).toContain("This is the provider's decision, not Cloudfield's.")
    expect(notice.textContent).toContain(flagged)
    expect(notice.textContent).not.toContain('An earlier refusal.')
    expect(notice.textContent).toContain('Cloudfield no longer wakes this session for mail or report reminders. Start a new conversation, change the model, or close the session.')
  })

  it('stands without the words of a refusal that is not loaded', () => {
    show({}, undefined)
    expect(screen.getByRole('status', { name: title })).toBeDefined()
  })

  it('starts a new conversation once confirmed, and its button keeps its label while it runs', async () => {
    let answer = () => {}
    const start = vi.spyOn(api, 'runConversation').mockReturnValue(new Promise((resolve) => { answer = () => resolve({}) }))
    show()
    fireEvent.click(startButton())
    expect(start).not.toHaveBeenCalled()
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Start a new conversation' }))
    expect(start).toHaveBeenCalledExactlyOnceWith('run_1', 'new')
    const button = await screen.findByRole('button', { name: /Start a new conversation/ })
    expect(button.getAttribute('aria-busy')).toBe('true')
    await act(async () => answer())
    expect(startButton().getAttribute('aria-busy')).toBeNull()
  })

  it('shows the real error of a new conversation that did not start', async () => {
    vi.spyOn(api, 'runConversation').mockRejectedValue(new Error('session is asleep; wake it first'))
    show()
    await confirmStart()
    expect((await screen.findByRole('alert')).textContent).toBe('New conversation failed: session is asleep; wake it first')
    expect(startButton().getAttribute('aria-busy')).toBeNull()
  })

  it('opens the close dialog', () => {
    show()
    fireEvent.click(screen.getByRole('button', { name: 'Close session…' }))
    expect(useStore.getState()).toMatchObject({ paletteDialog: 'close', paletteRunID: 'run_1' })
  })

  it('offers no action to a member who may not steer or close', () => {
    useStore.setState({ info: { member: { id: 'mem_viewer', role: 'viewer' } } } as never)
    show()
    expect(screen.getByRole('status', { name: title })).toBeDefined()
    expect(screen.queryAllByRole('button')).toEqual([])
  })

  it.each([
    ['one refused turn', { reason: 'turn ended: refusal' }],
    ['a turn under way', { status: 'running', state: 'working' }],
    ['a paused session', { paused: true }],
    ['a conversation that did not open', { conversation_error: 'Session not found' }],
  ] satisfies [string, Parameters<typeof run>[0]][])('is not shown for %s', (_, over) => {
    expect(show(over).container.textContent).toBe('')
  })
})
