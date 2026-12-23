import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { CloseConfirmation, CloseWarningLines, CloseWarnings } from '@/components/close-warnings'
import { Check } from '@/components/icons'
import { toast } from 'sonner'
import { api } from '@/lib/api'
import { runCommands, useCommandRunner } from '@/lib/commands'
import type { CloseWarning } from '@/lib/types'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, run, serverInfo } from '@/test/fixtures'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  const actual = await vi.importActual<typeof import('@/lib/api')>('@/lib/api')
  return { ...actual, api: fakeApi() }
})
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn(), info: vi.fn(), dismiss: vi.fn() } }))

function MarkComplete() {
  const perform = useCommandRunner()
  const record = useStore((s) => s.runs.run_1)!
  const complete = runCommands({
    run: record,
    paused: false,
    cap: { hasMethod: () => true, hasLocal: () => false, hasWS: () => true },
    members: { [alice.id]: alice },
    self: { id: alice.id, role: alice.role },
  }).find((command) => command.id === 'complete')!
  return <button onClick={() => void perform(complete)}>Mark complete</button>
}

beforeEach(() => {
  vi.mocked(api.runReview).mockClear()
  vi.mocked(api.runCloseCheck).mockClear()
  vi.mocked(toast.info).mockClear()
  useStore.setState({
    info: { ...serverInfo, member: alice },
    runs: { run_1: toRecord(run({ id: 'run_1', status: 'needs-attention', state: 'finished', reason: 'agent reported success', review: 'ready' })) },
    predicting: {},
    closeConfirmation: null,
    closeChecking: {},
  })
  vi.mocked(api.runCloseCheck).mockResolvedValueOnce([{ run_id: 'run_1', warnings: [
    { kind: 'unmerged_work', detail: 'Commits on aether/run-1 are not merged into main. The branch stays; merge it or open a pull request' },
    { kind: 'protected', detail: 'Protected: only its owner or an admin can steer, message or close it' },
  ] }])
})

describe('Mark complete with close warnings', () => {
  it('asks first, listing each warning, and runs only on Close anyway', async () => {
    render(<><MarkComplete /><CloseConfirmation /></>)
    fireEvent.click(screen.getByRole('button', { name: 'Mark complete' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Close this session anyway?' })
    expect(dialog.textContent).toContain('Commits on aether/run-1 are not merged into main. The branch stays; merge it or open a pull request.')
    expect(dialog.textContent).toContain('Mark complete: records it as completed and closes the session.')
    expect(dialog.textContent).toContain('Protected. You can still close it as its owner.')
    expect(dialog.textContent!.indexOf('Commits on')).toBeLessThan(dialog.textContent!.indexOf('Protected.'))
    expect(screen.getByRole('button', { name: 'Cancel' }).className).toContain('focus:outline-accent')
    expect([...screen.getByRole('button', { name: 'Cancel' }).parentElement!.querySelectorAll('button')].map((b) => b.textContent)).toEqual(['Cancel', 'Close anyway'])
    expect(screen.getByRole('button', { name: 'Cancel' }).parentElement!.className).not.toContain('flex-col-reverse')
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Cancel' }))
    expect(api.runReview).not.toHaveBeenCalled()
    expect(useStore.getState().runs.run_1.review).toBe('ready')
    fireEvent.click(screen.getByRole('button', { name: 'Close anyway' }))
    await waitFor(() => expect(api.runReview).toHaveBeenCalledWith('run_1', 'complete'))
    expect(api.runCloseCheck).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })

  it('does nothing on Cancel', async () => {
    render(<><MarkComplete /><CloseConfirmation /></>)
    fireEvent.click(screen.getByRole('button', { name: 'Mark complete' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.runReview).not.toHaveBeenCalled()
  })

  it('checks once while a second press waits on the first', async () => {
    render(<><MarkComplete /><CloseConfirmation /></>)
    fireEvent.click(screen.getByRole('button', { name: 'Mark complete' }))
    fireEvent.click(screen.getByRole('button', { name: 'Mark complete' }))
    await screen.findByRole('alertdialog')
    expect(api.runCloseCheck).toHaveBeenCalledTimes(1)
    expect(api.runCloseCheck).toHaveBeenCalledWith(['run_1'], 'completed')
  })

  it('drops the close when the session changed during a slow check, such as after Not yet', async () => {
    vi.mocked(api.runCloseCheck).mockReset()
    const answer = Promise.withResolvers<{ run_id: string; warnings: [] }[]>()
    vi.mocked(api.runCloseCheck).mockReturnValueOnce(answer.promise)
    render(<><MarkComplete /><CloseConfirmation /></>)
    fireEvent.click(screen.getByRole('button', { name: 'Mark complete' }))
    act(() => useStore.setState((s) => ({ runs: { run_1: { ...s.runs.run_1!, review: '' } } })))
    await act(async () => answer.resolve([{ run_id: 'run_1', warnings: [] }]))
    await waitFor(() => expect(toast.info).toHaveBeenCalledWith('The session changed while its close was being checked, so it was not closed'))
    expect(api.runReview).not.toHaveBeenCalled()
  })

  it('drops Close anyway when the session changed since the warnings were shown', async () => {
    render(<><MarkComplete /><CloseConfirmation /></>)
    fireEvent.click(screen.getByRole('button', { name: 'Mark complete' }))
    await screen.findByRole('alertdialog')
    act(() => useStore.setState((s) => ({ runs: { run_1: { ...s.runs.run_1!, status: 'running', state: 'working' } } })))
    fireEvent.click(screen.getByRole('button', { name: 'Close anyway' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.runReview).not.toHaveBeenCalled()
    expect(toast.info).toHaveBeenCalled()
  })

  it('drops Close anyway after a later success report with the same status, review and state', async () => {
    render(<><MarkComplete /><CloseConfirmation /></>)
    fireEvent.click(screen.getByRole('button', { name: 'Mark complete' }))
    await screen.findByRole('alertdialog')
    act(() => useStore.setState((s) => ({ runs: { run_1: { ...s.runs.run_1!, status_seq: s.runs.run_1!.status_seq + 2 } } })))
    fireEvent.click(screen.getByRole('button', { name: 'Close anyway' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.runReview).not.toHaveBeenCalled()
    expect(toast.info).toHaveBeenCalledWith('The session changed while its close was being checked, so it was not closed')
  })

  it('asks anyway when the check does not answer in time, and lets a later press check again', async () => {
    vi.useFakeTimers()
    try {
      vi.mocked(api.runCloseCheck).mockReset()
      vi.mocked(api.runCloseCheck).mockReturnValueOnce(new Promise(() => {}))
      render(<><MarkComplete /><CloseConfirmation /></>)
      fireEvent.click(screen.getByRole('button', { name: 'Mark complete' }))
      await act(async () => vi.advanceTimersByTime(15_000))
      expect(screen.getByRole('alert').textContent).toBe('Could not check what closing affects: the server did not answer within 15 seconds')
      expect(useStore.getState().closeChecking).toEqual({})
    } finally {
      vi.useRealTimers()
    }
  })

  it('keeps the open confirmation when another session\'s check answers later', async () => {
    render(<><MarkComplete /><CloseConfirmation /></>)
    fireEvent.click(screen.getByRole('button', { name: 'Mark complete' }))
    await screen.findByRole('alertdialog')
    const shown = useStore.getState().closeConfirmation
    act(() => useStore.getState().openCloseConfirmation({ check: { run_id: 'run_2', warnings: [] }, asked: '', outcome: 'completed',
      command: { id: 'complete', label: 'Mark complete', Icon: Check, perform: () => {} } }))
    expect(useStore.getState().closeConfirmation).toBe(shown)
  })

  it('drops the confirmation when its run is gone', async () => {
    render(<CloseConfirmation />)
    act(() => useStore.setState({ runs: {}, closeConfirmation: { check: { run_id: 'run_1', warnings: [{ kind: 'protected', detail: 'Protected' }] }, asked: '', outcome: 'completed', command: { id: 'complete', label: 'Mark complete', Icon: Check, perform: () => {} } } }))
    await waitFor(() => expect(useStore.getState().closeConfirmation).toBeNull())
  })
})

describe('CloseWarnings', () => {
  it('reads several pull requests of one session as one line of numbers', () => {
    render(<CloseWarnings run={useStore.getState().runs.run_1!} onLeave={() => {}} check={{ run_id: 'run_1', warnings: [61, 62, 63].map((n) => ({
      kind: 'pull_request' as const, detail: `Pull request acme/shop#${n} was open, not merged, when Aether last checked 2026-11-03T18:20:00Z`,
      url: `https://github.com/acme/shop/pull/${n}`, number: n, observed_at: '2026-11-03T18:20:00Z' })) }} />)
    const items = within(screen.getByRole('list', { name: 'What closing affects' })).getAllByRole('listitem')
    expect(items).toHaveLength(1)
    expect(items[0]!.textContent).toMatch(/^3 pull requests were open when Cloudfield last checked .+: acme\/shop#61, acme\/shop#62 and acme\/shop#63\. Closing leaves them open\.$/)
    expect(screen.getByRole('link', { name: 'acme/shop#62' }).getAttribute('href')).toBe('https://github.com/acme/shop/pull/62')
  })

  it('nests each subsession\'s own warnings under its name and names mail senders', () => {
    useStore.setState({ runs: { ...useStore.getState().runs, run_2: toRecord(run({ id: 'run_2', title: 'Worker' })), run_3: toRecord(run({ id: 'run_3', title: 'Watcher' })) } })
    render(<CloseWarnings run={useStore.getState().runs.run_1!} onLeave={() => {}} check={{ run_id: 'run_1', warnings: [
      { kind: 'messages', detail: '2 messages from run_3 (Watcher)', count: 2, run_ids: ['run_3'] },
      { kind: 'subsessions', detail: '1 subsession close with it: run_2 (Worker)', count: 1, run_ids: ['run_2'] },
      { kind: 'pull_request', detail: 'Pull request acme/shop#9 was open', url: 'https://github.com/acme/shop/pull/9', number: 9, observed_at: '2026-11-03T18:20:00Z', subsession: 'run_2' },
      { kind: 'awaited', detail: 'Waiting for it to finish: run_3 (Watcher)', run_ids: ['run_3'], subsession: 'run_2' },
    ] }} />)
    const items = within(screen.getByRole('list', { name: 'What closing affects' })).getAllByRole('listitem').map((li) => li.textContent)
    expect(items[1]).toMatch(/^1 subsession is still open\. Closing stops it\.Worker.*Pull request acme\/shop#9 was open when Cloudfield last checked .+\. Closing leaves it open\.Watcher is waiting for it to finish\. Closing wakes it with its outcome\.$/)
    expect(items[0]).toBe('2 messages from Watcher are unread or arrived in the last 30 minutes. Closing means the agent never reads any still unread.')
    // A long session name wraps inside the line instead of pushing the dialog wider.
    expect(screen.getAllByRole('button', { name: 'Watcher' })[0]!.className).toMatch(/\bwhitespace-normal\b.*\bwrap-anywhere\b/)
    expect(screen.getByRole('time').getAttribute('datetime')).toBe('2026-11-03T18:20:00Z')
  })

  const lines = (warnings: CloseWarning[], closed?: boolean) => {
    useStore.setState({ runs: { run_2: toRecord(run({ id: 'run_2', title: 'Worker' })), run_3: toRecord(run({ id: 'run_3', title: 'Watcher' })) } })
    const { container, unmount } = render(<CloseWarningLines check={{ run_id: 'run_1', warnings }} run={undefined} onLeave={() => {}} closed={closed} />)
    const text = container.textContent
    unmount()
    return text
  }

  it.each<[string, CloseWarning, string]>([
    ['unmerged work', { kind: 'unmerged_work', detail: 'Commits on cloudfield/run-1 are not merged into main. The branch stays; merge it or open a pull request' },
      'Commits on cloudfield/run-1 are not merged into main. The branch stays; merge it or open a pull request.'],
    ['a merged check that ran out of time', { kind: 'unmerged_work', unconfirmed: true, detail: 'Could not confirm in time that commits on cloudfield/run-1 are merged into main. The branch stays. Check again' },
      'Could not confirm in time that commits on cloudfield/run-1 are merged into main. The branch stays. Check again.'],
    ['an unpublished branch', { kind: 'unpublished', detail: 'Branch cloudfield/run-1 is not published: git push: exit status 1. Open the session to publish it again' },
      'Branch cloudfield/run-1 is not published: git push: exit status 1. Open the session to publish it again.'],
    ['a kept checkout', { kind: 'unpublished', detail: 'Checkout kept for branch cloudfield/run-1: a stash. Resume the session to save what it holds, or discard it and lose that work' },
      'Checkout kept for branch cloudfield/run-1: a stash. Resume the session to save what it holds, or discard it and lose that work.'],
    ['a pull request', { kind: 'pull_request', detail: '', url: 'https://github.com/acme/shop/pull/9', number: 9 },
      'Pull request acme/shop#9 was open when Cloudfield last checked. Closing leaves it open.'],
    ['mail, some from sessions the viewer cannot reach', { kind: 'messages', detail: '', count: 3, run_ids: ['run_2', 'run_3'], other_sessions: 1 },
      '3 messages from Worker, Watcher and 1 other session are unread or arrived in the last 30 minutes. Closing means the agent never reads any still unread.'],
    ['waiting sessions', { kind: 'awaited', detail: '', run_ids: ['run_2', 'run_3'] },
      'Worker and Watcher are waiting for it to finish. Closing wakes them with its outcome.'],
    ['only a waiting session the viewer cannot reach', { kind: 'awaited', detail: '', run_ids: [], other_sessions: 1 },
      '1 other session is waiting for it to finish. Closing wakes it with its outcome.'],
    ['open and ended subsessions', { kind: 'subsessions', detail: '', count: 2, run_ids: ['run_2', 'run_3'], ended_run_ids: ['run_3'], other_sessions: 1 },
      '2 subsessions are still open. Closing stops them.Worker1 other sessionEnded subsessions with open work:Watcher'],
    ['a finished subsession that stays open', { kind: 'kept_subsessions', detail: '', count: 1, run_ids: ['run_2'] },
      'Worker stays open after this close. Its page says why.'],
    ['a finished subsession in the session\'s VM', { kind: 'beside_subsessions', detail: '', count: 1, run_ids: ['run_2'] },
      "Worker runs in this session's VM and ends with it. Files that are not committed go to its branch, and files git ignores are deleted."],
    ['protection', { kind: 'protected', detail: 'Protected: only its owner or an admin can steer, message or close it' },
      'Protected: only its owner or an admin can steer, message or close it.'],
  ])('words %s in one line', (_, warning, line) => {
    expect(lines([warning])).toBe(line)
  })

  it('says nothing of closing for a session already closed', () => {
    expect(lines([
      { kind: 'pull_request', detail: '', url: 'https://github.com/acme/shop/pull/9', number: 9 },
      { kind: 'awaited', detail: '', run_ids: ['run_3'] },
      { kind: 'subsessions', detail: '', count: 1, run_ids: ['run_2'], ended_run_ids: [] },
    ], true)).toBe('Pull request acme/shop#9 was open when Cloudfield last checked.Watcher is waiting for it to finish.Open subsessions:Worker')
  })

  it('shows the real error when the check failed', () => {
    render(<CloseWarningLines check={{ run_id: 'run_1', warnings: [], error: { code: 0, message: 'store: database is locked' } }} run={undefined} onLeave={() => {}} />)
    expect(screen.getByText('Could not check: store: database is locked')).toBeTruthy()
  })
})
