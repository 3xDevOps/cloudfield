import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { api } from '@/lib/api'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { usePrimaryAction } from '@/routes/run/header'
import { SleepCallout } from '@/routes/run/sleep-callout'
import { useStore } from '@/store'
import { run, runRecords } from '@/test/fixtures'

beforeEach(() => {
  useStore.setState({ info: { member: { id: 'mem_admin', role: 'admin' } } } as never)
})

afterEach(() => {
  vi.restoreAllMocks()
})

const since = '2026-11-11T09:00:00Z'

function record(fields: Parameters<typeof run>[0]) {
  return runRecords(run({ id: 'run_1', status: 'needs-attention', mode: 'acp', acp: true, ...fields })).run_1!
}

describe('SleepCallout', () => {
  it('shows nothing for an awake session', () => {
    const { container } = render(<SleepCallout run={record({})} />)
    expect(container.textContent).toBe('')
  })

  it('wakes on Wake and folds a failed wake to one row that keeps the real error', async () => {
    const wake = vi.spyOn(api, 'runWake').mockRejectedValue(new Error('scheduler: insufficient host memory headroom: 1.2 GiB available'))
    render(<SleepCallout run={record({ asleep_since: since })} />)
    expect(screen.getByText(/Asleep since/)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Wake' }))
    await waitFor(() => expect(wake).toHaveBeenCalledWith('run_1'))
    expect(await screen.findByText('Wake failed')).toBeDefined()
    expect(screen.getByRole('button', { name: 'Wake' })).toBeDefined()
    const row = screen.getByRole('button', { name: /Wake failed · insufficient host memory headroom: 1.2 GiB available/ })
    expect(row.getAttribute('aria-expanded')).toBe('false')
    const details = document.getElementById(row.getAttribute('aria-controls')!)!
    expect(details.hidden).toBe(true)
    fireEvent.click(row)
    expect(details.hidden).toBe(false)
    expect(details.textContent).toContain('insufficient host memory headroom: 1.2 GiB available')
    expect(row.textContent).toBe('Wake failed')
  })

  it('opens a failed wake downward at the top of the Terminal view and upward above the composer', () => {
    const failed = record({ asleep_since: since, wake_error: 'scheduler: disk full' })
    const view = render(<SleepCallout run={failed} />)
    let row = screen.getByRole('button', { name: /Wake failed/ })
    expect(row.compareDocumentPosition(document.getElementById(row.getAttribute('aria-controls')!)!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    view.unmount()
    render(<SleepCallout run={failed} opensUp />)
    row = screen.getByRole('button', { name: /Wake failed/ })
    expect(row.compareDocumentPosition(document.getElementById(row.getAttribute('aria-controls')!)!) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy()
  })

  it('folds the server\'s "wake the session" prefix out of the row and keeps it in the opened error', () => {
    render(<SleepCallout run={record({ asleep_since: since, wake_error: 'wake the session: scheduler: disk full' })} />)
    const row = screen.getByRole('button', { name: 'Wake failed · scheduler: disk full' })
    fireEvent.click(row)
    expect(document.getElementById(row.getAttribute('aria-controls')!)!.textContent).toContain('wake the session: scheduler: disk full')
  })

  it('leaves no empty strip for the Wake a member who cannot steer is not offered', () => {
    useStore.setState({ info: { member: { id: 'mem_viewer', role: 'viewer' } } } as never)
    const { container } = render(<SleepCallout run={record({ asleep_since: since, wake_error: 'scheduler: disk full' })} />)
    expect(screen.getByRole('button', { name: 'Wake failed · scheduler: disk full' })).toBeDefined()
    expect(container.querySelector('div:empty')).toBeNull()
  })

  it('offers no Wake to a member who cannot steer, nor for a closed session', () => {
    useStore.setState({ info: { member: { id: 'mem_viewer', role: 'viewer' } } } as never)
    render(<SleepCallout run={record({ asleep_since: since })} />)
    expect(screen.getByText(/Asleep since/)).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Wake' })).toBeNull()
    useStore.setState({ info: { member: { id: 'mem_admin', role: 'admin' } } } as never)
    const { container } = render(<SleepCallout run={record({ asleep_since: since, status: 'merged' })} />)
    expect(container.textContent).toBe('')
  })

  it('keeps the explanation folded behind the Asleep since row', () => {
    render(<SleepCallout run={record({ asleep_since: since, asleep_saved: true })} />)
    const row = screen.getByRole('button', { name: /Asleep since/ })
    expect(row.getAttribute('aria-expanded')).toBe('false')
    const about = screen.getByText(/Its processes, terminals, files and conversation come back where they were; connections to outside the session may not/)
    expect(row.getAttribute('aria-controls')).toBe(about.id)
    expect(about.hidden).toBe(true)
    fireEvent.click(row)
    expect(row.getAttribute('aria-expanded')).toBe('true')
    expect(about.hidden).toBe(false)
    expect(screen.queryByText(/running processes are not/)).toBeNull()
    expect(row.textContent).not.toContain('processes stopped')
  })

  it('says a session asleep in memory wakes from memory, not from disk', () => {
    render(<SleepCallout run={record({ asleep_since: since, asleep_saved: true, asleep_in_memory: true })} />)
    const row = screen.getByRole('button', { name: /Asleep since/ })
    expect(row.textContent).not.toContain('processes stopped')
    fireEvent.click(row)
    expect(screen.getByText(/Cloudfield kept the idle session in memory, so it wakes at once\. If it sleeps much longer .*press Wake to wake it/).hidden).toBe(false)
    expect(screen.queryByText(/saved the idle session to disk/)).toBeNull()
  })

  it('says on the folded row that a stopped container lost its processes', () => {
    render(<SleepCallout run={record({ asleep_since: since })} />)
    const row = screen.getByRole('button', { name: /Asleep since .* · processes stopped/ })
    expect(row.querySelector('.truncate')).toBeNull()
    fireEvent.click(row)
    expect(screen.getByText(/running processes are not/).hidden).toBe(false)
  })

  it('shows a wake in progress without offering another', () => {
    render(<SleepCallout run={record({ asleep_since: since, waking: true })} />)
    expect(screen.getByText('Waking… Starting the container and restoring the agent’s conversation.')).toBeDefined()
    expect(screen.queryByRole('button')).toBeNull()
  })
})

describe('a conversation the agent did not restore', () => {
  const lost = 'open the agent conversation: restore conversation sess-1: Internal error: Session not found'
  const waiting = (fields: Parameters<typeof run>[0] = {}) => record({ state: 'disconnected', conversation_error: lost, ...fields })

  it("shows the agent's own error with Retry and Start a new conversation", () => {
    render(<SleepCallout run={waiting()} opensUp />)
    const row = screen.getByRole('button', { name: 'Conversation not restored · restore conversation sess-1: Internal error: Session not found' })
    fireEvent.click(row)
    expect(document.getElementById(row.getAttribute('aria-controls')!)!.textContent).toContain(lost)
    for (const name of ['Retry', 'Start a new conversation']) expect(screen.getByRole('button', { name })).toBeDefined()
  })

  it('shows the retry running, then the real error and both buttons again when it fails', async () => {
    let refuse!: (err: Error) => void
    const retry = vi.spyOn(api, 'runConversation').mockReturnValue(new Promise((_, reject) => { refuse = reject }))
    render(<SleepCallout run={waiting()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(retry).toHaveBeenCalledWith('run_1', 'retry')
    expect(await screen.findByText('Retrying… Asking the agent to restore the conversation.')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Start a new conversation' })).toBeNull()
    refuse(new Error('restore conversation sess-1: Internal error: Session not found again'))
    expect(await screen.findByRole('button', { name: 'Conversation not restored · restore conversation sess-1: Internal error: Session not found again' })).toBeDefined()
    for (const name of ['Retry', 'Start a new conversation']) expect(screen.getByRole('button', { name })).toBeDefined()
  })

  it('starts a new conversation only once the person confirms it replaces this one for good', async () => {
    const open = vi.spyOn(api, 'runConversation').mockResolvedValue({})
    render(<SleepCallout run={waiting()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Start a new conversation' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Start a new conversation?' })
    expect(dialog.textContent).toContain('The earlier one cannot be continued after this')
    expect(open).not.toHaveBeenCalled()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(open).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Start a new conversation' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Start a new conversation' }))
    await waitFor(() => expect(open).toHaveBeenCalledWith('run_1', 'new'))
    expect(await screen.findByText('Starting a new conversation…')).toBeDefined()
  })

  it('goes once the conversation opens', () => {
    const view = render(<SleepCallout run={waiting()} />)
    expect(screen.getByText('Conversation not restored')).toBeDefined()
    view.rerender(<SleepCallout run={waiting({ conversation_error: undefined })} />)
    expect(view.container.textContent).toBe('')
  })

  it('offers no choice to a member who cannot steer, and says who can', () => {
    useStore.setState({ info: { member: { id: 'mem_viewer', role: 'viewer' } } } as never)
    render(<SleepCallout run={waiting()} />)
    fireEvent.click(screen.getByRole('button', { name: /^Conversation not restored/ }))
    expect(screen.getByText(/A member who may steer the session can retry or start a new conversation/)).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('leaves a paused session to its Resume, and an asleep one to its Wake', () => {
    const paused = render(<SleepCallout run={waiting({ paused: true })} />)
    expect(paused.container.textContent).toBe('')
    paused.unmount()
    render(<SleepCallout run={waiting({ asleep_since: since })} />)
    expect(screen.queryByText('Conversation not restored')).toBeNull()
    expect(screen.getByRole('button', { name: 'Wake' })).toBeDefined()
  })
})

describe('a Standard session whose agent is not running', () => {
  const exited = 'the agent exited with code 0; its terminal runs a shell'
  const shell = (fields: Parameters<typeof run>[0] = {}) =>
    record({ mode: 'tui', acp: false, state: 'waiting', reason: `agent not running: ${exited}`, conversation_error: exited, conversation_resumable: true, ...fields })
  const buttons = () => screen.queryAllByRole('button').map((button) => button.textContent).filter((name) => !name?.startsWith('Agent not running'))
  let identity = 0

  // Each test starts with no start under way: a new identity drops every one.
  afterEach(() => act(() => useStore.setState({ identityKey: `terminal-${++identity}` })))

  function Live({ opensUp = false }: { opensUp?: boolean }) {
    const live = useStore((s) => s.runs.run_1)
    return live ? <SleepCallout run={live} opensUp={opensUp} /> : null
  }

  it('says why, that Cloudfield follows only the agent it started, and offers Resume and Start a new conversation', () => {
    render(<SleepCallout run={shell()} opensUp />)
    const row = screen.getByRole('button', { name: `Agent not running · ${exited}` })
    expect(buttons()).toEqual(['Resume', 'Start a new conversation'])
    fireEvent.click(row)
    const panel = document.getElementById(row.getAttribute('aria-controls')!)!
    expect(panel.textContent).toContain(exited)
    expect(panel.textContent).toContain('Cloudfield follows only the agent it started: one you start by hand in the shell gets no status and no messages.')
    expect(panel.textContent).toContain('Resume starts the agent on the conversation this session records, and Start a new conversation starts it on a new one.')
  })

  it('offers no Resume where Cloudfield cannot bring the conversation back', () => {
    render(<SleepCallout run={shell({ conversation_error: 'no conversation was recorded', conversation_resumable: undefined })} />)
    expect(screen.getByRole('button', { name: 'Agent not running · no conversation was recorded' })).toBeDefined()
    expect(buttons()).toEqual(['Start a new conversation'])
  })

  it("shows Resume running, then the server's refusal in its own words and the buttons again", async () => {
    let refuse!: (err: Error) => void
    const resume = vi.spyOn(api, 'runResume').mockReturnValue(new Promise((_, reject) => { refuse = reject }))
    act(() => useStore.getState().upsertRun(run({ id: 'run_1', ...shell() })))
    render(<Live />)
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    expect(resume).toHaveBeenCalledWith('run_1')
    expect(await screen.findByText('Resuming…')).toBeDefined()
    expect(buttons()).toEqual([])
    const refusal = "invalid session state transition: vim runs in the agent's terminal, and starting the agent would end it; quit it there first"
    refuse(new Error(`scheduler: ${refusal}`))
    expect(await screen.findByRole('button', { name: `Agent not running · ${refusal}` })).toBeDefined()
    expect(buttons()).toEqual(['Resume', 'Start a new conversation'])
  })

  it('starts a new conversation at one press, and goes once the agent runs', async () => {
    const start = vi.spyOn(api, 'runConversation').mockResolvedValue({})
    act(() => useStore.getState().upsertRun(run({ id: 'run_1', ...shell() })))
    const view = render(<Live />)
    fireEvent.click(screen.getByRole('button', { name: 'Start a new conversation' }))
    await waitFor(() => expect(start).toHaveBeenCalledWith('run_1', 'new'))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(await screen.findByText('Starting a new conversation…')).toBeDefined()
    act(() => useStore.getState().patchRun('run_1', { conversation_error: undefined, conversation_resumable: undefined }))
    expect(view.container.textContent).toBe('')
  })

  it('shares one start with the header, which offers Resume only where Cloudfield can bring the conversation back', async () => {
    useStore.setState({ info: { member: { id: run().member_id, role: 'member' } } } as never)
    vi.spyOn(api, 'runResume').mockReturnValue(new Promise(() => {}))
    act(() => useStore.getState().upsertRun(run({ id: 'run_1', ...shell() })))
    const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
    const header = renderHook(() => usePrimaryAction(useStore.getState().runs.run_1!, ['terminal'], {} as AgentTerminal, nav))
    expect(header.result.current).toMatchObject({ label: 'Resume', disabled: false })
    render(<Live />)
    act(() => header.result.current!.act())
    expect(await screen.findByText('Resuming…')).toBeDefined()
    header.rerender()
    expect(header.result.current).toMatchObject({ label: 'Resume', disabled: true })
    act(() => useStore.getState().patchRun('run_1', { conversation_resumable: undefined }))
    header.rerender()
    expect(header.result.current).toBeNull()
  })

  it('stays while asleep, where Resume stands in for Wake, and Wake stays where Resume cannot show', () => {
    const view = render(<SleepCallout run={shell({ asleep_since: since, asleep_saved: true })} />)
    expect(buttons()).toEqual(['Resume', 'Start a new conversation'])
    fireEvent.click(screen.getByRole('button', { name: /^Agent not running/ }))
    expect(screen.getByText(/^Asleep since/)).toBeDefined()
    view.unmount()
    render(<SleepCallout run={shell({ asleep_since: since, asleep_saved: true, conversation_resumable: undefined })} />)
    expect(buttons()).toEqual(['Wake', 'Start a new conversation'])
  })

  it('leaves a wake under way or failed to its own row', () => {
    const view = render(<SleepCallout run={shell({ asleep_since: since, waking: true })} />)
    expect(screen.getByText(/^Waking…/)).toBeDefined()
    view.unmount()
    render(<SleepCallout run={shell({ asleep_since: since, wake_error: 'scheduler: disk full' })} />)
    expect(screen.getByRole('button', { name: 'Wake failed · scheduler: disk full' })).toBeDefined()
  })

  it("stays while paused: its Resume above the terminal, the composer's own above the composer", async () => {
    const resume = vi.spyOn(api, 'runResume').mockResolvedValue({})
    act(() => useStore.getState().upsertRun(run({ id: 'run_1', ...shell({ conversation_resumable: undefined }), paused: true })))
    const chat = render(<Live opensUp />)
    expect(screen.getByRole('button', { name: `Agent not running · ${exited}` })).toBeDefined()
    expect(buttons()).toEqual([])
    chat.unmount()
    render(<Live />)
    expect(buttons()).toEqual(['Resume'])
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    await waitFor(() => expect(resume).toHaveBeenCalledWith('run_1'))
    expect(await screen.findByText('Resuming…')).toBeDefined()
    act(() => useStore.getState().patchRun('run_1', { paused: false }))
    expect(buttons()).toEqual(['Start a new conversation'])
  })

  it('offers no choice to a member who cannot steer, and says who can', () => {
    useStore.setState({ info: { member: { id: 'mem_viewer', role: 'viewer' } } } as never)
    render(<SleepCallout run={shell()} />)
    fireEvent.click(screen.getByRole('button', { name: /^Agent not running/ }))
    expect(screen.getByText(/A member who may steer the session can start the agent again/)).toBeDefined()
    expect(buttons()).toEqual([])
  })
})
