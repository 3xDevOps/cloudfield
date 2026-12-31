import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type * as React from 'react'
import { api } from '@/lib/api'
import type * as apiModule from '@/lib/api'
import type { GatewayCapabilities } from '@/lib/types'
import { Composer } from '@/routes/run/composer'
import { DraftFailure } from '@/routes/run/composer-box'
import { saveComposerDraft } from '@/routes/run/composer-state'
import { ResumeChoice } from '@/routes/run/resume-action'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { state } from '@/test/acp-stream'
import { alice, bob, run, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

const every: GatewayCapabilities = { gateway: 'remote', methods: ['*'], ws: [] }
const closed = { id: 'run_1', status: 'merged', reason: 'closed', finished_at: '2026-08-14T10:30:00Z' } as const

function mount(over: Partial<ReturnType<typeof run>>, methods = every, props?: Partial<Pick<Parameters<typeof Composer>[0], 'docked' | 'collapsed' | 'onDropStatus' | 'agent'>>, room = {} as never) {
  const record = toRecord(run({ ...over }))
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
    members: { [alice.id]: alice },
    runs: { [record.id]: record },
    capabilities: methods,
    info: { ...serverInfo, member: alice },
    hydrated: true,
  })
  const Live = () => {
    const current = useStore((s) => s.runs[record.id]!)
    return <Composer run={current} agent={{} as never} room={room} textarea={{ current: null } as React.RefObject<HTMLTextAreaElement | null>} onFocusChange={() => {}} onEscape={() => {}} {...props} />
  }
  return render(<Live />)
}

beforeEach(() => vi.clearAllMocks())

/** The box's description is read by screen readers and never shows as a line under the box, which would move it. */
function describes(box: HTMLElement, text: string | RegExp) {
  const hint = screen.getByText(text)
  expect(hint.className).toBe('sr-only')
  expect(box.getAttribute('aria-describedby')).toBe(hint.id)
}

describe('session drop target status', () => {
  it('attaches a file through the collapsed Enhanced docked composer', async () => {
    mount({ id: 'run_docked_drop', mode: 'acp', acp: true }, every, { docked: true, collapsed: true })
    act(() => useStore.getState().acpStream('run_docked_drop', 'live'))
    const field = screen.getByRole('combobox', { name: 'Message the agent' })
    const file = new File(['notes'], 'notes.txt', { type: 'text/plain' })
    const dataTransfer = { types: ['Files'], items: [{ kind: 'file' }], files: [file] }

    fireEvent.dragEnter(field, { dataTransfer })
    const label = screen.getByText('Drop to attach 1 file')
    expect(label.previousElementSibling?.tagName, 'one row: the upload icon beside the label').toBe('svg')
    expect(label.closest('[data-slot="drop-overlay"]')!.classList.contains('bg-canvas'), 'opaque over the one-line bar').toBe(true)
    fireEvent.drop(field, { dataTransfer })
    expect(screen.queryByText('Drop to attach 1 file')).toBeNull()
    await waitFor(() => expect(api.uploadTerminalFile).toHaveBeenCalledWith(file, 'run_docked_drop'))
  })

  it('shows an upload on the collapsed docked box\'s Send, whose chips are hidden', async () => {
    let uploaded = (_: { path: string }) => {}
    vi.mocked(api.uploadTerminalFile).mockReturnValueOnce(new Promise((resolve) => { uploaded = resolve }))
    mount({ id: 'run_docked_upload', mode: 'acp', acp: true }, every, { docked: true, collapsed: true })
    act(() => useStore.getState().acpStream('run_docked_upload', 'live'))
    const field = screen.getByRole('combobox', { name: 'Message the agent' })
    const dataTransfer = { types: ['Files'], items: [{ kind: 'file' }], files: [new File(['notes'], 'notes.txt', { type: 'text/plain' })] }
    fireEvent.dragEnter(field, { dataTransfer })
    fireEvent.drop(field, { dataTransfer })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Send' }).getAttribute('aria-busy')).toBe('true'))
    describes(field, 'Uploading…')
    await act(async () => uploaded({ path: '/home/alice/notes.txt' }))
    expect(screen.getByRole('button', { name: 'Send' }).getAttribute('aria-busy')).toBeNull()
  })

  it('keeps the collapsed docked box to one line while a turn runs', () => {
    mount({ id: 'run_docked_turn', mode: 'acp', acp: true }, every, { docked: true, collapsed: true, agent: { localControl: true, steerable: true } as never })
    act(() => {
      useStore.getState().acpAck('run_docked_turn', { ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: true, control_generation: 4, state: state({ turn_in_flight: true }) })
      useStore.getState().acpStream('run_docked_turn', 'live')
    })
    expect(screen.getByRole('combobox', { name: 'Message the agent' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Interrupt the agent' })).toBeNull()
  })

  it('keeps the docked box on screen while a reopened session first connects, and hides it while it reconnects', () => {
    mount({ id: 'run_docked_open', mode: 'acp', acp: true }, every, { docked: true, collapsed: true })
    act(() => useStore.getState().acpStream('run_docked_open', 'connecting'))
    expect(screen.getByRole('combobox', { name: 'Message the agent' })).toBeDefined()
    act(() => useStore.getState().acpStream('run_docked_open', 'reconnecting'))
    expect(screen.queryByRole('combobox', { name: 'Message the agent' })).toBeNull()
  })

  it('reports the available attachment room to the session pane', async () => {
    const onDropStatus = vi.fn()
    mount({ mode: 'tui', acp: false }, every, { onDropStatus })

    await waitFor(() => expect(onDropStatus).toHaveBeenLastCalledWith(expect.objectContaining({ limit: 8, upload: expect.any(Function) })))
  })

  it('blocks pane drops when file upload is unavailable', async () => {
    const onDropStatus = vi.fn()
    mount({ mode: 'tui', acp: false }, { gateway: 'remote', methods: ['run.get'], ws: [] }, { onDropStatus })

    await waitFor(() => expect(onDropStatus).toHaveBeenLastCalledWith(expect.objectContaining({ limit: 0, blocked: 'Files cannot be attached now', upload: expect.any(Function) })))
  })
})

describe.each([{ mode: 'tui', acp: false }, { mode: 'acp', acp: true }] as const)('ended $mode session', (kind) => {
  const post = vi.fn(async () => true)
  const sent = () => (kind.acp ? vi.mocked(api.runInject) : post)
  const box = () => screen.getByRole(kind.acp ? 'combobox' : 'textbox', { name: 'Message the agent' })

  function open(over: Partial<ReturnType<typeof run>> = {}, methods = every) {
    mount({ ...kind, ...closed, sandbox: { state: 'none' }, ...over }, methods, undefined, { post, errorFromComposer: false } as never)
    act(() => {
      useStore.setState({ info: { ...serverInfo, member: alice, features: ['sandbox'] } })
      useStore.getState().acpStream('run_1', 'live')
    })
  }

  beforeEach(() => saveComposerDraft('run_1', { body: '', error: undefined }))

  it('keeps every word off the space under the box, so the box never moves', () => {
    open()
    act(() => useStore.setState({
      info: { ...serverInfo, member: alice, features: ['sandbox', 'draft-previews'] },
      connection: 'live',
      unreachable: null,
      presence: [{ member_id: bob.id, watching: ['run_1'], state: 'watching', last_seen: serverInfo.time }],
    }))
    const notice = screen.getByText('People watching can see your draft')
    expect(notice.compareDocumentPosition(box()) & Node.DOCUMENT_POSITION_FOLLOWING, 'the notice sits above the box').toBeTruthy()
    const under: Element[] = []
    for (let next = box().closest('[class*="@container/composer"]')!.parentElement!.nextElementSibling; next; next = next.nextElementSibling) under.push(next)
    expect(under.map((element) => element.textContent)).toContain('This session has finished. Resume starts a new sandbox on its branch; running processes and installed packages do not come back.')
    expect(under.map((element) => element.className)).toEqual(under.map(() => 'sr-only'))
  })

  it('keeps a live message box, whose Resume and send resumes, then sends', async () => {
    open()
    describes(box(), 'This session has finished. Resume starts a new sandbox on its branch; running processes and installed packages do not come back.')
    expect(screen.queryByRole('button', { name: 'Resume' }), 'the header holds Resume').toBeNull()
    expect(box().getAttribute('placeholder')).toBe('Write a message to send when it resumes')
    expect(screen.getByRole('button', { name: /^Send/ })).toHaveProperty('disabled', true)
    fireEvent.change(box(), { target: { value: 'carry on with the tests' } })
    expect(screen.getByRole('button', { name: 'Resume and send' }).className).toContain('bg-action')

    fireEvent.click(screen.getByRole('button', { name: 'Resume and send' }))

    await waitFor(() => expect(sent()).toHaveBeenCalled())
    expect(api.runResume).toHaveBeenCalledWith('run_1')
    expect(vi.mocked(api.runResume).mock.invocationCallOrder[0]).toBeLessThan(sent().mock.invocationCallOrder[0]!)
  })

  it.each(['checkout-kept', 'publish-failed'] as const)('keeps the resume description accessible without repeating a %s callout', (outcome) => {
    open({ publish_refusals: [{ branch: 'preview', outcome, kept: true, head: '', size: 0, bound: 0, whole: true, note: '', error: 'local work' }] })
    describes(box(), /Resume starts a new sandbox with the checkout Cloudfield kept/)
  })

  it('starts nothing while someone types', () => {
    open()
    fireEvent.change(box(), { target: { value: 'carry on' } })
    expect(api.runWake).not.toHaveBeenCalled()
    expect(api.runResume).not.toHaveBeenCalled()
  })

  it("keeps the draft and shows the server's words when the resume is refused", async () => {
    vi.mocked(api.runResume).mockRejectedValueOnce(new Error('run.resume: disk is 92% full'))
    open()
    fireEvent.change(box(), { target: { value: 'carry on' } })
    fireEvent.click(screen.getByRole('button', { name: 'Resume and send' }))

    const alert = await screen.findByRole('alert')
    expect(within(alert).getByRole('button', { name: 'Resume failed / disk is 92% full' })).toBeDefined()
    expect(sent()).not.toHaveBeenCalled()
    expect(box()).toHaveProperty('value', 'carry on')
    fireEvent.click(within(alert).getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('gives an opened refusal more lines on a phone before it scrolls', () => {
    const reason = "host capacity unavailable: runtime filesystems and host memory: Docker capacity filesystem discovery unavailable: local daemon identity could not be verified: lstat [redacted]: permission denied.\nthe server's operator can check Docker with: sudo systemctl status docker"
    render(<DraftFailure runID="run_1" failure={`Resume failed: ${reason}`} />)
    const words = screen.getByText((_, el) => el?.tagName === 'P' && el.textContent === reason)
    expect(words.className).toMatch(/(^| )max-h-\[4lh\]( |$)/)
    expect(words.className).toMatch(/(^| )max-sm:max-h-\[12lh\]( |$)/)
  })

  it('asks before a subsession of an ended parent resumes, then sends', async () => {
    open({ parent_run_id: 'run_parent' })
    render(<ResumeChoice />)
    act(() => useStore.getState().upsertRun(run({ ...kind, id: 'run_parent', status: 'completed' })))
    fireEvent.change(box(), { target: { value: 'carry on' } })
    fireEvent.click(screen.getByRole('button', { name: 'Resume and send' }))

    const dialog = await screen.findByRole('alertdialog', { name: 'Resume this subsession?' })
    expect(api.runResume).not.toHaveBeenCalled()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Resume on its own' }))

    await waitFor(() => expect(sent()).toHaveBeenCalled())
    expect(api.runResume).toHaveBeenCalledWith('run_1', { detach: true })
  })

  it('reopens the sandbox a server without the sandbox feature kept, then sends', async () => {
    mount({ ...kind, ...closed, container_retained_until: '2026-08-15T10:30:00Z' }, every, undefined, { post, errorFromComposer: false } as never)
    act(() => useStore.getState().acpStream('run_1', 'live'))
    expect(screen.getByText('This session has finished. Resume reopens it in its kept sandbox.')).toBeDefined()
    fireEvent.change(box(), { target: { value: 'carry on' } })
    fireEvent.click(screen.getByRole('button', { name: 'Resume and send' }))

    await waitFor(() => expect(sent()).toHaveBeenCalled())
    expect(api.runRelaunch).toHaveBeenCalledWith('run_1')
    expect(api.runResume).not.toHaveBeenCalled()
  })

  it('offers nothing when the gateway cannot reopen a session', () => {
    open({}, { gateway: 'remote', methods: ['run.get'], ws: [] })
    expect(screen.getByText('This session has finished.').role).toBe('status')
    expect(screen.queryByRole(kind.acp ? 'combobox' : 'textbox')).toBeNull()
    expect(screen.queryByRole('button', { name: /Resume/ })).toBeNull()
  })
})

describe.each([{ mode: 'tui', acp: false }, { mode: 'acp', acp: true }] as const)('open $mode session with no sandbox', (kind) => {
  const post = vi.fn(async () => true)
  const released = { ...kind, status: 'needs-attention', sandbox: { state: 'none', released_at: '2026-08-14T10:30:00Z' } } as const
  const sent = () => (kind.acp ? vi.mocked(api.runInject) : post)
  const box = () => screen.getByRole(kind.acp ? 'combobox' : 'textbox', { name: 'Message the agent' })

  function open() {
    mount(released, every, undefined, { post, errorFromComposer: false } as never)
    act(() => useStore.getState().acpStream('run_1', 'live'))
  }

  beforeEach(() => saveComposerDraft('run_1', { body: '', error: undefined }))

  it('resumes the session, then sends what the box holds', async () => {
    open()
    expect(box().getAttribute('placeholder')).toBe('Your message waits until the sandbox is up')
    const empty = screen.getByRole('button', { name: 'Resume' })
    expect(empty).toHaveProperty('disabled', false)
    expect(empty.className).not.toContain('bg-action')
    fireEvent.change(box(), { target: { value: 'carry on with the tests' } })
    expect(screen.getByRole('button', { name: 'Resume and send' }).className).toContain('bg-action')

    fireEvent.click(screen.getByRole('button', { name: 'Resume and send' }))

    await waitFor(() => expect(sent()).toHaveBeenCalled())
    expect(api.runResume).toHaveBeenCalledWith('run_1')
    expect(vi.mocked(api.runResume).mock.invocationCallOrder[0]).toBeLessThan(sent().mock.invocationCallOrder[0]!)
  })

  it('takes a message the same way while the sandbox is being released, and the new one starts once that is done', async () => {
    mount({ ...released, sandbox: { state: 'releasing', step: 'Saving work' } }, every, undefined, { post, errorFromComposer: false } as never)
    act(() => useStore.getState().acpStream('run_1', 'live'))
    expect(box().getAttribute('placeholder')).toBe('Your message waits until the sandbox is up')
    fireEvent.change(box(), { target: { value: 'carry on with the tests' } })
    fireEvent.click(screen.getByRole('button', { name: 'Resume and send' }))
    await waitFor(() => expect(sent()).toHaveBeenCalled())
    expect(api.runResume).toHaveBeenCalledWith('run_1')
  })

  it('describes the box as having no sandbox, and that typing builds one', () => {
    open()
    describes(box(), 'The session has no sandbox. Start typing, or press Resume, to build a new one on its branch.')
  })

  it('offers Resume and says the old sandbox is being freed while a release runs or waits after a failed step', () => {
    for (const sandbox of [{ state: 'releasing', step: 'Saving work' }, { state: 'releasing', step: 'Removing the sandbox', error: 'device busy', retry_at: '2026-08-14T10:31:00Z' }] as const) {
      const view = mount({ ...released, sandbox }, every, undefined, { post, errorFromComposer: false } as never)
      act(() => useStore.getState().acpStream('run_1', 'live'))
      expect(screen.getByRole('button', { name: 'Resume' })).toHaveProperty('disabled', false)
      describes(box(), 'The old sandbox is being freed. Start typing, or press Resume, to build a new one on its branch.')
      view.unmount()
    }
  })

  it('leaves Retry to the failed start above the box, whose Send stays disabled until it holds a message', () => {
    mount({ ...released, sandbox: { state: 'none', error: 'setup script exited 3' } }, every, undefined, { post, errorFromComposer: false } as never)
    act(() => useStore.getState().acpStream('run_1', 'live'))
    expect(screen.queryByRole('button', { name: 'Resume' })).toBeNull()
    expect(screen.getByRole('button', { name: /^Send/ })).toHaveProperty('disabled', true)
    describes(box(), 'Starts a new sandbox for the session, then sends. The agent gets the message once the sandbox is up.')
    fireEvent.change(box(), { target: { value: 'carry on' } })
    expect(screen.getByRole('button', { name: 'Resume and send' }).className).toContain('bg-action')
  })

  it('says a start that waits for room begins by itself', () => {
    mount({ ...released, sandbox: { state: 'none', error: 'too little disk', waits_for_room: true } }, every, undefined, { post, errorFromComposer: false } as never)
    act(() => useStore.getState().acpStream('run_1', 'live'))
    expect(box().getAttribute('placeholder')).toBe('Starts by itself. Your message waits until then.')
  })

  it('gives a session an older server parked at its disk limit the box of any session with no sandbox, which typing starts', () => {
    mount({ ...released, state: 'needs-you', reason: 'disk limit: 33.1 GB of 32.0 GB', sandbox: { state: 'none', released_at: '2026-08-14T10:30:00Z' } }, every, undefined, { post, errorFromComposer: false } as never)
    act(() => useStore.getState().acpStream('run_1', 'live'))
    expect(box().getAttribute('placeholder')).toBe('Your message waits until the sandbox is up')
    fireEvent.change(box(), { target: { value: 'carry on with the tests' } })
    expect(api.runWake).toHaveBeenCalledWith('run_1')
    expect(screen.getByRole('button', { name: 'Resume and send' })).toBeDefined()
  })

  it('keeps the draft and says why when the session does not resume', async () => {
    vi.mocked(api.runResume).mockRejectedValueOnce(new Error('run.resume: live session limit reached (3 of 3)'))
    open()
    fireEvent.change(box(), { target: { value: 'carry on' } })

    fireEvent.click(screen.getByRole('button', { name: 'Resume and send' }))

    expect(within(await screen.findByRole('alert')).getByRole('button', { name: 'Resume failed / live session limit reached (3 of 3)' })).toBeDefined()
    expect(sent()).not.toHaveBeenCalled()
    expect(box()).toHaveProperty('value', 'carry on')
  })
})

it('says a message waits while the agent did not restore the conversation', () => {
  mount({ mode: 'acp', acp: true, conversation_error: 'open the agent conversation: restore conversation sess-1: Session not found' })
  act(() => useStore.getState().acpStream('run_1', 'live'))
  expect(screen.getByRole('combobox', { name: 'Message the agent' }).getAttribute('placeholder')).toBe('Your message waits until a conversation opens')
})

it("says a message waits while a Standard session's agent is not running", () => {
  mount({ mode: 'tui', acp: false, status: 'needs-attention', conversation_error: 'the agent exited with code 0' })
  expect(screen.getByRole('textbox', { name: 'Message the agent' }).getAttribute('placeholder')).toBe('Your message waits until the agent runs again')
})

describe('a launched Enhanced session whose agent is still starting', () => {
  const ack = { ok: true as const, seq: 0, replay: 0, epoch: 0, has_control: false }

  it('takes a message instead of refusing it, and keeps the box and an unsent draft when the start fails', async () => {
    mount({ mode: 'acp', acp: true })
    act(() => {
      useStore.getState().acpStream('run_1', 'live')
      useStore.getState().acpAck('run_1', { ...ack, live: false, starting: true })
    })
    fireEvent.change(screen.getByPlaceholderText('Message the agent while it starts'), { target: { value: 'also add tests' } })
    fireEvent.click(screen.getByRole('button', { name: /Send/ }))
    await waitFor(() => expect(api.runInject).toHaveBeenCalledWith('run_1', 'also add tests', expect.any(String), expect.anything()))

    const box = screen.getByPlaceholderText('Message the agent while it starts')
    fireEvent.change(box, { target: { value: 'and update the docs' } })
    act(() => useStore.getState().acpAck('run_1', { ...ack, live: false }))
    expect(box).toHaveProperty('value', 'and update the docs')
    expect(box.isConnected).toBe(true)
  })
})
