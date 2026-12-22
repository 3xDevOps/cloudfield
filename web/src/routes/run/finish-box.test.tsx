import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { CloseConfirmation } from '@/components/close-warnings'
import { api, ApiError } from '@/lib/api'
import type { CloseWarning, Run } from '@/lib/types'
import { trackPullRequest } from '@/routes/diff/publish-pr'
import { FinishBox } from '@/routes/run/finish-box'
import { useRecordedPullRequestReads } from '@/routes/run/session-pull-requests'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, bob, run, serverInfo } from '@/test/fixtures'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  const actual = await vi.importActual<typeof import('@/lib/api')>('@/lib/api')
  return { ...actual, api: fakeApi() }
})
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn(), info: vi.fn(), dismiss: vi.fn() } }))

const reported = (over: Partial<Run> = {}) =>
  run({ status: 'needs-attention', state: 'finished', reason: 'agent reported success', review: 'ready', status_seq: 4, branch: 'cloudfield/run_1', base_branch: 'main', ...over })

function seed(over: Partial<Run> = {}, more: Run[] = []) {
  const records = [reported(over), ...more].map((r) => toRecord(r))
  useStore.setState({
    info: { ...serverInfo, member: alice, features: [...(serverInfo.features ?? []), 'sandbox'] },
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    members: { [alice.id]: alice, [bob.id]: bob },
    runs: Object.fromEntries(records.map((record) => [record.id, record])),
    predicting: {},
    closeConfirmation: null,
    route: { name: 'run', params: { runId: 'run_1' } },
  })
}

function Box() {
  const record = useStore((s) => s.runs.run_1)
  return record ? <FinishBox run={record} /> : null
}

const box = () => screen.queryByRole('region', { name: 'Finish' })
const button = (name: string | RegExp) => screen.getByRole('button', { name })

const unmerged: CloseWarning = { kind: 'unmerged_work', detail: 'Commits on cloudfield/run_1 are not merged into main' }
const openPR: CloseWarning = { kind: 'pull_request', url: 'https://github.com/acme/shop/pull/412', number: 412, observed_at: '2026-08-14T10:00:00Z', detail: 'Pull request acme/shop#412 was open, not merged, when Cloudfield last checked 2026-08-14T10:00:00Z' }

function checks(...answers: { warnings?: CloseWarning[]; merged?: boolean; error?: string }[]) {
  const mock = vi.mocked(api.runCloseCheck)
  mock.mockReset()
  const answer = ({ warnings = [], merged = false, error }: (typeof answers)[number]) => async (ids: string[]) =>
    ids.map((run_id) => ({ run_id, warnings, merged_pull_request: merged, ...(error && { error: { code: -32000, message: error } }) }))
  answers.slice(0, -1).forEach((a) => mock.mockImplementationOnce(answer(a)))
  mock.mockImplementation(answer(answers.at(-1) ?? {}))
}

beforeEach(() => {
  vi.mocked(api.runReview).mockClear()
  vi.mocked(api.runClose).mockClear()
  vi.mocked(api.runArchive).mockClear()
  vi.mocked(api.runResume).mockClear()
  vi.mocked(toast.error).mockClear()
  vi.mocked(toast.info).mockClear()
  checks({})
})

describe('FinishBox', () => {
  it('shows nothing on a working session', () => {
    seed({ status: 'running', state: 'working', review: '' })
    render(<Box />)
    expect(box()).toBeNull()
  })

  it('leads with the fact and marks complete when nothing is unmerged', async () => {
    seed()
    vi.mocked(api.workspaceTimeline).mockResolvedValueOnce({
      events: [{ id: 'ev_1', seq: 1, time: '2026-08-14T10:00:00Z', workspace_id: 'wsp_1', run_id: 'run_1', actor_id: '', type: 'workspace.timeline', payload: { kind: 'report', outcome: 'success', summary: 'checkout rewritten and tested' } }],
      next_seq: 2,
      more: false,
    })
    render(<Box />)
    expect(button('Checking…')).toHaveProperty('disabled', true)
    const complete = await screen.findByRole('button', { name: 'Mark complete' })
    expect(box()?.textContent).toContain('Finished / ready for review')
    await waitFor(() => expect(box()?.textContent).toContain('checkout rewritten and tested'))
    expect(document.getElementById(complete.getAttribute('aria-describedby') ?? '')?.textContent).toBe('Mark complete commits any uncommitted files to cloudfield/run_1, closes the session and removes its sandbox with the files git ignores. The branch stays; Resume starts a new sandbox on it.')
    expect(document.activeElement).not.toBe(complete)
    fireEvent.click(complete)
    await waitFor(() => expect(api.runReview).toHaveBeenCalledWith('run_1', 'complete'))
  })

  it('waits for the server’s end, then says where the work is', async () => {
    seed()
    const answer = Promise.withResolvers<Run>()
    vi.mocked(api.runReview).mockReturnValueOnce(answer.promise)
    render(<Box />)
    fireEvent.click(await screen.findByRole('button', { name: 'Mark complete' }))
    await waitFor(() => expect(button('Closing…')).toHaveProperty('disabled', true))
    expect(useStore.getState().runs.run_1).toMatchObject({ review: 'ready', status: 'needs-attention' })
    act(() => useStore.getState().patchRun('run_1', { sandbox: { state: 'ending', step: 'Saving work' } }))
    expect(box()).toBeNull()
    await act(async () => answer.resolve(reported({ sandbox: { state: 'ending', step: 'Saving work' } })))
    act(() => useStore.getState().patchRun('run_1', { status: 'completed', state: '', review: 'accepted', finished_at: '2026-08-14T10:20:00Z', last_commit: '9f3c2a1b7d4e', sandbox: { state: 'none', released_at: '2026-08-14T10:20:05Z' } }))
    expect(box()?.textContent).toMatch(/^Marked complete .* \/ Work is on cloudfield\/run_1 at 9f3c2a1b\./)
    expect(within(box()!).getByText('cloudfield/run_1').tagName).toBe('CODE')
    expect(within(box()!).getByText('9f3c2a1b').tagName).toBe('CODE')
  })

  it('steps aside for the whole end of an ended session, but not while its end waits and Resume takes it over', () => {
    seed({ status: 'abandoned', state: '', review: '', finished_at: '2026-08-14T10:20:00Z', sandbox: { state: 'ending', step: 'Removing the sandbox' } })
    render(<Box />)
    expect(box()).toBeNull()
    act(() => useStore.getState().patchRun('run_1', { sandbox: { state: 'ending', step: 'Waiting to save earlier work' } }))
    expect(box()?.textContent).toMatch(/^Closed without merging/)
  })

  it('offers Resume, never filled, beside the close of a session whose sandbox is gone', async () => {
    seed({ sandbox: { state: 'none', released_at: '2026-08-14T10:10:00Z' } })
    render(<Box />)
    await screen.findByRole('button', { name: 'Mark complete' })
    const resume = button('Resume')
    expect(resume.className).not.toContain('bg-action')
    fireEvent.click(resume)
    await waitFor(() => expect(api.runResume).toHaveBeenCalledWith('run_1'))
    act(() => useStore.getState().patchRun('run_1', { sandbox: { state: 'awake' } }))
    expect(screen.queryByRole('button', { name: 'Resume' })).toBeNull()
  })

  it('shows a session with no recorded review, which the sidebar lists as Finished: review, without a Review later that would do nothing', async () => {
    seed({ review: undefined })
    render(<Box />)
    expect(await screen.findByRole('button', { name: 'Mark complete' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Review later' })).toBeNull()
  })

  it('still warns of a subsession’s unmerged work when the session’s own pull request merged', async () => {
    checks({ merged: true, warnings: [unmerged, { kind: 'subsessions', detail: '1 subsession closes with it: run_2', run_ids: ['run_2'], count: 1 }, { ...unmerged, subsession: 'run_2' }] })
    seed({}, [run({ id: 'run_2', title: 'Write the backoff test', parent_run_id: 'run_1', status: 'running', state: 'working' })])
    render(<><Box /><CloseConfirmation /></>)
    fireEvent.click(await screen.findByRole('button', { name: 'Close anyway…' }))
    expect(box()?.textContent).toContain('Write the backoff testCommits on cloudfield/run_1 are not merged into main')
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Close this session anyway?' })).getByRole('button', { name: 'Close anyway' }))
    await waitFor(() => expect(api.runClose).toHaveBeenCalledWith('run_1', 'merged'))
  })

  it('does not record a merged close while another pull request of the session is open', async () => {
    checks({ merged: true, warnings: [openPR] })
    seed()
    render(<Box />)
    fireEvent.click(await screen.findByRole('button', { name: 'Mark complete' }))
    expect(box()?.textContent).toContain('Finished / PR #412 open')
    await waitFor(() => expect(api.runReview).toHaveBeenCalledWith('run_1', 'complete'))
    expect(api.runClose).not.toHaveBeenCalled()
  })

  it('locks every close on a painted snapshot', async () => {
    checks({ merged: true })
    seed()
    useStore.setState({ staleSince: 1 })
    render(<Box />)
    await waitFor(() => expect(button('Close as merged')).toHaveProperty('disabled', true))
    expect(box()?.textContent).toContain('Reconnect to act')
    useStore.setState({ staleSince: null })
  })

  it('reads the check again when a pull request of the session changes', async () => {
    checks({ warnings: [openPR] }, { merged: true })
    seed()
    render(<Box />)
    await screen.findByRole('button', { name: 'Mark complete' })
    useStore.getState().bumpWorkflowSignal('prSeq', 'run_1')
    expect(await screen.findByRole('button', { name: 'Close as merged' })).toBeDefined()
  })

  it('closes as merged when the work is merged', async () => {
    checks({ merged: true, warnings: [unmerged] })
    seed()
    render(<Box />)
    fireEvent.click(await screen.findByRole('button', { name: 'Close as merged' }))
    expect(box()?.textContent).toContain('Finished / merged into main')
    expect(box()?.textContent).not.toContain('are not merged')
    await waitFor(() => expect(api.runClose).toHaveBeenCalledWith('run_1', 'merged'))
    expect(api.runReview).not.toHaveBeenCalled()
  })

  it('names what closing affects on the row and asks in a dialog before closing over open subsessions', async () => {
    checks({ warnings: [unmerged, { kind: 'subsessions', detail: '1 subsession closes with it: run_2', run_ids: ['run_2'], count: 1 }] })
    seed({}, [run({ id: 'run_2', title: 'Write the backoff test', parent_run_id: 'run_1', status: 'running', state: 'working' })])
    render(<><Box /><CloseConfirmation /></>)
    const close = await screen.findByRole('button', { name: 'Close anyway…' })
    expect(button(/^Finished \/ /).textContent).toBe('Finished / commits not merged into main / 1 open subsession')
    expect(box()?.textContent).toContain('1 subsession is still open. Closing stops it.Write the backoff test')
    fireEvent.click(close)
    const dialog = await screen.findByRole('alertdialog', { name: 'Close this session anyway?' })
    expect(dialog.textContent).toContain('Close anyway commits any uncommitted files to cloudfield/run_1, closes the session and removes its sandbox with the files git ignores. The branch stays;')
    expect(dialog.textContent).not.toContain('records it as')
    expect(api.runReview).not.toHaveBeenCalled()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close anyway' }))
    await waitFor(() => expect(api.runReview).toHaveBeenCalledWith('run_1', 'complete'))
  })

  it('names an ended subsession’s open pull request and asks before closing over it', async () => {
    checks({ warnings: [
      { kind: 'subsessions', detail: '1 subsession close with it: run_2', run_ids: ['run_2'] },
      { kind: 'pull_request', subsession: 'run_2', url: 'https://github.com/acme/shop/pull/9', number: 9, detail: 'Pull request acme/shop#9 was open' },
    ] })
    seed({}, [run({ id: 'run_2', title: 'Write the backoff test', parent_run_id: 'run_1', status: 'completed' })])
    render(<><Box /><CloseConfirmation /></>)
    await screen.findByRole('button', { name: 'Close anyway…' })
    expect(button(/^Finished \/ /).textContent).toBe('Finished / finished subsessions with open work')
    expect(box()?.textContent).toContain('Write the backoff testPull request acme/shop#9 was open when Cloudfield last checked')
  })

  it('lists finished subsessions with open work apart from the open ones', async () => {
    const pr = { kind: 'pull_request', subsession: 'run_2', url: 'https://github.com/acme/shop/pull/9', number: 9, detail: 'Pull request acme/shop#9 was open' } as const
    const subsessions = [run({ id: 'run_2', title: 'Write the backoff test', parent_run_id: 'run_1', status: 'completed' }), run({ id: 'run_3', title: 'Review the rewrite', parent_run_id: 'run_1', status: 'running', state: 'working' })]
    checks({ warnings: [{ kind: 'subsessions', detail: '2 subsessions close with it: run_2, run_3', run_ids: ['run_2', 'run_3'], ended_run_ids: ['run_2'], count: 1 }, pr] })
    seed({}, subsessions)
    const { unmount } = render(<Box />)
    await screen.findByRole('button', { name: 'Close anyway…' })
    expect(box()?.textContent).toContain('1 subsession is still open. Closing stops it.Review the rewriteFinished subsessions with open work:Write the backoff testPull request acme/shop#9 was open')
    unmount()

    checks({ warnings: [{ kind: 'subsessions', detail: '1 subsession close with it: run_2', run_ids: ['run_2'], ended_run_ids: ['run_2'] }, pr] })
    render(<Box />)
    await screen.findByRole('button', { name: 'Close anyway…' })
    expect(box()?.textContent).toContain('Finished subsessions with open work:Write the backoff test')
    expect(box()?.textContent).not.toContain('still open')
  })

  it('does not call work unmerged when the check ran out of time', async () => {
    checks({ warnings: [{ kind: 'unmerged_work', detail: 'Could not confirm in time that commits on cloudfield/run_1 are merged into main. The branch stays. Check again', unconfirmed: true }] })
    seed()
    render(<Box />)
    await screen.findByRole('button', { name: 'Mark complete' })
    expect(button(/^Finished \/ /).textContent).toBe('Finished / merge not confirmed')
  })

  it('closes over unmerged work alone in one click', async () => {
    checks({ warnings: [unmerged] })
    seed()
    render(<><Box /><CloseConfirmation /></>)
    fireEvent.click(await screen.findByRole('button', { name: 'Mark complete' }))
    await waitFor(() => expect(api.runReview).toHaveBeenCalledWith('run_1', 'complete'))
    expect(useStore.getState().closeConfirmation).toBeNull()
  })

  it('names the branch the session’s pull request merged into, not the session’s base', async () => {
    checks({ merged: true })
    // Another id than run_1, whose tracked pull request the other tests would otherwise read.
    seed({ id: 'run_9', base_branch: 'develop' })
    vi.mocked(api.runPRFeedback).mockResolvedValueOnce({
      identity: 'alice', account_member_id: alice.id, checks: [], comments: [], reviews: [], review_comments: [], truncated: false, output: { exit_code: 0, truncated: false },
      pull_request: { number: 7, url: 'https://github.com/acme/shop/pull/7', state: 'merged', title: 'Retry uploads', draft: false, repository: 'acme/shop', base_branch: 'main', head_repository: 'acme/shop', head_branch: 'cloudfield/run_1', head_oid: 'a'.repeat(40) },
    })
    await trackPullRequest(useStore.getState().runs.run_9, { repository: 'acme/shop', base_branch: 'main', head_repository: 'acme/shop', head_branch: 'cloudfield/run_1' })
    render(<FinishBox run={useStore.getState().runs.run_9} />)
    await screen.findByRole('button', { name: 'Close as merged' })
    expect(button(/^Finished \/ /).textContent).toBe('Finished / merged into main')
  })

  it('says other sessions wait on it without counting them, since the server leaves out those the viewer cannot reach', async () => {
    checks({ warnings: [{ kind: 'awaited', run_ids: [], detail: 'Waiting for it to finish: 1 other session' }] })
    seed()
    render(<Box />)
    await screen.findByRole('button', { name: 'Close anyway…' })
    expect(button(/^Finished \/ /).textContent).toBe('Finished / other sessions wait on it')
  })

  it('gives focus back to Close anyway… when its confirmation is cancelled or escaped', async () => {
    checks({ warnings: [{ kind: 'protected', detail: 'Protected' }] })
    seed()
    render(<><Box /><CloseConfirmation /></>)
    const close = await screen.findByRole('button', { name: 'Close anyway…' })
    close.focus()
    fireEvent.click(close)
    // Chrome takes focus off a button once it is disabled, as this one is while the check is read again.
    close.blur()
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(document.activeElement).toBe(close))
    fireEvent.click(close)
    fireEvent.keyDown(await screen.findByRole('alertdialog'), { key: 'Escape' })
    await waitFor(() => expect(document.activeElement).toBe(close))
    expect(api.runReview).not.toHaveBeenCalled()
  })

  it('falls back to ‘commits not merged’ and ‘work merged’ without a base branch', async () => {
    checks({ warnings: [unmerged] }, { merged: true })
    seed({ base_branch: undefined })
    render(<Box />)
    await screen.findByRole('button', { name: 'Mark complete' })
    expect(box()?.textContent).toContain('Finished / commits not merged')
    useStore.getState().bumpWorkflowSignal('prSeq', 'run_1')
    await screen.findByRole('button', { name: 'Close as merged' })
    expect(box()?.textContent).toContain('Finished / work merged')
  })

  it('names an open pull request', async () => {
    checks({ warnings: [openPR] })
    seed()
    render(<Box />)
    await screen.findByRole('button', { name: 'Mark complete' })
    fireEvent.click(button(/^Finished \/ PR #412 open/))
    expect(screen.getByRole('link', { name: 'acme/shop#412' }).getAttribute('href')).toBe(openPR.url)
  })

  it('does not close when the check changed since it was shown', async () => {
    checks({}, { warnings: [unmerged] })
    seed()
    render(<Box />)
    fireEvent.click(await screen.findByRole('button', { name: 'Mark complete' }))
    await waitFor(() => expect(box()?.textContent).toContain('This changed since it was shown. Read it again, then close.'))
    expect(button(/^Finished \/ /).getAttribute('aria-expanded')).toBe('true')
    expect(api.runReview).not.toHaveBeenCalled()
    fireEvent.click(button('Mark complete'))
    await waitFor(() => expect(api.runReview).toHaveBeenCalledWith('run_1', 'complete'))
  })

  it('does not close a session that changed while the check was read again', async () => {
    seed()
    render(<Box />)
    const complete = await screen.findByRole('button', { name: 'Mark complete' })
    vi.mocked(api.runCloseCheck).mockImplementationOnce(async (ids) => {
      useStore.setState({ runs: { run_1: toRecord(reported({ status: 'running', state: 'working', review: '', status_seq: 5 })) } })
      return ids.map((run_id) => ({ run_id, warnings: [] }))
    })
    fireEvent.click(complete)
    await waitFor(() => expect(toast.info).toHaveBeenCalledWith('The session changed while its close was being checked, so it was not closed'))
    expect(api.runReview).not.toHaveBeenCalled()
  })

  it('shows the server’s error when the check fails, and reads it again on Check again', async () => {
    checks({ error: 'store: database is locked' }, {})
    seed()
    render(<Box />)
    expect((await screen.findByRole('alert')).textContent).toContain('store: database is locked')
    expect(box()?.textContent).toContain('Finished / could not check what closing affects')
    expect(button('Close anyway')).toBeDefined()
    fireEvent.click(button('Check again'))
    expect(await screen.findByRole('button', { name: 'Mark complete' })).toBeDefined()
  })

  it('shows the server’s error when the close is refused, and offers it again', async () => {
    seed()
    const answer = Promise.withResolvers<never>()
    vi.mocked(api.runReview).mockReturnValueOnce(answer.promise)
    render(<Box />)
    fireEvent.click(await screen.findByRole('button', { name: 'Mark complete' }))
    await screen.findByRole('button', { name: 'Closing…' })
    answer.reject(new ApiError(400, 'session is protected', -32602))
    await screen.findByRole('button', { name: 'Mark complete' })
    expect(useStore.getState().runs.run_1).toMatchObject({ review: 'ready', status: 'needs-attention' })
    expect(toast.error).toHaveBeenCalledWith(expect.stringContaining('session is protected'))
  })

  it('says a sleeping saved session is started without its agent to close', async () => {
    seed({ asleep_since: '2026-08-14T10:00:00Z', asleep_saved: true })
    render(<Box />)
    const complete = await screen.findByRole('button', { name: 'Mark complete' })
    expect(complete.getAttribute('aria-describedby')?.split(' ').map((id) => document.getElementById(id)?.textContent)).toEqual([
      expect.stringMatching(/^Mark complete commits any uncommitted files/),
      'Asleep: closing starts its sandbox again, without the agent, to commit its files.',
    ])
  })

  it('offers a teammate’s session to a member who may close it, under the owner’s name', async () => {
    seed({ member_id: bob.id })
    render(<Box />)
    const complete = await screen.findByRole('button', { name: 'Mark complete' })
    expect(box()?.textContent).toContain('Bob’s session / ready for review')
    expect(document.getElementById(complete.getAttribute('aria-describedby') ?? '')?.textContent).toContain('The close is recorded in your name.')
  })

  it('gives a member who may not close it one line and no button', () => {
    seed({ protected: true })
    useStore.setState({ info: { ...serverInfo, member: bob } })
    render(<Box />)
    expect(box()?.textContent).toBe('Finished / Alice owns this session and is asked to mark it complete.')
    expect(screen.queryByRole('button')).toBeNull()
    expect(api.runCloseCheck).not.toHaveBeenCalled()
  })

  it('says an attached subsession closes with its parent, and treats a detached one like any session', async () => {
    seed({ parent_run_id: 'run_0' }, [run({ id: 'run_0', title: 'Lead the rewrite' })])
    const { unmount } = render(<Box />)
    expect(box()?.textContent).toBe('This subsession reported to its parent and closes with it: Lead the rewrite')
    fireEvent.click(button('Lead the rewrite'))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_0' } })
    unmount()
    seed({ parent_run_id: 'run_0', detached: true })
    render(<Box />)
    expect(await screen.findByRole('button', { name: 'Mark complete' })).toBeDefined()
  })

  it('stays away after Not yet and while a verb is pending', () => {
    seed({ review: '', review_changed_at: '2026-08-14T10:11:00Z' })
    const { rerender } = render(<Box />)
    expect(box()).toBeNull()
    seed({ member_id: bob.id })
    useStore.setState({ predicting: { run_1: {} } })
    rerender(<Box />)
    expect(box()).toBeNull()
  })

  it('records the acceptance of a completed session without offering Not yet or a close', async () => {
    checks({ merged: true })
    seed({ status: 'completed', state: '', finished_at: '2026-08-14T10:20:00Z' })
    render(<Box />)
    const complete = await screen.findByRole('button', { name: 'Mark complete' })
    expect(screen.queryByRole('button', { name: 'Not yet' })).toBeNull()
    expect(document.getElementById(complete.getAttribute('aria-describedby') ?? '')?.textContent).toBe('The session has already ended; Mark complete records that its result is accepted.')
    fireEvent.click(complete)
    await waitFor(() => expect(api.runReview).toHaveBeenCalledWith('run_1', 'complete'))
    expect(api.runClose).not.toHaveBeenCalled()
  })

  it('shows a completed success with an open subsession as waiting for it, without Archive', () => {
    seed({ status: 'completed', state: '', finished_at: '2026-08-14T10:20:00Z', open_subsessions: 1 })
    render(<Box />)
    expect(box()?.textContent).toContain('Reported success / 1 subsession still open.')
    expect(box()?.textContent).toContain('End each from its page, or close this session with them. It reads Finished: review once the last one ends, without waking its agent.')
    expect(screen.getByRole('button', { name: 'Close session…' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Archive' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Mark complete' })).toBeNull()
  })

  it('lists each open subsession it has with its own state, in a row of its own, and counts the rest', () => {
    seed({ open_subsessions: 3 }, [
      run({ id: 'run_2', parent_run_id: 'run_1', title: 'Review the parser', status: 'queued', started_at: null }),
      run({ id: 'run_3', parent_run_id: 'run_1', title: 'Rewrite the cart reducer', status: 'needs-attention', state: 'waiting', reason: 'turn ended without a report' }),
    ])
    render(<Box />)
    expect(box()?.textContent).toContain('Reported success / 3 subsessions still open:')
    const rows = within(box()!).getAllByRole('listitem')
    expect(rows.map((row) => row.textContent)).toEqual(['Review the parser / Working / Queued', expect.stringMatching(/^Rewrite the cart reducer \/ Turn ended/), 'and 1 more'])
    expect(within(rows[0]!).getByRole('button').className).toContain('coarse:min-h-11')
    expect(rows[0]!.querySelector('bdi')?.textContent).toBe('Review the parser')
    expect(box()?.textContent).toContain('It reads Finished: review once the last one ends, without waking its agent.')
    fireEvent.click(within(rows[1]!).getByRole('button'))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_3' } })
  })

  it('withdraws the review on Not yet, then opens Chat with the composer focused', async () => {
    seed()
    useStore.setState({ route: { name: 'run', params: { runId: 'run_1', view: 'changes' } } })
    render(<Box />)
    fireEvent.click(button('Not yet'))
    expect(box()).toBeNull()
    expect(useStore.getState().runs.run_1.review).toBe('')
    await waitFor(() => expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_1', view: 'session', focus: 'composer' } }))
    expect(api.runReview).toHaveBeenCalledWith('run_1', 'not-yet')
  })

  it('shows the refusal when someone closed the session before Not yet arrived', async () => {
    seed()
    vi.mocked(api.runReview).mockRejectedValueOnce(new ApiError(400, 'session run_1 is abandoned', -32002))
    vi.mocked(api.runGet).mockResolvedValueOnce(reported({ status: 'abandoned', review: '', status_seq: 6 }))
    render(<Box />)
    fireEvent.click(button('Not yet'))
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith(expect.stringContaining('session run_1 is abandoned')))
  })

  it('keeps a row with the fact on Review later, and Review now opens the box again', async () => {
    checks({ merged: true })
    seed()
    render(<Box />)
    await screen.findByRole('button', { name: 'Close as merged' })
    fireEvent.click(button('Review later'))
    expect(useStore.getState().runs.run_1.review).toBe('later')
    await waitFor(() => expect(api.runReview).toHaveBeenCalledWith('run_1', 'later'))
    await waitFor(() => expect(box()?.textContent).toBe('Kept for later / Finished / merged into mainReview now'))
    expect(screen.queryByRole('button', { name: 'Close as merged' })).toBeNull()
    fireEvent.click(button('Review now'))
    expect(button('Close as merged')).toBeDefined()
    fireEvent.click(button('Review later'))
    expect(box()?.textContent).toContain('Kept for later')
    expect(api.runReview).toHaveBeenCalledOnce()
  })

  it('keeps icon names available without a scrolling action row', async () => {
    seed()
    render(<Box />)
    for (const name of ['Not yet', 'Review later']) {
      const words = (await screen.findByRole('button', { name })).querySelector('span')!
      expect(words.className).toContain('data-compact')
    }
    expect(button('Not yet').closest('.overflow-x-auto')).toBeNull()
  })

  describe('after the session ended', () => {
    const ended = { status: 'completed', state: '', review: 'accepted', finished_at: '2026-08-14T10:20:00Z' } as const

    it('archives, then opens the next session to review', async () => {
      seed(ended, [reported({ id: 'run_2', title: 'Rename the billing webhooks' })])
      render(<Box />)
      expect(box()?.textContent).toContain('Marked complete')
      expect(button('Next to review: Rename the billing webhooks')).toBeDefined()
      await waitFor(() => expect(button('Archive')).toHaveProperty('disabled', false))
      expect(api.runCloseCheck).toHaveBeenCalledWith(['run_1'], 'completed')
      fireEvent.click(button('Archive'))
      await waitFor(() => expect(api.runArchive).toHaveBeenCalledWith('run_1', true))
      await waitFor(() => expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_2' } }))
    })

    it('goes back to the board after Archive when nothing else waits for review', async () => {
      seed({ ...ended, status: 'merged', review: undefined })
      render(<Box />)
      expect(box()?.textContent).toContain('Merged')
      fireEvent.click(button('Archive'))
      await waitFor(() => expect(useStore.getState().route.name).toBe('board'))
      expect(api.runCloseCheck).not.toHaveBeenCalled()
    })

    it('stays, with the server’s error, when the archive is refused', async () => {
      seed({ ...ended, status: 'merged', review: undefined })
      vi.mocked(api.runArchive).mockRejectedValueOnce(new ApiError(400, 'completed session run_1 still holds work', -32002))
      vi.mocked(api.runGet).mockResolvedValueOnce(reported({ ...ended, status: 'merged', review: undefined }))
      render(<Box />)
      fireEvent.click(button('Archive'))
      await waitFor(() => expect(toast.error).toHaveBeenCalledWith(expect.stringContaining('still holds work')))
      expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_1' } })
      expect(await screen.findByRole('button', { name: 'Archive' })).toBeDefined()
    })

    it('lets the owner archive completed work without closing the pull request', async () => {
      checks({ warnings: [openPR, unmerged] })
      seed(ended)
      render(<Box />)
      await waitFor(() => expect(button('Archive')).toHaveProperty('disabled', false))
      fireEvent.click(button('Archive'))
      await waitFor(() => expect(api.runArchive).toHaveBeenCalledWith('run_1', true))
      expect(api.runClose).not.toHaveBeenCalled()
    })

    it('keeps Archive and shows the error when the hold could not be checked', async () => {
      checks({ error: 'store: database is locked' }, {})
      seed(ended)
      render(<Box />)
      expect((await screen.findByRole('alert')).textContent).toContain('Could not check what holds it from the archive: store: database is locked')
      expect(button('Archive')).toHaveProperty('disabled', false)
      fireEvent.click(button('Check again'))
      await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    })

    it('shows the kernel evidence once beside the full failure reason without repeating the interruption', async () => {
      const last = { at: '2026-08-14T10:20:00Z', reason: 'Kernel panic.', evidence: 'panic: not syncing' }
      const reason = `Sandbox stopped: ${last.reason} Work could not be captured.`
      seed({ status: 'failed', state: '', review: undefined, reason, finished_at: last.at })
      const record = useStore.getState().runs.run_1!
      vi.mocked(api.runWithPullRequests).mockResolvedValueOnce({ run: { ...record, last_interruption: last } })
      function EndedSession() {
        useRecordedPullRequestReads(record)
        return <FinishBox run={record} />
      }
      render(<EndedSession />)
      expect(await screen.findByText(last.evidence)).toBeTruthy()
      expect(box()?.textContent).toContain(reason)
      expect(box()?.textContent?.split(last.reason)).toHaveLength(2)
    })

    it('shows how a failed session ended', () => {
      seed({ status: 'failed', state: '', review: undefined, reason: 'agent exited with status 1', finished_at: '2026-08-14T10:20:00Z' })
      render(<Box />)
      expect(box()?.textContent).toMatch(/^Failed .* \/ agent exited with status 1ResumeArchive$/)
      expect(button('Archive')).toBeDefined()
    })

    it.each(['interrupted', 'failed'] as const)('shows an %s session’s open pull request and unmerged commits, and still archives it', async (status) => {
      checks({ warnings: [openPR, unmerged, { kind: 'messages', count: 2, detail: '2 messages are queued' }] })
      seed({ status, state: '', review: undefined, finished_at: '2026-08-14T10:20:00Z' })
      render(<Box />)
      fireEvent.click(await screen.findByRole('button', { name: / \/ PR #412 open \/ commits not merged into main$/ }))
      expect(screen.getByRole('link', { name: 'acme/shop#412' })).toBeDefined()
      expect(box()?.textContent).toContain('are not merged')
      expect(box()?.textContent).not.toContain('messages are queued')
      expect(box()?.textContent).not.toContain('refuses')
      expect(api.runCloseCheck).toHaveBeenCalledWith(['run_1'], undefined)
      expect(button('Archive')).toHaveProperty('disabled', false)
    })

    it('offers Pull branch for an ended session’s work through a local gateway', async () => {
      checks({ warnings: [unmerged] })
      seed({ status: 'interrupted', state: '', review: undefined, last_commit: 'abc123', finished_at: '2026-08-14T10:20:00Z' })
      useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: [], local: ['pull'] } })
      render(<Box />)
      fireEvent.click(await screen.findByRole('button', { name: 'Pull branch' }))
      await waitFor(() => expect(api.localPull).toHaveBeenCalledWith('run_1'))
    })

    it('offers no Pull branch when only another repository’s pull request is open and the branch has no commit', async () => {
      checks({ warnings: [openPR] })
      seed({ status: 'interrupted', state: '', review: undefined, last_commit: 'abc123', base_commit: 'abc123', finished_at: '2026-08-14T10:20:00Z' })
      useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: [], local: ['pull'] } })
      render(<Box />)
      fireEvent.click(await screen.findByRole('button', { name: /^Interrupted / }))
      expect(screen.getByRole('link', { name: 'acme/shop#412' })).toBeDefined()
      expect(screen.queryByRole('button', { name: 'Pull branch' })).toBeNull()
    })

    it('restores an archived session from its own page', async () => {
      seed({ ...ended, status: 'merged', review: undefined, archived_at: '2026-08-14T10:30:00Z' })
      render(<Box />)
      expect(box()?.textContent).toContain('Archived')
      fireEvent.click(button('Restore'))
      await waitFor(() => expect(api.runArchive).toHaveBeenCalledWith('run_1', false))
    })

    it('shows an interrupted session’s work to a member who may not archive it', async () => {
      checks({ warnings: [unmerged] })
      seed({ status: 'interrupted', state: '', review: undefined, protected: true, finished_at: '2026-08-14T10:20:00Z' })
      useStore.setState({ info: { ...serverInfo, member: bob } })
      render(<Box />)
      await waitFor(() => expect(box()?.textContent).toContain('are not merged'))
      expect(screen.queryByRole('button', { name: 'Archive' })).toBeNull()
    })

    it('shows why an ended session’s work could not be checked, and checks again', async () => {
      checks({ error: 'store: database is locked' }, { warnings: [unmerged] })
      seed({ status: 'failed', state: '', review: undefined, finished_at: '2026-08-14T10:20:00Z' })
      render(<Box />)
      expect((await screen.findByRole('alert')).textContent).toContain('Could not check its pull requests and commits: store: database is locked')
      fireEvent.click(button('Check again'))
      await waitFor(() => expect(box()?.textContent).toContain('are not merged'))
    })

    it('offers Resume first, and alone, to a member who may resume it but not archive it', async () => {
      seed(ended)
      useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.resume'], ws: [] } })
      render(<Box />)
      expect(within(box()!).getAllByRole('button').map((b) => b.textContent)).toEqual(['Resume'])
      fireEvent.click(button('Resume'))
      await waitFor(() => expect(api.runResume).toHaveBeenCalledWith('run_1'))
      expect(api.runCloseCheck).not.toHaveBeenCalled()
    })

    it('offers nothing to a member who may not archive it', () => {
      seed({ ...ended, protected: true })
      useStore.setState({ info: { ...serverInfo, member: bob } })
      render(<Box />)
      expect(box()).toBeNull()
    })
  })
})
