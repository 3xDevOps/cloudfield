import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { api } from '@/lib/api'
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
  return runRecords(run({ id: 'run_1', status: 'needs-attention', acp: true, ...fields })).run_1!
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

  it("folds to the cause, and keeps the agent's whole error with Retry and Start a new conversation", () => {
    render(<SleepCallout run={waiting()} opensUp />)
    const row = screen.getByRole('button', { name: 'Conversation not restored · Internal error: Session not found' })
    expect(row.querySelector('.line-clamp-2')!.classList.contains('@max-xl:line-clamp-3')).toBe(true)
    fireEvent.click(row)
    expect(document.getElementById(row.getAttribute('aria-controls')!)!.textContent).toContain(lost)
    for (const name of ['Retry', 'Start a new conversation']) expect(screen.getByRole('button', { name })).toBeDefined()
  })

  it('shows the retry running, then says it failed with the real error and both buttons again', async () => {
    let refuse!: (err: Error) => void
    const retry = vi.spyOn(api, 'runConversation').mockReturnValue(new Promise((_, reject) => { refuse = reject }))
    const view = render(<SleepCallout run={waiting()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(retry).toHaveBeenCalledWith('run_1', 'retry')
    expect(await screen.findByText('Retrying… Asking the agent to restore the conversation.')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Start a new conversation' })).toBeNull()
    refuse(new Error('restore conversation sess-1: Internal error: Session not found again'))
    expect(await screen.findByRole('button', { name: 'Retry failed · Internal error: Session not found again' })).toBeDefined()
    for (const name of ['Retry', 'Start a new conversation']) expect(screen.getByRole('button', { name })).toBeDefined()
    // The server's record of the same failure can land after the refusal.
    view.rerender(<SleepCallout run={waiting({ conversation_error: 'open the agent conversation: restore conversation sess-1: Internal error: Session not found again' })} />)
    expect(screen.getByRole('button', { name: 'Retry failed · Internal error: Session not found again' })).toBeDefined()
  })

  it('says a new conversation that did not open failed', async () => {
    vi.spyOn(api, 'runConversation').mockRejectedValue(new Error('open the agent conversation: Authentication required'))
    render(<SleepCallout run={waiting()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Start a new conversation' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Start a new conversation' }))
    expect(await screen.findByRole('button', { name: 'New conversation failed · Authentication required' })).toBeDefined()
  })

  it('starts a new conversation only once the person confirms it replaces this one for good', async () => {
    const open = vi.spyOn(api, 'runConversation').mockResolvedValue({})
    render(<SleepCallout run={waiting()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Start a new conversation' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Start a new conversation?' })
    expect(within(dialog).getByText('The agent starts over in this sandbox with a brief of what the session did. It does not see the earlier conversation, and that one cannot be restored after this. Your files and this timeline stay.')).toBeDefined()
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
