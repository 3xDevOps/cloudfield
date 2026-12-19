import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { vi } from 'vitest'
import { toast } from 'sonner'
import { MarkAllCompleteDialog, useMarkAllComplete } from '@/components/mark-all-complete'
import type { ReviewFinishedClose, RunReviewFinished } from '@/lib/types'
import { useStore } from '@/store'

const mocks = vi.hoisted(() => ({ runReviewFinished: vi.fn() }))

vi.mock('@/lib/api', () => ({ api: mocks }))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const clean = (n: number): RunReviewFinished[] =>
  Array.from({ length: n }, (_, i) => ({ run_id: `run_${i}`, title: `Task ${i}`, status_seq: 10 + i, warnings: [] }))
const warned = (id: string): RunReviewFinished => ({
  run_id: id, status_seq: 7, title: `Warned ${id}`, warnings: [{ kind: 'messages', detail: `1 message from run_x is unread or arrived in the last 30 minutes`, count: 1 }],
})

/** The check answers `runs`; a close answers each id closed, and still ending when `ending` names it, unless `refused` names it. */
function serve(runs: RunReviewFinished[], others: number, refused: Record<string, string> = {}, ending: string[] = []) {
  mocks.runReviewFinished.mockImplementation(async (params: { close?: ReviewFinishedClose[] }) => {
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

    expect(await screen.findByRole('heading', { name: 'Mark 46 sessions complete?' })).toBeInTheDocument()
    expect(mocks.runReviewFinished).toHaveBeenCalledWith({ workspace_id: 'wsp_1' })
    expect(screen.getByText('Each is closed as completed, the same as Mark complete on its page. Only your own sessions are included.')).toBeInTheDocument()
    expect(screen.getByText('3 sessions of other members are not included.')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: '2 have a close warning and are left out' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Cancel' })).toHaveFocus()
    const warnedList = screen.getByRole('list', { name: 'Sessions with a close warning' })
    expect(within(warnedList).getAllByRole('checkbox').every((box) => box.getAttribute('aria-checked') === 'false')).toBe(true)
    expect(within(warnedList).getAllByText('Check to close anyway.')).toHaveLength(2)

    const shown = screen.getByRole('button', { name: '46 without warnings' })
    expect(shown).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(shown)
    expect(within(screen.getByRole('list', { name: 'Sessions without warnings' })).getAllByRole('listitem')).toHaveLength(46)

    fireEvent.click(screen.getByRole('checkbox', { name: 'Warned run_w2' }))
    expect(screen.getByRole('heading', { name: 'Mark 47 sessions complete?' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: '1 has a close warning and is left out' })).toBeInTheDocument()
    expect(within(warnedList).getByText('Closing anyway.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Warned run_w1' }))
    expect(screen.queryByRole('heading', { name: /left out/ })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Warned run_w1' }))

    fireEvent.click(screen.getByRole('button', { name: 'Mark 47 complete' }))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(mocks.runReviewFinished).toHaveBeenCalledTimes(2)
    expect(mocks.runReviewFinished).toHaveBeenLastCalledWith({ close: [
      ...clean(46).map((row) => ({ run_id: row.run_id, status_seq: row.status_seq })),
      { run_id: 'run_w2', status_seq: 7, acknowledge: ['messages'] },
    ] })
    expect(toast.success).toHaveBeenCalledWith('Marked 47 complete.')
  })

  it('words one session in the singular', async () => {
    serve([...clean(1), warned('run_w1')], 1)
    render(<MarkAllCompleteDialog readyOnly onClose={vi.fn()} />)

    expect(await screen.findByRole('heading', { name: 'Mark 1 session complete?' })).toBeInTheDocument()
    expect(mocks.runReviewFinished).toHaveBeenCalledWith({ ready_only: true })
    expect(screen.getByText('1 session of another member is not included.')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: '1 has a close warning and is left out' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '1 without warnings' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Mark 1 complete' })).toBeEnabled()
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
    expect(alert).toHaveTextContent('Marked 44 complete. 1 is still closing. 2 were not closed:')
    expect(alert).toHaveTextContent('session run_3 has a close warning: 1 subsession closes with it: run_9')
    expect(alert).toHaveTextContent('session run_7 is no longer in Finished: review; it is running')
    expect(onClose).not.toHaveBeenCalled()
    expect(toast.success).not.toHaveBeenCalled()
    expect(screen.getByText('Close', { selector: 'button' })).toBeInTheDocument()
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
    expect(screen.queryByRole('region', { name: 'Finished: review' })).not.toBeInTheDocument()
    expect(alert).toBeInTheDocument()
    expect(alert).toHaveTextContent('session run_1 is no longer in Finished: review; it is running')
  })
})
