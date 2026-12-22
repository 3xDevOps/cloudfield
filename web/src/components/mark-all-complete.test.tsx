import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { toast } from 'sonner'
import { MarkAllCompleteDialog, useMarkAllComplete } from '@/components/mark-all-complete'
import { api } from '@/lib/api'
import type { ReviewFinishedClose, RunReviewFinished, RunReviewFinishedResult } from '@/lib/types'
import { useStore } from '@/store'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  const actual = await vi.importActual<typeof import('@/lib/api')>('@/lib/api')
  return { ...actual, api: fakeApi() }
})
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))


const clean = (n: number): RunReviewFinished[] =>
  Array.from({ length: n }, (_, i) => ({ run_id: `run_${i}`, title: `Task ${i}`, status_seq: 10 + i, warnings: [] }))
const warned = (id: string): RunReviewFinished => ({
  run_id: id, status_seq: 7, title: `Warned ${id}`, warnings: [{ kind: 'messages', detail: `1 message from run_x is unread or arrived in the last 30 minutes`, count: 1 }],
  acknowledge: ['messages#1'],
})

/** The check answers `runs`; a close answers each id closed, and still ending when `ending` names it, unless `refused` names it. */
function serve(runs: RunReviewFinished[], others: number, refused: Record<string, string> = {}, ending: string[] = []) {
  vi.mocked(api.runReviewFinished).mockImplementation(async (params: { close?: ReviewFinishedClose[] }): Promise<RunReviewFinishedResult> => {
    if (!params.close) return { runs, others }
    return {
      others: 0,
      runs: params.close.map(({ run_id: id }) => refused[id]
        ? { run_id: id, status_seq: 0, warnings: [], error: { code: 2, message: refused[id] } }
        : { run_id: id, status_seq: 0, warnings: [], closed: true, ending: ending.includes(id) }),
    }
  })
}

beforeEach(() => {
  vi.clearAllMocks()
  useStore.setState({ runs: {} })
})

describe('Mark all complete', () => {
  it('counts the clean sessions, leaves the warned ones out until checked, and closes them in one call', async () => {
    serve([...clean(46), warned('run_w1'), warned('run_w2')], 3)
    const onClose = vi.fn()
    render(<MarkAllCompleteDialog workspaceID="wsp_1" onClose={onClose} />)

    expect(await screen.findByRole('heading', { name: 'Mark 46 sessions complete?' })).toBeTruthy()
    expect(vi.mocked(api.runReviewFinished)).toHaveBeenCalledWith({ workspace_id: 'wsp_1' })
    expect(screen.getByText('Each is closed as completed, the same as Mark complete on its page. Only your own sessions are included.')).toBeTruthy()
    expect(screen.getByText('3 sessions of other members are not included.')).toBeTruthy()
    expect(screen.getByRole('heading', { name: '2 have a close warning and are left out' })).toBeTruthy()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Cancel' }))
    const warnedList = screen.getByRole('list', { name: 'Sessions with a close warning' })
    expect(within(warnedList).getAllByRole('checkbox').every((box) => box.getAttribute('aria-checked') === 'false')).toBe(true)
    expect(screen.getAllByText('Check a session to close it anyway.')).toHaveLength(1)
    expect(screen.queryByRole('button', { name: 'Check again' })).toBeNull()

    const shown = screen.getByRole('button', { name: '46 without warnings' })
    expect(shown.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(shown)
    expect(within(screen.getByRole('list', { name: 'Sessions without warnings' })).getAllByRole('listitem')).toHaveLength(46)

    fireEvent.click(screen.getByRole('checkbox', { name: 'Warned run_w2' }))
    expect(screen.getByRole('heading', { name: 'Mark 47 sessions complete?' })).toBeTruthy()
    expect(screen.getByRole('heading', { name: '1 has a close warning and is left out' })).toBeTruthy()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Warned run_w1' }))
    expect(screen.queryByRole('heading', { name: /left out/ })).toBeNull()
    expect(screen.getByRole('heading', { name: '2 have a close warning and are closing anyway' })).toBeTruthy()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Warned run_w1' }))

    fireEvent.click(screen.getByRole('button', { name: 'Mark 47 complete' }))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(vi.mocked(api.runReviewFinished)).toHaveBeenCalledTimes(2)
    expect(vi.mocked(api.runReviewFinished)).toHaveBeenLastCalledWith({ close: [
      ...clean(46).map((row) => ({ run_id: row.run_id, status_seq: row.status_seq })),
      { run_id: 'run_w2', status_seq: 7, acknowledge: ['messages#1'] },
    ] })
    expect(toast.success).toHaveBeenCalledWith('Marked 47 complete.')
  })

  it('words one session in the singular', async () => {
    serve([...clean(1), warned('run_w1')], 1)
    render(<MarkAllCompleteDialog readyOnly onClose={vi.fn()} />)

    expect(await screen.findByRole('heading', { name: 'Mark 1 session complete?' })).toBeTruthy()
    expect(vi.mocked(api.runReviewFinished)).toHaveBeenCalledWith({ ready_only: true })
    expect(screen.getByText('1 session of another member is not included.')).toBeTruthy()
    expect(screen.getByRole('heading', { name: '1 has a close warning and is left out' })).toBeTruthy()
    expect(screen.getByRole('button', { name: '1 without warnings' })).toBeTruthy()
    expect((screen.getByRole('button', { name: 'Mark 1 complete' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('keeps the warned heading when the one warned session is checked', async () => {
    serve([...clean(1), warned('run_w1')], 0)
    render(<MarkAllCompleteDialog onClose={vi.fn()} />)

    fireEvent.click(await screen.findByRole('checkbox', { name: 'Warned run_w1' }))
    expect(screen.getByRole('heading', { name: '1 has a close warning and is closing anyway' })).toBeTruthy()
  })

  it.each<[string, Partial<RunReviewFinished>]>([
    ['failed', { warnings: [], error: { code: -32603, message: 'store: database is locked' } }],
    ['ran out of time', { warnings: [{ kind: 'unmerged_work', detail: 'Could not confirm in time that commits on cloudfield/run_w1 are merged into main. The branch stays. Check again', unconfirmed: true, subsession: 'run_s1' }] }],
  ])('checks again when the check of a session %s, dropping the choice made on the old answer', async (_, row) => {
    serve([...clean(1), { ...warned('run_w1'), ...row }], 0)
    render(<MarkAllCompleteDialog workspaceID="wsp_1" onClose={vi.fn()} />)
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Warned run_w1' }))
    serve([...clean(1), warned('run_w1')], 0)
    fireEvent.click(screen.getByRole('button', { name: 'Check again' }))
    await waitFor(() => expect(screen.getByRole('checkbox', { name: 'Warned run_w1' }).getAttribute('aria-checked')).toBe('false'))
    expect(vi.mocked(api.runReviewFinished)).toHaveBeenCalledTimes(2)
    expect(vi.mocked(api.runReviewFinished)).toHaveBeenLastCalledWith({ workspace_id: 'wsp_1' })
    expect(screen.queryByRole('button', { name: 'Check again' })).toBeNull()
  })

  const unread: RunReviewFinished = { ...warned('run_w1'), warnings: [], error: { code: -32603, message: 'store: database is locked' } }

  it('keeps the list on screen and locks the choices while it checks again', async () => {
    serve([...clean(1), unread], 0)
    render(<MarkAllCompleteDialog onClose={vi.fn()} />)
    const box = await screen.findByRole('checkbox', { name: 'Warned run_w1' }) as HTMLButtonElement
    fireEvent.click(box)
    const again = screen.getByRole('button', { name: 'Check again' })
    expect(again.closest('section')).toBe(screen.getByRole('list', { name: 'Sessions with a close warning' }).closest('section'))
    const answer = Promise.withResolvers<RunReviewFinishedResult>()
    vi.mocked(api.runReviewFinished).mockReturnValueOnce(answer.promise)
    again.focus()
    fireEvent.click(again)

    expect(screen.getByRole('button', { name: 'Check again' })).toBe(again)
    expect(again.getAttribute('aria-busy')).toBe('true')
    expect(document.activeElement).toBe(again)
    expect(screen.getByText('Could not check: store: database is locked')).toBeTruthy()
    expect(box.disabled).toBe(true)
    expect(box.getAttribute('aria-checked')).toBe('true')
    expect((screen.getByRole('button', { name: 'Mark 2 complete' }) as HTMLButtonElement).disabled).toBe(true)

    answer.resolve({ runs: [...clean(1), unread], others: 0 })
    await waitFor(() => expect(box.getAttribute('aria-checked')).toBe('false'))
    expect(box.disabled).toBe(false)
    expect(again.getAttribute('aria-busy')).toBeNull()
    expect((screen.getByRole('button', { name: 'Mark 1 complete' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('shows why checking again failed, beside what the last check said', async () => {
    serve([...clean(1), unread], 0)
    render(<MarkAllCompleteDialog onClose={vi.fn()} />)
    vi.mocked(api.runReviewFinished).mockRejectedValueOnce(new Error('the server did not answer'))
    fireEvent.click(await screen.findByRole('button', { name: 'Check again' }))
    expect((await screen.findByRole('alert')).textContent).toContain('the server did not answer')
    expect(screen.getByRole('checkbox', { name: 'Warned run_w1' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Check again' }).getAttribute('aria-busy')).toBeNull()
  })

  it('checks again after the whole check failed', async () => {
    vi.mocked(api.runReviewFinished).mockRejectedValueOnce(new Error('the server did not answer'))
    render(<MarkAllCompleteDialog onClose={vi.fn()} />)
    expect((await screen.findByRole('alert')).textContent).toContain('the server did not answer')
    serve(clean(2), 0)
    fireEvent.click(screen.getByRole('button', { name: 'Check again' }))
    expect(await screen.findByRole('heading', { name: 'Mark 2 sessions complete?' })).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('locks the choices and every way out while the close runs', async () => {
    serve([...clean(1), warned('run_w1')], 0)
    let answer: (res: RunReviewFinishedResult) => void = () => {}
    render(<MarkAllCompleteDialog onClose={vi.fn()} />)
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Warned run_w1' }))
    expect(screen.getByRole('button', { name: 'Close' })).toBeTruthy()
    vi.mocked(api.runReviewFinished).mockImplementationOnce(() => new Promise<RunReviewFinishedResult>((resolve) => (answer = resolve)))

    fireEvent.click(screen.getByRole('button', { name: 'Mark 2 complete' }))
    expect((screen.getByRole('checkbox', { name: 'Warned run_w1' }) as HTMLButtonElement).disabled).toBe(true)
    expect((screen.getByRole('button', { name: 'Cancel' }) as HTMLButtonElement).disabled).toBe(true)
    expect(screen.queryByRole('button', { name: 'Close' })).toBeNull()
    answer({ others: 0, runs: [{ run_id: 'run_0', status_seq: 0, warnings: [], closed: true }, { run_id: 'run_w1', status_seq: 0, warnings: [], closed: true }] })
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith('Marked 2 complete.'))
  })

  it('reports each session the server did not close with its error', async () => {
    serve(clean(46), 0, {
      run_3: 'session run_3 has a close warning: 1 subsession closes with it: run_9',
      run_7: 'session run_7 is no longer in Finished: review; it is running',
    }, ['run_0'])
    const onClose = vi.fn()
    render(<MarkAllCompleteDialog onClose={onClose} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Mark 46 complete' }))
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('Marked 44 complete. 1 is still closing. 2 were not closed:')
    expect(alert.textContent).toContain('session run_3 has a close warning: 1 subsession closes with it: run_9')
    expect(alert.textContent).toContain('session run_7 is no longer in Finished: review; it is running')
    expect(onClose).not.toHaveBeenCalled()
    expect(toast.success).not.toHaveBeenCalled()
    expect(screen.getByText('Close', { selector: 'button' })).toBeTruthy()
  })

  it('stays open when the group whose button opened it goes away', async () => {
    serve(clean(2), 0, { run_1: 'session run_1 is no longer in Finished: review; it is running' })
    function Group() {
      const [shown, setShown] = useState(true)
      const markAll = useMarkAllComplete({})
      return (
        <>
          {shown && <section aria-label="Finished: review">{markAll.button}</section>}
          <button type="button" onClick={() => setShown(false)}>Empty the group</button>
          {markAll.dialog}
        </>
      )
    }
    render(<Group />)
    fireEvent.click(screen.getByRole('button', { name: 'Mark all complete…' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Mark 2 complete' }))
    const alert = await screen.findByRole('alert')
    fireEvent.click(screen.getByText('Empty the group'))
    expect(screen.queryByRole('region', { name: 'Finished: review' })).toBeNull()
    expect(alert.isConnected).toBe(true)
    expect(alert.textContent).toContain('session run_1 is no longer in Finished: review; it is running')
  })
})
