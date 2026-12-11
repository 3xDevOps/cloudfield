import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type * as React from 'react'
import { api } from '@/lib/api'
import type * as apiModule from '@/lib/api'
import type { GatewayCapabilities } from '@/lib/types'
import { Composer } from '@/routes/run/composer'
import { saveComposerDraft } from '@/routes/run/composer-state'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, run, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

const every: GatewayCapabilities = { gateway: 'remote', methods: ['*'], ws: [] }
const closed = { id: 'run_1', status: 'merged', reason: 'closed; retained container', finished_at: '2026-08-14T10:30:00Z', container_retained_until: '2026-08-21T10:30:00Z' } as const

function mount(over: Partial<ReturnType<typeof run>>, methods = every, props?: Pick<Parameters<typeof Composer>[0], 'docked' | 'collapsed' | 'onDropStatus'>, room = {} as never) {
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
    expect(label.closest('[data-slot="drop-overlay"]')!.classList.contains('bg-chrome'), 'opaque over the one-line bar').toBe(true)
    fireEvent.drop(field, { dataTransfer })
    expect(screen.queryByText('Drop to attach 1 file')).toBeNull()
    await waitFor(() => expect(api.uploadTerminalFile).toHaveBeenCalledWith(file, 'run_docked_drop'))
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

describe.each([{ mode: 'tui', acp: false }, { mode: 'acp', acp: true }] as const)('finished $mode session', (kind) => {
  const sandboxServer = () => act(() => useStore.setState({ info: { ...serverInfo, member: alice, features: ['sandbox'] } }))

  it('offers Resume whether or not it kept its sandbox', async () => {
    mount({ ...kind, ...closed, reason: 'closed', container_retained_until: undefined })
    sandboxServer()
    expect(screen.getByText('This session has finished. Resume starts a new sandbox on its branch; running processes and installed packages do not come back.').role).toBe('status')

    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))

    await waitFor(() => expect(api.runResume).toHaveBeenCalledWith('run_1'))
    expect(api.runRelaunch).not.toHaveBeenCalled()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Resume' })).toHaveProperty('disabled', false))
  })

  it('keeps a refused Resume above the box until Dismiss', async () => {
    vi.mocked(api.runResume).mockRejectedValueOnce(new Error('run.resume: disk is 92% full'))
    mount({ ...kind, ...closed, reason: 'closed', container_retained_until: undefined })
    sandboxServer()
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('Resume failed: disk is 92% full')
    fireEvent.click(within(alert).getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('reopens through run.relaunch on a server that keeps sandboxes to reopen', async () => {
    mount({ ...kind, ...closed })
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    await waitFor(() => expect(api.runRelaunch).toHaveBeenCalledWith('run_1'))
    expect(api.runResume).not.toHaveBeenCalled()
  })

  it('asks how to resume a subsession whose parent ended', async () => {
    mount({ ...kind, ...closed, parent_run_id: 'run_parent' })
    sandboxServer()
    act(() => useStore.getState().upsertRun(run({ ...kind, id: 'run_parent', status: 'completed' })))

    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Resume this subsession?' })
    expect(within(dialog).getByRole('button', { name: 'Resume with its parent' })).toBeDefined()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Resume on its own' }))

    await waitFor(() => expect(api.runResume).toHaveBeenCalledWith('run_1', { detach: true }))
  })

  it('offers nothing when the gateway cannot reopen a session', () => {
    mount({ ...kind, ...closed }, { gateway: 'remote', methods: ['run.get'], ws: [] })
    sandboxServer()
    expect(screen.getByText('This session has finished.').role).toBe('status')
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

  it('says under the box that the session has no sandbox, and that typing builds one', () => {
    open()
    const hint = screen.getByText('The session has no sandbox. Start typing, or press Resume, to build a new one on its branch.')
    expect(hint.className).not.toContain('sr-only')
  })

  it('leaves Retry to the failed start above the box, whose Send stays disabled until it holds a message', () => {
    mount({ ...released, sandbox: { state: 'none', error: 'setup script exited 3' } }, every, undefined, { post, errorFromComposer: false } as never)
    act(() => useStore.getState().acpStream('run_1', 'live'))
    expect(screen.queryByRole('button', { name: 'Resume' })).toBeNull()
    expect(screen.getByRole('button', { name: /^Send/ })).toHaveProperty('disabled', true)
    expect(screen.getByText('Starts a new sandbox for the session, then sends. The agent gets the message once the sandbox is up.').className).toBe('sr-only')
    fireEvent.change(box(), { target: { value: 'carry on' } })
    expect(screen.getByRole('button', { name: 'Resume and send' }).className).toContain('bg-action')
  })

  it('keeps the draft and says why when the session does not resume', async () => {
    vi.mocked(api.runResume).mockRejectedValueOnce(new Error('run.resume: live session limit reached (3 of 3)'))
    open()
    fireEvent.change(box(), { target: { value: 'carry on' } })

    fireEvent.click(screen.getByRole('button', { name: 'Resume and send' }))

    expect((await screen.findByRole('alert')).textContent).toContain('run.resume: live session limit reached (3 of 3)')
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
