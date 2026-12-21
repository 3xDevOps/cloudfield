import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { api } from '@/lib/api'
import type { FileDiffStat } from '@/lib/types'
import { ChangesBar, ChangesNote, ReviewButton } from '@/routes/run/changes-bar'
import { useStore } from '@/store'
import { diffSnapshot, initialDiff } from '@/store/diff'
import { toRecord } from '@/store/runs'
import { run } from '@/test/fixtures'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

const files: FileDiffStat[] = [
  { path: 'cmd/new.go', additions: 12, deletions: 0, status: 'added' },
  { path: 'internal/old.go', additions: 3, deletions: 5, status: 'modified' },
]

function seed(opts: { files?: FileDiffStat[]; truncated?: boolean; status?: 'running' | 'merged' | 'failed' } = {}) {
  const record = toRecord(run({ id: 'run_1', status: opts.status ?? 'running' }))
  useStore.setState({
    runs: { [record.id]: record },
    connection: 'live',
    changesOpen: {},
    route: { name: 'run', params: { runId: record.id } },
    diffs: opts.files
      ? { [record.id]: { ...initialDiff, snapshots: [diffSnapshot('2026-08-14T10:05:00Z', { files: opts.files, truncated: opts.truncated })] } }
      : {},
  })
  return record
}

const go = vi.fn()

/** As in Chat: the note above the composer, the bar in its shelf. */
function Changes({ run }: { run: ReturnType<typeof seed> }) {
  return <><ChangesNote run={run} go={go} /><ChangesBar run={run} go={go} /></>
}

beforeEach(() => {
  vi.mocked(api.workspaceTimeline).mockClear()
  go.mockClear()
})

describe('ChangesBar', () => {
  it('shows totals collapsed, then lists the files when the toggle opens', () => {
    render(<ChangesBar run={seed({ files })} go={go} />)
    const toggle = screen.getByRole('button', { name: '2 files changed +15 −5' })
    expect(toggle.textContent).toContain('+15')
    expect(toggle.textContent).toContain('−5')
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByRole('list')).toBeNull()

    fireEvent.click(toggle)
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    const rows = screen.getAllByRole('listitem')
    expect(rows).toHaveLength(2)
    expect(rows[0].textContent).toContain('new.go')
    expect(rows[0].textContent).toContain(', added')
    expect(rows[0].textContent).toContain('+12')
    expect(rows[1].textContent).toContain('old.go')
    expect(rows[1].textContent).toContain(', modified')
    expect(rows[1].textContent).toContain('−5')

    fireEvent.click(toggle)
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByRole('list')).toBeNull()
  })

  it('opens Changes through its frame at a file, or from Review in the strip at the whole review', () => {
    const record = seed({ files })
    render(<><ChangesBar run={record} go={go} /><ReviewButton run={record} go={go} /></>)
    fireEvent.click(screen.getByRole('button', { name: /2 files changed/ }))
    fireEvent.click(screen.getByRole('button', { name: /old\.go/ }))
    expect(go).toHaveBeenLastCalledWith('changes', undefined, { file: 'internal/old.go' })

    const review = screen.getByRole('button', { name: 'Review' })
    expect(review.closest('[data-slot=changes-bar]'), 'Review stays under the box').toBeNull()
    fireEvent.click(review)
    expect(go).toHaveBeenLastCalledWith('changes', undefined, { diff: 'current' })
  })

  it('offers Review only while there are changed files to review', () => {
    for (const opts of [{}, { files: [] }, { files, status: 'merged' as const }]) {
      const { unmount } = render(<ReviewButton run={seed(opts)} go={go} />)
      expect(screen.queryByRole('button', { name: 'Review' })).toBeNull()
      unmount()
    }
  })

  it('renders nothing without files or once the run is merged, but stays for a failed run', () => {
    const empty = render(<ChangesBar run={seed({ files: [] })} go={go} />)
    expect(empty.container.innerHTML).toBe('')
    empty.unmount()

    const merged = render(<ChangesBar run={seed({ files, status: 'merged' })} go={go} />)
    expect(merged.container.innerHTML).toBe('')
    merged.unmount()

    render(<ChangesBar run={seed({ files, status: 'failed' })} go={go} />)
    expect(screen.getByRole('button', { name: /^2 files changed/ })).not.toBeNull()
  })

  it('reads again after a read that was in flight when the connection returned', async () => {
    const timeline = vi.mocked(api.workspaceTimeline)
    const record = seed()
    let answer!: (page: Awaited<ReturnType<typeof api.workspaceTimeline>>) => void
    timeline.mockReturnValueOnce(new Promise((resolve) => { answer = resolve }))
    timeline.mockResolvedValueOnce({
      events: [{ time: '2026-08-14T10:07:00Z', payload: { files } }],
    } as Awaited<ReturnType<typeof api.workspaceTimeline>>)
    render(<ChangesBar run={record} go={go} />)
    act(() => useStore.setState({ connection: 'reconnecting' }))
    act(() => useStore.setState({ connection: 'live' }))
    expect(timeline).toHaveBeenCalledTimes(1)
    await act(async () => answer({ events: [{ time: '2026-08-14T10:05:00Z', payload: { files: files.slice(1) } }] } as Awaited<ReturnType<typeof api.workspaceTimeline>>))
    expect(await screen.findByRole('button', { name: /^2 files changed/ })).not.toBeNull()
    expect(timeline).toHaveBeenCalledTimes(2)
  })

  it('updates the count when a live snapshot arrives', () => {
    render(<ChangesBar run={seed({ files })} go={go} />)
    expect(screen.getByRole('button', { name: /^2 files changed/ })).not.toBeNull()
    act(() => {
      useStore.getState().noteDiffSnapshot('run_1', diffSnapshot('2026-08-14T10:06:00Z', { files: [...files, { path: 'README.md', additions: 1, deletions: 0, status: 'added' }] }))
    })
    expect(screen.getByRole('button', { name: /^3 files changed/ })).not.toBeNull()
  })

  it("shows a session's own report of its failed snapshot as plain text, labelled as the session's", () => {
    render(<Changes run={seed({ files })} />)
    act(() => {
      useStore.getState().noteDiffSnapshot('run_1', diffSnapshot('2026-08-14T10:06:00Z', {
        files: [],
        not_current: { since: '2026-08-14T10:06:00Z', error: "The session's VM could not take a snapshot of its checkout.", reported: '<a href="https://example.com">disk full</a>' },
      }))
    })
    const reported = document.querySelector('[data-slot="session-reported"]')
    expect(reported?.textContent).toBe('Reported by the session: <a href="https://example.com">disk full</a>')
    // Quoted tool output: muted and monospace, never the brightest text in the bar.
    expect(reported?.querySelector('span')?.className).toBe('font-mono')
    expect(reported?.className).toContain('text-muted')
    expect(screen.queryByRole('link')).toBeNull()
  })

  it('says the diff is not current in place of the last counts, and clears once a snapshot succeeds', () => {
    render(<Changes run={seed({ files })} />)
    act(() => {
      useStore.getState().noteDiffSnapshot('run_1', diffSnapshot('2026-08-14T10:06:00Z', {
        files: [], not_current: { since: '2026-08-14T10:06:00Z', error: 'git diff: exit status 128' },
      }))
    })
    expect(screen.getByRole('status').textContent).toMatch(/^Diff not current since .*: git diff: exit status 128/)
    expect(screen.queryByText(/files? changed/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Review' }))
    expect(go).toHaveBeenLastCalledWith('changes', undefined, { diff: 'current' })

    act(() => {
      useStore.getState().noteDiffSnapshot('run_1', diffSnapshot('2026-08-14T10:07:00Z', { files }))
    })
    expect(screen.queryByRole('status')).toBeNull()
    expect(screen.getByRole('button', { name: /^2 files changed/ })).not.toBeNull()
  })

  it('announces a read failure while a preceding notice hides the Changes row', async () => {
    vi.mocked(api.workspaceTimeline).mockRejectedValueOnce(new Error('timeline unavailable'))
    render(<><div>Asleep</div><div hidden><Changes run={seed()} /></div></>)
    expect((await screen.findByRole('alert')).textContent).toContain('timeline unavailable')
  })

  it('reads the newest persisted snapshot once when none is known, and retries a failure', async () => {
    const timeline = vi.mocked(api.workspaceTimeline)
    const record = seed()
    timeline.mockRejectedValueOnce(new Error('timeline unavailable'))
    render(<Changes run={record} />)
    expect((await screen.findByRole('alert')).textContent).toContain('Changes could not be read: timeline unavailable')
    expect(timeline).toHaveBeenCalledTimes(1)
    expect(timeline).toHaveBeenCalledWith({ workspace_id: record.workspace_id, run_id: 'run_1', types: ['run.diff'], newest: true, limit: 50 })

    timeline.mockResolvedValueOnce({
      events: [{ time: '2026-08-14T10:05:00Z', payload: { files } }],
    } as Awaited<ReturnType<typeof api.workspaceTimeline>>)
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('button', { name: /^2 files changed/ })).not.toBeNull()
    await waitFor(() => expect(timeline).toHaveBeenCalledTimes(2))
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('reads again whenever the connection returns before a live snapshot, never twice at once', async () => {
    const timeline = vi.mocked(api.workspaceTimeline)
    const record = seed()
    timeline.mockRejectedValueOnce(new Error('timeline unavailable'))
    const both = render(<><Changes run={record} /><ChangesBar run={record} go={go} /></>)
    await screen.findAllByRole('alert')
    expect(timeline).toHaveBeenCalledTimes(1)
    both.rerender(<ChangesBar run={record} go={go} />)

    timeline.mockResolvedValueOnce({
      events: [{ time: '2026-08-14T10:05:00Z', payload: { files } }],
    } as Awaited<ReturnType<typeof api.workspaceTimeline>>)
    act(() => useStore.setState({ connection: 'reconnecting' }))
    expect(timeline).toHaveBeenCalledTimes(1)
    act(() => useStore.setState({ connection: 'live' }))
    expect(await screen.findByRole('button', { name: /^2 files changed/ })).not.toBeNull()
    expect(timeline).toHaveBeenCalledTimes(2)

    timeline.mockResolvedValueOnce({
      events: [{ time: '2026-08-14T10:07:00Z', payload: { files: files.slice(1) } }],
    } as Awaited<ReturnType<typeof api.workspaceTimeline>>)
    act(() => useStore.setState({ connection: 'reconnecting' }))
    act(() => useStore.setState({ connection: 'live' }))
    expect(await screen.findByRole('button', { name: /^1 file changed/ })).not.toBeNull()
    expect(timeline).toHaveBeenCalledTimes(3)
  })

  it('shows a file count but no totals for a truncated snapshot', () => {
    render(<ChangesBar run={seed({ files, truncated: true })} go={go} />)
    const toggle = screen.getByRole('button', { name: /2 files changed/ })
    expect(toggle.textContent).not.toContain('+')
    expect(toggle.textContent).not.toContain('−')
    fireEvent.click(toggle)
    expect(screen.getAllByRole('listitem')[0].textContent).not.toContain('+12')
  })
})
