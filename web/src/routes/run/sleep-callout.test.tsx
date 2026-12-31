import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { api } from '@/lib/api'
import { SleepBar, SleepCallout, SleepNotice, useWake } from '@/routes/run/sleep-callout'
import { useStore } from '@/store'
import { run, runRecords } from '@/test/fixtures'
import { hintOn } from '@/test/tooltip'
import type { RunRecord } from '@/store/runs'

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

/** Chat's two places for it: the notice above the composer, and the shelf over the box. */
function Chat({ run }: { run: RunRecord }) {
  const wake = useWake(run)
  return <><SleepNotice run={run} wake={wake} opensUp /><div data-testid="shelf"><SleepBar run={run} wake={wake} /></div></>
}

describe('SleepCallout', () => {
  it('shows nothing for an awake session', () => {
    const { container } = render(<SleepCallout run={record({})} />)
    expect(container.textContent).toBe('')
  })

  it('offers an asleep session a plain Resume, not Wake, which wakes it through run.resume', async () => {
    const wake = vi.spyOn(api, 'runWake')
    const resume = vi.spyOn(api, 'runResume').mockReturnValue(new Promise(() => {}))
    render(<Chat run={record({ asleep_since: since })} />)
    expect(screen.queryByRole('button', { name: 'Wake' })).toBeNull()
    const button = screen.getByRole('button', { name: 'Resume' })
    expect(button.className).not.toContain('bg-action')
    expect(await hintOn(button)).toBe('Starts the container and restores the conversation')
    fireEvent.click(screen.getByRole('button', { name: /^Asleep since/ }))
    expect(screen.getByText(/Send a message or press Resume to start it\.$/)).toBeDefined()
    fireEvent.click(button)
    await waitFor(() => expect(resume).toHaveBeenCalledWith('run_1'))
    expect(wake).not.toHaveBeenCalled()
    await waitFor(() => expect(screen.getByTestId('shelf').textContent).toBe('Waking… Starting the container and restoring the agent’s conversation.'))
  })

  it('moves a sleep from the shelf to a notice only when its wake fails, and back to the shelf while it is tried again', async () => {
    const resume = vi.spyOn(api, 'runResume').mockRejectedValueOnce(new Error('scheduler: disk full')).mockReturnValue(new Promise(() => {}))
    render(<Chat run={record({ asleep_since: since })} />)
    const shelf = within(screen.getByTestId('shelf'))
    expect(document.querySelector('[data-slot="callout"]')).toBeNull()
    fireEvent.click(shelf.getByRole('button', { name: 'Resume' }))
    expect(await screen.findByRole('button', { name: 'Wake failed / disk full' })).toBeDefined()
    expect(screen.getByTestId('shelf').textContent).toBe('')
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    expect(await shelf.findByText(/^Waking…/)).toBeDefined()
    expect(document.querySelector('[data-slot="callout"]')).toBeNull()
    expect(resume).toHaveBeenCalledTimes(2)
  })

  it('closes what the sleep kept once the session wakes, so the next sleep starts folded', () => {
    const view = render(<Chat run={record({ asleep_since: since })} />)
    fireEvent.click(screen.getByRole('button', { name: /^Asleep since/ }))
    expect(screen.getByRole('button', { name: /^Asleep since/ }).getAttribute('aria-expanded')).toBe('true')
    view.rerender(<Chat run={record({})} />)
    view.rerender(<Chat run={record({ asleep_since: since })} />)
    expect(screen.getByRole('button', { name: /^Asleep since/ }).getAttribute('aria-expanded')).toBe('false')
  })

  it('leaves another list of the shelf open as the session wakes', () => {
    act(() => useStore.setState({ changesOpen: { run_1: true }, expandedRows: { run_1: { 'plan-bar': true } } }))
    const view = render(<Chat run={record({ asleep_since: since })} />)
    view.rerender(<Chat run={record({})} />)
    expect(useStore.getState().changesOpen.run_1).toBe(true)
    expect(useStore.getState().expandedRows.run_1?.['plan-bar']).toBe(true)
    act(() => useStore.setState({ changesOpen: {}, expandedRows: {} }))
  })

  it('resumes on Resume and folds a failed wake to one row that keeps the real error', async () => {
    const resume = vi.spyOn(api, 'runResume').mockRejectedValue(new Error('scheduler: insufficient host memory headroom: 1.2 GiB available'))
    render(<SleepCallout run={record({ asleep_since: since })} />)
    expect(screen.getByText(/Asleep since/)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    await waitFor(() => expect(resume).toHaveBeenCalledWith('run_1'))
    expect(await screen.findByText('Wake failed')).toBeDefined()
    expect(screen.getByRole('button', { name: 'Resume' })).toBeDefined()
    const row = screen.getByRole('button', { name: /Wake failed \/ insufficient host memory headroom: 1.2 GiB available/ })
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
    render(<Chat run={failed} />)
    row = screen.getByRole('button', { name: /Wake failed/ })
    expect(row.compareDocumentPosition(document.getElementById(row.getAttribute('aria-controls')!)!) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy()
  })

  it('folds the server\'s "wake the session" prefix out of the row and keeps it in the opened error', () => {
    render(<SleepCallout run={record({ asleep_since: since, wake_error: 'wake the session: scheduler: disk full' })} />)
    const row = screen.getByRole('button', { name: 'Wake failed / scheduler: disk full' })
    fireEvent.click(row)
    expect(document.getElementById(row.getAttribute('aria-controls')!)!.textContent).toContain('wake the session: scheduler: disk full')
  })

  it('leaves no empty strip for the Resume a member who cannot steer is not offered', () => {
    useStore.setState({ info: { member: { id: 'mem_viewer', role: 'viewer' } } } as never)
    const { container } = render(<SleepCallout run={record({ asleep_since: since, wake_error: 'scheduler: disk full' })} />)
    expect(screen.getByRole('button', { name: 'Wake failed / scheduler: disk full' })).toBeDefined()
    expect(container.querySelector('div:empty')).toBeNull()
  })

  it('offers no Resume to a member who cannot steer, nor for a closed session', () => {
    useStore.setState({ info: { member: { id: 'mem_viewer', role: 'viewer' } } } as never)
    render(<SleepCallout run={record({ asleep_since: since })} />)
    expect(screen.getByText(/Asleep since/)).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Resume' })).toBeNull()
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
    expect(screen.getByText(/Cloudfield kept the idle session in memory, so it wakes at once\. If it sleeps much longer .*press Resume to wake it/).hidden).toBe(false)
    expect(screen.queryByText(/saved the idle session to disk/)).toBeNull()
  })

  it('says on the folded row that a stopped container lost its processes', () => {
    render(<SleepCallout run={record({ asleep_since: since })} />)
    const row = screen.getByRole('button', { name: /Asleep since .*, processes stopped/ })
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
    render(<Chat run={waiting()} />)
    const row = screen.getByRole('button', { name: 'Conversation not restored / Internal error: Session not found' })
    expect(row.querySelector('.truncate')).not.toBeNull()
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
    expect(await screen.findByRole('button', { name: 'Retry failed / Internal error: Session not found again' })).toBeDefined()
    for (const name of ['Retry', 'Start a new conversation']) expect(screen.getByRole('button', { name })).toBeDefined()
    // The server's record of the same failure can land after the refusal.
    view.rerender(<SleepCallout run={waiting({ conversation_error: 'open the agent conversation: restore conversation sess-1: Internal error: Session not found again' })} />)
    expect(screen.getByRole('button', { name: 'Retry failed / Internal error: Session not found again' })).toBeDefined()
  })

  it('says a new conversation that did not open failed', async () => {
    vi.spyOn(api, 'runConversation').mockRejectedValue(new Error('open the agent conversation: Authentication required'))
    render(<SleepCallout run={waiting()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Start a new conversation' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Start a new conversation' }))
    expect(await screen.findByRole('button', { name: 'New conversation failed / Authentication required' })).toBeDefined()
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

  it('leaves a paused session to its Resume, and an asleep one to the Resume of its sandbox line', () => {
    const paused = render(<SleepCallout run={waiting({ paused: true })} />)
    expect(paused.container.textContent).toBe('')
    paused.unmount()
    render(<SleepCallout run={waiting({ asleep_since: since })} />)
    expect(screen.queryByText('Conversation not restored')).toBeNull()
    expect(screen.getByRole('button', { name: 'Resume' })).toBeDefined()
  })
})

describe('a Standard session whose agent is not running', () => {
  const exited = 'the agent exited with code 0'
  const shell = (fields: Parameters<typeof run>[0] = {}) =>
    record({ mode: 'tui', acp: false, state: 'waiting', reason: `agent not running: ${exited}`, conversation_error: exited, conversation_resumable: true, ...fields })
  const rowName = /^(Agent not running|Resume failed|New conversation failed)/
  const actions = () => screen.queryAllByRole('button').map((button) => button.textContent).filter((name) => !rowName.test(name ?? ''))
  const details = () => {
    const row = screen.getByRole('button', { name: rowName })
    fireEvent.click(row)
    return document.getElementById(row.getAttribute('aria-controls')!)!.textContent
  }
  const tone = () => document.querySelector('[data-slot="callout"]')!.getAttribute('data-tone')
  let identity = 0

  // A new identity drops every start, so each test begins with none under way.
  afterEach(() => act(() => useStore.setState({ identityKey: `terminal-${++identity}` })))

  function Live({ opensUp = false }: { opensUp?: boolean }) {
    const live = useStore((s) => s.runs.run_1)
    if (!live) return null
    return opensUp ? <Chat run={live} /> : <SleepCallout run={live} />
  }
  const seed = (fields: Parameters<typeof run>[0] = {}) => act(() => useStore.getState().upsertRun(shell(fields)))

  it('says why in plain words with Resume and Start a new conversation where Cloudfield can bring the conversation back, and that both end the shell', async () => {
    render(<Chat run={shell()} />)
    expect(screen.getByRole('button', { name: `Agent not running / ${exited}` })).toBeDefined()
    expect(tone()).toBe('needs-you')
    expect(actions()).toEqual(['Resume', 'Start a new conversation'])
    expect(await hintOn(screen.getByRole('button', { name: 'Resume' }))).toBe('Starts the agent on the conversation this session records; ends the shell')
    const text = details()
    expect(screen.getByText(exited).classList.contains('font-code')).toBe(false)
    expect(text).toContain('a message sent now waits until the agent starts')
    expect(text).toContain('Resume and Start a new conversation end this shell and any jobs it runs in the background.')
    expect(text).toContain('Resume starts the agent on the conversation it records. Start a new conversation starts the agent on a new one.')
    expect(text).not.toContain('resume command')
  })

  it('gets out of the way of a manual program only above the live terminal, not in Chat or while paused', () => {
    const view = render(<SleepCallout run={shell()} noComposer />)
    const show = (foregroundProgram: boolean) => act(() => useStore.getState().setTerminal('run_1', { connection: 'live', foregroundProgram }))
    show(true)
    expect(view.container.textContent).toBe('')
    view.rerender(<SleepCallout run={shell()} />)
    expect(details()).toContain('a message sent now waits until the agent starts')
    view.rerender(<SleepCallout run={shell({ paused: true })} noComposer />)
    expect(actions()).toEqual(['Resume'])
    view.rerender(<SleepCallout run={shell()} noComposer />)
    show(false)
    expect(actions()).toEqual(['Resume', 'Start a new conversation'])
  })

  it("offers no Resume where Cloudfield cannot bring the conversation back, with the server's reason and the agent's own command", () => {
    const why = `${exited}; Cloudfield has no resume command for pi`
    render(<SleepCallout run={shell({ conversation_error: why, conversation_resumable: undefined })} />)
    expect(screen.getByRole('button', { name: `Agent not running / ${why}` })).toBeDefined()
    expect(actions()).toEqual(['Start a new conversation'])
    const text = details()
    expect(text).toContain("If the agent recorded a conversation, its own resume command in the shell can open it.")
    expect(text).not.toContain('Cloudfield cannot reopen')
  })

  it("shows Resume under way, then the server's refusal where it was pressed, folded without its lead-in, with the buttons again", async () => {
    let refuse!: (err: Error) => void
    const resume = vi.spyOn(api, 'runResume').mockReturnValue(new Promise((_, reject) => { refuse = reject }))
    seed()
    render(<Live />)
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    expect(resume).toHaveBeenCalledWith('run_1')
    expect(await screen.findByText('Resuming…')).toBeDefined()
    expect(actions()).toEqual([])
    const refusal = "vim runs in the agent's terminal, and starting the agent would end it; quit it there first"
    await act(async () => refuse(new Error(`scheduler: invalid session state transition: ${refusal}`)))
    expect(screen.getByRole('button', { name: `Resume failed / ${refusal}` })).toBeDefined()
    expect(actions()).toEqual(['Resume', 'Start a new conversation'])
    const text = details()
    expect(text).toContain(`invalid session state transition: ${refusal}`)
    expect(text).toContain(exited)
    expect(screen.getByText(`invalid session state transition: ${refusal}`).classList.contains('font-code')).toBe(false)
  })

  it('keeps Resume under way until the record shows the agent runs', async () => {
    vi.spyOn(api, 'runResume').mockResolvedValue({})
    seed()
    const view = render(<Live />)
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    await waitFor(() => expect(api.runResume).toHaveBeenCalled())
    expect(await screen.findByText('Resuming…')).toBeDefined()
    act(() => useStore.getState().patchRun('run_1', { conversation_error: undefined, conversation_resumable: undefined }))
    expect(view.container.textContent).toBe('')
  })

  it('starts a new conversation only once the person confirms it, saying the shell ends and with no brief', async () => {
    const start = vi.spyOn(api, 'runConversation').mockResolvedValue({})
    seed()
    render(<Live />)
    fireEvent.click(screen.getByRole('button', { name: 'Start a new conversation' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Start a new conversation?' })
    expect(dialog.textContent).toContain("This ends the shell in the agent's terminal, with any jobs it runs, and starts the agent on a new conversation.")
    expect(dialog.textContent).toContain('is not told what the earlier one did')
    expect(dialog.textContent).toContain('Your files stay.')
    expect(dialog.textContent).toContain("The session's timeline keeps the earlier conversation's id")
    expect(dialog.textContent).not.toContain('brief of what the session did')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(start).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Start a new conversation' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Start a new conversation' }))
    await waitFor(() => expect(start).toHaveBeenCalledWith('run_1', 'new'))
    expect(await screen.findByText('Starting a new conversation…')).toBeDefined()
  })

  it("promises no earlier conversation's id where none may be recorded", async () => {
    render(<SleepCallout run={shell({ conversation_error: `${exited}; no conversation was recorded`, conversation_resumable: undefined })} />)
    fireEvent.click(screen.getByRole('button', { name: 'Start a new conversation' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Start a new conversation?' })
    expect(dialog.textContent).toContain('Your files stay.')
    expect(dialog.textContent).not.toContain('timeline')
  })

  it('stays while asleep, says so on its row, and offers Open the shell, which leaves the agent stopped, beside Resume', async () => {
    const wake = vi.spyOn(api, 'runWake').mockResolvedValue({})
    const resume = vi.spyOn(api, 'runResume')
    const view = render(<SleepCallout run={shell({ asleep_since: since, asleep_saved: true })} />)
    expect(screen.getByRole('button', { name: new RegExp(`^Agent not running / ${exited} / asleep since \\S`) })).toBeDefined()
    expect(actions()).toEqual(['Resume', 'Open the shell', 'Start a new conversation'])
    expect(await hintOn(screen.getByRole('button', { name: 'Open the shell' }))).toBe('Wakes the session to its shell; a session that has to start from its disk runs the agent on its recorded conversation')
    expect(details()).toMatch(/^.*Asleep since .*Resume wakes the session and starts the agent on the conversation it records\. Open the shell wakes the session to its shell; a session that has to start from its disk runs the agent on its recorded conversation\. Start a new conversation starts the agent on a new one\./s)
    view.unmount()
    render(<SleepCallout run={shell({ asleep_since: since, asleep_saved: true, conversation_resumable: undefined })} />)
    expect(actions()).toEqual(['Open the shell', 'Start a new conversation'])
    expect(await hintOn(screen.getByRole('button', { name: 'Open the shell' }))).toBe('Wakes the session to its shell; the agent stays stopped')
    expect(details()).toContain('Open the shell wakes the session to its shell; the agent stays stopped. ')
    fireEvent.click(screen.getByRole('button', { name: 'Open the shell' }))
    await waitFor(() => expect(wake).toHaveBeenCalledWith('run_1'))
    expect(resume).not.toHaveBeenCalled()
  })

  it('says a Resume of an asleep session wakes it first', async () => {
    vi.spyOn(api, 'runResume').mockReturnValue(new Promise(() => {}))
    seed({ asleep_since: since, asleep_saved: true })
    render(<Live />)
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    expect(await screen.findByText('Resuming… Waking the session, then starting the agent')).toBeDefined()
    act(() => useStore.getState().patchRun('run_1', { conversation_error: undefined }))
  })

  it('leaves a wake under way or failed to its own row, which does not say a message wakes it', async () => {
    const view = render(<SleepCallout run={shell({ asleep_since: since, waking: true, conversation_resumable: undefined })} />)
    expect(screen.getByText('Waking… Starting the container.')).toBeDefined()
    view.unmount()
    render(<SleepCallout run={shell({ asleep_since: since, wake_error: 'scheduler: disk full' })} />)
    const row = screen.getByRole('button', { name: 'Wake failed / scheduler: disk full' })
    expect(await hintOn(screen.getByRole('button', { name: 'Open the shell' }))).toBe('Wakes the session to its shell')
    expect(screen.queryByRole('button', { name: 'Resume' })).toBeNull()
    fireEvent.click(row)
    const text = document.getElementById(row.getAttribute('aria-controls')!)!.textContent
    expect(text).toContain('Open the shell to start it.')
    expect(text).not.toContain('Send a message')
  })

  it('stays while paused, in Chat and above the terminal, where only Resume shows until the session resumes', async () => {
    let answer!: () => void
    vi.spyOn(api, 'runResume').mockReturnValue(new Promise((resolve) => { answer = () => resolve({}) }))
    seed({ conversation_resumable: undefined, paused: true })
    const chat = render(<Live opensUp />)
    expect(actions()).toEqual(['Resume'])
    const text = details()
    expect(text).toContain('Resume only resumes the session, and this shell and its jobs keep running. Start a new conversation then starts the agent, which ends this shell and any jobs it runs in the background.')
    expect(text).not.toContain('Resume and Start a new conversation end this shell')
    chat.unmount()
    render(<Live />)
    expect(actions()).toEqual(['Resume'])
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    expect(await screen.findByText('Resuming…')).toBeDefined()
    // The un-pause can arrive before the answer; nothing after it changes the record.
    act(() => useStore.getState().patchRun('run_1', { paused: false }))
    await act(async () => answer())
    expect(actions()).toEqual(['Start a new conversation'])
  })

  it('says a Resume of a paused session whose conversation can come back ends the shell', () => {
    seed({ paused: true })
    render(<Live />)
    expect(details()).toContain('Resume and Start a new conversation end this shell and any jobs it runs in the background. Resume resumes the session and starts the agent on the conversation it records.')
  })

  it('shows a member who cannot steer the state and why, in a quiet tone, with no button', () => {
    useStore.setState({ info: { member: { id: 'mem_viewer', role: 'viewer' } } } as never)
    render(<SleepCallout run={shell()} />)
    expect(actions()).toEqual([])
    expect(tone()).toBe('paused')
    const text = details()
    expect(text).toContain('A member who may steer the session can start the agent again.')
    expect(text).not.toContain('end this shell')
  })
})

describe('the sandbox line of an open session with no sandbox', () => {
  const failure = 'start the session\'s sandbox: setup script exited with code 1'
  const none = (fields: Parameters<typeof run>[0] = {}) => record({ state: 'waiting', sandbox: { state: 'none', error: failure }, ...fields })

  afterEach(() => vi.useRealTimers())

  it('names the step a start is at, and after 10 seconds how long it has taken', () => {
    vi.useFakeTimers()
    const view = render(<Chat run={record({ sandbox: { state: 'starting', step: 'Running setup' } })} />)
    expect(view.container.textContent).toBe('Running setup…')
    act(() => vi.advanceTimersByTime(9_000))
    expect(view.container.textContent).toBe('Running setup…')
    act(() => vi.advanceTimersByTime(3_000))
    expect(view.container.textContent).toBe('Running setup… / 12s')
    // A view that shows the line again keeps counting from the same start.
    view.unmount()
    const again = render(<SleepCallout run={record({ sandbox: { state: 'starting', step: 'Reopening the conversation' } })} />)
    expect(again.container.textContent).toBe('Reopening the conversation… / 12s')
  })

  it("shows a failed start's real error, and Retry, which starts a new sandbox", async () => {
    const resume = vi.spyOn(api, 'runResume').mockReturnValue(new Promise(() => {}))
    render(<Chat run={none()} />)
    const row = screen.getByRole('button', { name: `Sandbox did not start / ${failure}` })
    expect(screen.queryByRole('button', { name: 'Close' })).toBeNull()
    fireEvent.click(row)
    expect(document.getElementById(row.getAttribute('aria-controls')!)!.textContent).toContain('a message sent now waits until one is up')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(resume).toHaveBeenCalledWith('run_1')
    expect(await screen.findByText('Retrying… Starting a new sandbox.')).toBeDefined()
  })

  it('says what a start waits for and that it begins by itself, with Retry to try now', () => {
    render(<Chat run={none({ sandbox: { state: 'none', error: 'too little disk', waits_for_room: true } })} />)
    const row = screen.getByRole('button', { name: 'Waiting for room / too little disk' })
    fireEvent.click(row)
    expect(document.getElementById(row.getAttribute('aria-controls')!)!.textContent).toContain('The sandbox starts by itself once the server has room. Until then nothing runs in this session, and a message you send waits. Retry tries now.')
    expect(screen.getByRole('button', { name: 'Retry' })).toBeDefined()
  })

  it('keeps a refused Retry beside the start error', async () => {
    vi.spyOn(api, 'runResume').mockRejectedValue(new Error('run.resume: live session limit reached: 3 of 3'))
    render(<SleepCallout run={none()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    const row = await screen.findByRole('button', { name: 'Retry failed / live session limit reached: 3 of 3' })
    fireEvent.click(row)
    expect(document.getElementById(row.getAttribute('aria-controls')!)!.textContent).toContain(failure)
  })

  it('brings Retry back when the retried start fails again before this page saw it begin', async () => {
    vi.spyOn(api, 'runResume').mockResolvedValue({})
    const view = render(<SleepCallout run={none()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('Retrying… Starting a new sandbox.')).toBeDefined()
    // The new failure can read the same as the last one; only the sandbox record is new.
    view.rerender(<SleepCallout run={none()} />)
    expect(await screen.findByRole('button', { name: `Sandbox did not start / ${failure}` })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeDefined()
  })

  it('offers Close session on a session a resume reopened, which ends it again as it had ended', async () => {
    const closed = vi.spyOn(api, 'runClose').mockResolvedValue(run({ id: 'run_1', status: 'merged' }))
    render(<SleepCallout run={none({ sandbox: { state: 'none', error: failure, ended_before: 'merged' } })} />)
    fireEvent.click(screen.getByRole('button', { name: /^Sandbox did not start/ }))
    expect(screen.getByText(/Close session ends it again as merged, as it was before it was resumed\./)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Close session' }))
    await waitFor(() => expect(closed).toHaveBeenCalledWith('run_1', 'abandoned'))
    await waitFor(() => expect(useStore.getState().runs.run_1?.status).toBe('merged'))
  })

  it('offers Close session beside Resume on a kept sandbox a resume could not wake', () => {
    render(<SleepCallout run={record({ asleep_since: since, wake_error: 'scheduler: disk full', sandbox: { state: 'asleep', ended_before: 'completed' } })} />)
    fireEvent.click(screen.getByRole('button', { name: 'Wake failed / scheduler: disk full' }))
    expect(screen.getByText(/Close session ends it again as completed, as it was before it was resumed\./)).toBeDefined()
    for (const name of ['Resume', 'Close session']) expect(screen.getByRole('button', { name })).toBeDefined()
  })

  it('offers no button to a member who cannot steer, and says who can retry', () => {
    useStore.setState({ info: { member: { id: 'mem_viewer', role: 'viewer' } } } as never)
    render(<SleepCallout run={none({ sandbox: { state: 'none', error: failure, ended_before: 'merged' } })} />)
    fireEvent.click(screen.getByRole('button', { name: /^Sandbox did not start/ }))
    expect(screen.getByText(/A member who may steer the session can retry\./)).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Close session' })).toBeNull()
  })

  it('gives a session with no sandbox its own row with Resume where no message box is on screen', async () => {
    const resume = vi.spyOn(api, 'runResume').mockResolvedValue({})
    const gone = none({ mode: 'tui', acp: false, sandbox: { state: 'none', released_at: since } })
    const beside = render(<Chat run={gone} />)
    expect(beside.container.textContent).toBe('')
    beside.unmount()
    render(<SleepCallout run={gone} noComposer />)
    const row = screen.getByRole('button', { name: /^No sandbox since / })
    expect(row.querySelector('time')!.getAttribute('datetime')).toBe(since)
    fireEvent.click(row)
    expect(document.getElementById(row.getAttribute('aria-controls')!)!.textContent).toBe('The session has no sandbox. Resume starts a new one on its branch.')
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    await waitFor(() => expect(resume).toHaveBeenCalledWith('run_1'))
  })

  it('gives a session an older server parked at its disk limit the row of any session with no sandbox, never Retry', async () => {
    const resume = vi.spyOn(api, 'runResume').mockResolvedValue({})
    render(<SleepCallout run={none({ mode: 'tui', acp: false, state: 'needs-you', reason: 'disk limit: 33.0 GB of 32.0 GB', sandbox: { state: 'none', released_at: since } })} noComposer />)
    expect(screen.getByRole('button', { name: /^No sandbox since / })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    await waitFor(() => expect(resume).toHaveBeenCalledWith('run_1'))
  })

  it("leaves a Standard session's agent callout, whose New conversation needs a sandbox, to the header's Resume", () => {
    const view = render(<SleepCallout run={none({ mode: 'tui', acp: false, conversation_error: 'the agent exited with code 0', conversation_resumable: true, sandbox: { state: 'none' } })} />)
    expect(view.container.textContent).toBe('')
  })
})

describe('the sandbox line of a session whose end is removing its sandbox', () => {
  const back = ' Resume comes back when Cloudfield is done.'

  beforeEach(() => {
    useStore.setState({ info: { member: { id: 'mem_admin', role: 'admin' }, features: ['sandbox'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } } as never)
  })

  it('names the step an end is at and where the work goes, on an open session, an asleep one and one already ended, and that Resume comes back', () => {
    for (const [fields, said] of [
      [{ sandbox: { state: 'ending', step: 'Saving work' } }, `Closing… Saving work to cloudfield/run-1-checkout.${back}`],
      [{ asleep_since: since, sandbox: { state: 'ending', step: 'Saving work' } }, `Closing… Saving work to cloudfield/run-1-checkout.${back}`],
      [{ status: 'completed', sandbox: { state: 'ending', step: 'Removing the sandbox' } }, `Closing… Removing the sandbox.${back}`],
      [{ status: 'abandoned', sandbox: { state: 'ending', step: 'Waiting to save earlier work' } }, 'Closing… Waiting to save earlier work.'],
    ] as const) {
      const view = render(<SleepCallout run={record(fields)} noComposer />)
      expect(view.container.textContent).toBe(said)
      expect(screen.queryByRole('button')).toBeNull()
      view.unmount()
    }
    render(<SleepCallout run={record({ sandbox: { state: 'ending', step: 'Saving work' } })} />)
    expect(screen.getByText('cloudfield/run-1-checkout').tagName).toBe('CODE')
  })

  it('promises no Resume to a member who cannot steer the session, nor for a Background one', () => {
    useStore.setState({ info: { member: { id: 'mem_viewer', role: 'viewer' }, features: ['sandbox'] } } as never)
    const view = render(<SleepCallout run={record({ status: 'completed', sandbox: { state: 'ending', step: 'Removing the sandbox' } })} />)
    expect(view.container.textContent).toBe('Closing… Removing the sandbox.')
    view.unmount()
    useStore.setState({ info: { member: { id: 'mem_admin', role: 'admin' }, features: ['sandbox'] } } as never)
    const headless = render(<SleepCallout run={record({ status: 'completed', mode: 'headless', sandbox: { state: 'ending', step: 'Removing the sandbox' } })} />)
    expect(headless.container.textContent).toBe('Closing… Removing the sandbox.')
  })

  it('counts how long the end takes after 10 seconds', () => {
    vi.useFakeTimers()
    try {
      // The page forgets when it saw an end once the session leaves it; an earlier case's end must not count here.
      useStore.setState({ runs: {} })
      render(<SleepCallout run={record({ status: 'completed', sandbox: { state: 'ending', step: 'Removing the sandbox' } })} />)
      act(() => vi.advanceTimersByTime(12_000))
      expect(screen.getByText(/^Closing… Removing the sandbox/).textContent).toBe(`Closing… Removing the sandbox / 12s.${back}`)
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows the error and the next try of an end that waits after a failed step', () => {
    const now = Date.parse('2026-08-14T10:00:00Z')
    vi.useFakeTimers({ now })
    try {
      const at = '2026-08-14T10:05:00Z'
      const view = render(<SleepCallout run={record({ sandbox: { state: 'ending', step: 'Waiting for memory to save work', error: 'not enough memory to boot the VM', retry_at: at } })} />)
      const time = view.container.querySelector('time')!
      expect(time.getAttribute('dateTime')).toBe(at)
      expect(view.container.textContent).toBe(`Closing… Waiting for memory to save work. The last try did not work: not enough memory to boot the VM. Cloudfield tries again at ${time.textContent}.${back}`)
      view.unmount()
      const ended = render(<SleepCallout run={record({ status: 'abandoned', sandbox: { state: 'ending', step: 'Removing the sandbox', error: 'device busy', retry_at: '2026-08-14T09:59:00Z' } })} />)
      expect(ended.container.textContent).toBe('Closing… Removing the sandbox. The last try did not work: device busy. Cloudfield tries again soon.')
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('the sandbox line of an open session whose sandbox is being released', () => {
  beforeEach(() => {
    useStore.setState({ info: { member: { id: 'mem_admin', role: 'admin' }, features: ['sandbox'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } } as never)
  })

  it('says the sandbox is being freed, at which step and where the work goes, and beside a message box offers no Resume of its own', () => {
    for (const [fields, said] of [
      [{ sandbox: { state: 'releasing', step: 'Saving work' } }, 'Freeing the sandbox: saving work to cloudfield/run-1-checkout.'],
      [{ mode: 'tui', acp: false, asleep_since: since, sandbox: { state: 'releasing', step: 'Removing the sandbox' } }, 'Freeing the sandbox: work saved to cloudfield/run-1-checkout, removing the sandbox.'],
    ] as const) {
      const view = render(<SleepCallout run={record(fields)} />)
      expect(view.container.textContent).toBe(said)
      expect(screen.getByRole('status', { name: 'Freeing the sandbox' })).toBeDefined()
      expect(screen.queryByRole('button')).toBeNull()
      view.unmount()
    }
  })

  it('offers Resume on the line where no message box is on screen', () => {
    const resume = vi.spyOn(api, 'runResume').mockReturnValue(new Promise(() => {}))
    render(<SleepCallout run={record({ mode: 'tui', acp: false, sandbox: { state: 'releasing', step: 'Saving work' } })} noComposer />)
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    expect(resume).toHaveBeenCalledWith('run_1')
  })

  it('shows the error and the next try of a release that waits after a failed step, with no spinner', () => {
    vi.useFakeTimers({ now: Date.parse('2026-08-14T10:00:00Z') })
    try {
      const view = render(<SleepCallout run={record({ sandbox: { state: 'releasing', step: 'Removing the sandbox', error: 'device busy', retry_at: '2026-08-14T09:59:00Z' } })} />)
      expect(view.container.textContent).toBe('Freeing the sandbox: work saved to cloudfield/run-1-checkout, removing the sandbox. The last try did not work: device busy. Next try soon.')
      expect(screen.queryByRole('status')).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })
})
