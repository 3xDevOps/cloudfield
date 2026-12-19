import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { vi } from 'vitest'
import { toast } from 'sonner'
import { MarkAllCompleteDialog } from '@/components/mark-all-complete'
import type { RunReviewFinished } from '@/lib/types'
import { useStore } from '@/store'

const mocks = vi.hoisted(() => ({ runReviewFinished: vi.fn() }))

vi.mock('@/lib/api', () => ({ api: mocks }))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const clean = (n: number): RunReviewFinished[] =>
  Array.from({ length: n }, (_, i) => ({ run_id: `run_${i}`, title: `Task ${i}`, warnings: [] }))
const warned = (id: string): RunReviewFinished => ({
  run_id: id, title: `Warned ${id}`, warnings: [{ kind: 'messages', detail: `1 message from run_x is unread or arrived in the last 30 minutes`, count: 1 }],
})

/** The check answers `runs`; a close answers each id closed unless `refused` names it. */
function serve(runs: RunReviewFinished[], others: number, refused: Record<string, string> = {}) {
  mocks.runReviewFinished.mockImplementation(async (params: { close?: string[] }) => {
    if (!params.close) return { runs, others }
    return {
      others: 0,
      runs: params.close.map((id) => refused[id] ? { run_id: id, warnings: [], error: { code: 2, message: refused[id] } } : { run_id: id, warnings: [], closed: true }),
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
    expect(within(warnedList).getByText('Closing anyway.')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Mark 47 complete' }))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(mocks.runReviewFinished).toHaveBeenCalledTimes(2)
    expect(mocks.runReviewFinished).toHaveBeenLastCalledWith({ close: [...clean(46).map((row) => row.run_id), 'run_w2'], acknowledge: ['run_w2'] })
    expect(toast.success).toHaveBeenCalledWith('Marked 47 complete')
  })

  it('words one session in the singular', async () => {
    serve([...clean(1), warned('run_w1')], 1)
    render(<MarkAllCompleteDialog onClose={vi.fn()} />)

    expect(await screen.findByRole('heading', { name: 'Mark 1 session complete?' })).toBeInTheDocument()
    expect(mocks.runReviewFinished).toHaveBeenCalledWith({})
    expect(screen.getByText('1 session of another member is not included.')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: '1 has a close warning and is left out' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '1 without warnings' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Mark 1 complete' })).toBeEnabled()
  })

  it('reports each session the server did not close with its error', async () => {
    serve(clean(46), 0, {
      run_3: 'session run_3 has a close warning: 1 subsession closes with it: run_9',
      run_7: 'session run_7 is no longer in Finished: review; it is running',
    })
    const onClose = vi.fn()
    render(<MarkAllCompleteDialog onClose={onClose} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Mark 46 complete' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Marked 44 complete. 2 were not closed:')
    expect(alert).toHaveTextContent('session run_3 has a close warning: 1 subsession closes with it: run_9')
    expect(alert).toHaveTextContent('session run_7 is no longer in Finished: review; it is running')
    expect(onClose).not.toHaveBeenCalled()
    expect(toast.success).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Close' })).toBeInTheDocument()
  })
})
