import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { api, ApiError, codeConflict } from '@/lib/api'
import { RefusedCallout } from '@/routes/run/refused-callout'
import { useStore } from '@/store'
import type { AcpSession } from '@/store/sessions'
import { run, runRecords, serverInfo } from '@/test/fixtures'
import { hintOn } from '@/test/tooltip'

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

function show(over: Parameters<typeof run>[0] = {}, held: { session?: AcpSession } = { session }) {
  const record = runRecords(run({ id: 'run_1', status: 'needs-attention', mode: 'acp', acp: true, state: 'needs-you', reason: 'The model provider refused 4 turns in a row', ...over })).run_1!
  return render(<RefusedCallout run={record} session={held.session} />)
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

  it("drops the blank lines around the provider's words", () => {
    show({}, { session: { turns: [turn(1, `\n${flagged}\n\n`, 'refusal')] } as unknown as AcpSession })
    expect(screen.getByRole('status', { name: title }).querySelector('.font-code')!.textContent).toBe(flagged)
  })

  it('folds a long message to its first line, with Show more outside the code font', () => {
    vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockReturnValue(400)
    show()
    const more = screen.getByRole('button', { name: 'Show more' })
    expect(more.closest('.font-code')).toBeNull()
    expect(screen.getByText(/flagged/).parentElement!.className).toContain('max-h-[1lh]')
    fireEvent.click(more)
    expect(screen.getByText(/flagged/).parentElement!.className).not.toContain('max-h')
  })

  it('brings its title back into view when it grows past the strip above the composer', () => {
    let grow = () => {}
    vi.stubGlobal('ResizeObserver', class {
      constructor(private resized: () => void) {}
      observe(el: Element) { if (el.matches('[data-slot=callout]')) grow = this.resized }
      disconnect() {}
    })
    onTestFinished(() => { vi.unstubAllGlobals() })
    const { container } = show()
    const strip = container.firstElementChild!.parentElement!
    vi.spyOn(strip, 'getBoundingClientRect').mockReturnValue({ top: 200 } as DOMRect)
    vi.spyOn(screen.getByRole('status', { name: title }), 'getBoundingClientRect').mockReturnValue({ top: 80 } as DOMRect)
    grow()
    expect(strip.scrollTop).toBe(-120)
  })

  it('stands without the words of a refusal that is not loaded', () => {
    show({}, {})
    const notice = screen.getByRole('status', { name: title })
    expect(notice.textContent).not.toContain('flagged')
    expect(notice.querySelector('.font-code')).toBeNull()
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
    vi.spyOn(api, 'runConversation').mockRejectedValue(new ApiError(409, 'session control is held by mem_bob', codeConflict))
    show()
    await confirmStart()
    expect((await screen.findByRole('alert')).textContent).toBe('New conversation failed: session control is held by mem_bob')
    expect(startButton().getAttribute('aria-busy')).toBeNull()
  })

  it('offers Resume in place of a new conversation while the session has no sandbox', async () => {
    useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: [] }, info: { ...serverInfo, features: ['sandbox'] } })
    const resume = vi.spyOn(api, 'runResume').mockResolvedValue({})
    show({ sandbox: { state: 'none' } })
    expect(screen.getAllByRole('button').map((button) => button.textContent)).toEqual(['', 'Resume', 'Close session…'])
    expect(screen.getByRole('status', { name: title }).textContent).toContain('Cloudfield no longer wakes this session for mail or report reminders. Resume the session to start a new conversation or change the model.')
    const button = screen.getByRole('button', { name: 'Resume' })
    expect(await hintOn(button)).toBe('The session has no sandbox. Resume starts a new one on its branch.')
    await act(async () => fireEvent.click(button))
    expect(resume).toHaveBeenCalledWith('run_1')
  })

  it.each(['awake', 'asleep'] as const)('offers a new conversation and no Resume with a sandbox that is %s', (state) => {
    show({ sandbox: { state } })
    expect(screen.getAllByRole('button').map((button) => button.textContent)).toEqual(['', 'Start a new conversation', 'Close session…'])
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
    expect(screen.getAllByRole('button').map((button) => button.getAttribute('aria-label'))).toEqual(["Copy the provider's message"])
  })

  it.each([
    ['one refused turn', { reason: 'turn ended: refusal' }],
    ['a turn under way', { status: 'running', state: 'working' }],
    ['a paused session', { paused: true }],
    ['a sandbox that is starting', { sandbox: { state: 'starting' } }],
    ['a sandbox that did not start', { sandbox: { state: 'none', error: 'no room to start' } }],
    ['a conversation that did not open', { conversation_error: 'Session not found' }],
  ] satisfies [string, Parameters<typeof run>[0]][])('is not shown for %s', (_, over) => {
    expect(show(over).container.textContent).toBe('')
  })
})
